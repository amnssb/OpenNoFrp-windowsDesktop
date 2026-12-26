package updater

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"opennofrp-windowsdesktop/internal/core/winsec"
)

//go:embed release.sh
var rawReleaseScript string

//go:embed release.ps1
var rawReleasePowerShellScript string

// ReleaseScript contains the equivalent release verification helpers for
// the generated Linux and macOS bootstrap scripts. Line endings are normalized
// to LF so Windows checkouts never break POSIX shell consumers.
var ReleaseScript = normalizeLF(rawReleaseScript)

// ReleasePowerShellScript contains the equivalent release verification helpers
// for Windows PowerShell installers and panel onboarding scripts.
var ReleasePowerShellScript = normalizeLF(rawReleasePowerShellScript)

// ReleasePublicKeyHex holds an optional hex- or base64-encoded Ed25519 public key
// used to verify SHA256SUMS.txt.sig when falling back to SHA256SUMS.txt.
// It may be populated at build time via -ldflags "-X ...ReleasePublicKeyHex=...".
var ReleasePublicKeyHex string

func normalizeLF(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func resolveGHBinary() string {
	return resolveGHBinaryForOS(runtime.GOOS, exec.LookPath, os.Getenv, os.Stat)
}

func hasGHBinary() bool {
	return hasGHBinaryForOS(runtime.GOOS, exec.LookPath, os.Getenv, os.Stat)
}

func hasGHBinaryForOS(
	goos string,
	lookPath func(string) (string, error),
	getenv func(string) string,
	stat func(string) (os.FileInfo, error),
) bool {
	if p, err := lookPath("gh"); err == nil && p != "" {
		return true
	}
	if goos == "windows" {
		for _, envKey := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)"} {
			base := strings.TrimSpace(getenv(envKey))
			if base == "" {
				continue
			}
			candidate := filepath.Join(base, "GitHub CLI", "gh.exe")
			if info, err := stat(candidate); err == nil && !info.IsDir() {
				return true
			}
		}
	}
	return false
}

func resolveGHBinaryForOS(
	goos string,
	lookPath func(string) (string, error),
	getenv func(string) string,
	stat func(string) (os.FileInfo, error),
) string {
	if p, err := lookPath("gh"); err == nil && p != "" {
		return p
	}
	if goos == "windows" {
		seen := make(map[string]struct{}, 3)
		for _, envKey := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)"} {
			base := strings.TrimSpace(getenv(envKey))
			if base == "" {
				continue
			}
			candidate := filepath.Join(base, "GitHub CLI", "gh.exe")
			norm := strings.ToLower(candidate)
			if _, dup := seen[norm]; dup {
				continue
			}
			seen[norm] = struct{}{}
			if info, err := stat(candidate); err == nil && !info.IsDir() {
				return candidate
			}
		}
	}
	return "gh"
}

const (
	releaseManifest  = "release-manifest.txt"
	releaseBundle    = "release-attestation.jsonl"
	releaseSHA256Sum = "SHA256SUMS.txt"
	releaseSHA256Sig = "SHA256SUMS.txt.sig"
	maxAssetSize     = 200 << 20
	maxMetaSize      = 1 << 20
)

type assetDigest struct {
	size int64 // >0 when known from release-manifest.txt; 0 when parsed from SHA256SUMS.txt
	hex  string
}

func createSecureAttestationTempDir() (string, error) {
	var candidates []string
	if customDir := strings.TrimSpace(os.Getenv("OPENNOFRP_UPDATER_TMPDIR")); customDir != "" {
		if err := winsec.EnsurePrivateDir(customDir); err == nil {
			candidates = append(candidates, customDir)
		}
	}
	// 优先使用系统临时目录 (遵循 TEMP/TMP 环境变量，避免写入受限或空间不足的系统盘)
	if tmpDir := strings.TrimSpace(os.TempDir()); tmpDir != "" {
		candidates = append(candidates, tmpDir)
	}
	if execPath, err := executablePath(); err == nil && execPath != "" {
		if execDir := filepath.Dir(execPath); execDir != "" {
			candidates = append(candidates, execDir)
		}
	}
	candidates = append(candidates, "")
	return createSecureTempDir(candidates, "opennofrp-attestation-*")
}

func createSecureTempDir(candidates []string, pattern string) (string, error) {
	var lastErr error
	seen := make(map[string]struct{}, len(candidates))
	for _, base := range candidates {
		key := base
		if key != "" {
			key = strings.ToLower(filepath.Clean(key))
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		dir, err := os.MkdirTemp(base, pattern)
		if err != nil {
			lastErr = err
			continue
		}
		if err := winsec.RestrictDir(dir); err != nil {
			_ = os.RemoveAll(dir)
			lastErr = err
			continue
		}
		return dir, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("updater: no writable temp directory candidate available")
	}
	return "", lastErr
}

func downloadMetadataFile(ctx context.Context, path, rawURL, mirror string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	dlErr := downloadFileWithMirrorFallback(ctx, f, rawURL, mirror, 20*time.Second, 30*time.Second, maxMetaSize)
	closeErr := f.Close()
	if dlErr != nil {
		_ = os.Remove(path)
		return dlErr
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return closeErr
	}
	return nil
}

func fetchVerifiedDigest(ctx context.Context, base, tag, asset string) (assetDigest, error) {
	return fetchVerifiedDigestWithConfig(ctx, base, tag, asset, configuredMirrorPrefix(), ReleasePublicKeyHex, hasGHBinary(), resolveGHBinary())
}

func fetchVerifiedDigestWithConfig(
	ctx context.Context,
	base, tag, asset, mirror, pubKeySpec string,
	ghInstalled bool,
	ghBin string,
) (assetDigest, error) {
	dir, err := createSecureAttestationTempDir()
	if err != nil {
		return assetDigest{}, err
	}
	defer os.RemoveAll(dir)

	// Fetch SHA256SUMS.txt first (matching release.yml); only fall back to release-manifest.txt on 404.
	sumsPath := filepath.Join(dir, releaseSHA256Sum)
	sumsErr := downloadMetadataFile(ctx, sumsPath, base+"/"+releaseSHA256Sum, mirror)
	if sumsErr == nil {
		sumsBytes, err := os.ReadFile(sumsPath)
		if err != nil {
			return assetDigest{}, err
		}

		if strings.TrimSpace(pubKeySpec) != "" {
			sigPath := filepath.Join(dir, releaseSHA256Sig)
			if err := downloadMetadataFile(ctx, sigPath, base+"/"+releaseSHA256Sig, mirror); err != nil {
				return assetDigest{}, fmt.Errorf("fetch %s for Ed25519 verification: %w", releaseSHA256Sig, err)
			}
			sigBytes, err := os.ReadFile(sigPath)
			if err != nil {
				return assetDigest{}, err
			}
			if err := verifyEd25519Signature(pubKeySpec, sumsBytes, sigBytes); err != nil {
				return assetDigest{}, err
			}
		}

		return readSHA256Sums(bytes.NewReader(sumsBytes), asset)
	}
	if !isHTTPNotFound(sumsErr) {
		return assetDigest{}, fmt.Errorf("fetch release checksums (%s): %w", releaseSHA256Sum, sumsErr)
	}

	manifestPath := filepath.Join(dir, releaseManifest)
	if err := downloadMetadataFile(ctx, manifestPath, base+"/"+releaseManifest, mirror); err != nil {
		return assetDigest{}, fmt.Errorf("fetch release checksums (%s or %s): %w", releaseSHA256Sum, releaseManifest, err)
	}
	bundlePath := filepath.Join(dir, releaseBundle)
	if ghInstalled && downloadMetadataFile(ctx, bundlePath, base+"/"+releaseBundle, mirror) == nil {
		verifyCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(verifyCtx, ghBin, "attestation", "verify", manifestPath,
			"--hostname", "github.com", "--repo", GitHubRepo, "--bundle", bundlePath,
			"--signer-workflow", GitHubRepo+"/.github/workflows/release.yml",
			"--source-ref", "refs/tags/"+tag, "--deny-self-hosted-runners")
		cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
		hideWindow(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			return assetDigest{}, fmt.Errorf("release attestation verification failed: %w: %s", err, out)
		}
	}

	f, err := os.Open(manifestPath)
	if err != nil {
		return assetDigest{}, err
	}
	defer f.Close()
	return readAssetDigest(f, asset)
}

func parseEd25519PublicKey(spec string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil, fmt.Errorf("updater: empty Ed25519 public key")
	}
	if raw, err := hex.DecodeString(trimmed); err == nil && len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(raw), nil
	}
	if raw, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(raw), nil
	}
	return nil, fmt.Errorf("updater: invalid Ed25519 public key")
}

func decodeSignatureBytes(sig []byte) ([]byte, error) {
	if len(sig) == ed25519.SignatureSize {
		return sig, nil
	}
	trimmed := strings.TrimSpace(string(sig))
	if raw, err := hex.DecodeString(trimmed); err == nil && len(raw) == ed25519.SignatureSize {
		return raw, nil
	}
	if raw, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(raw) == ed25519.SignatureSize {
		return raw, nil
	}
	return nil, fmt.Errorf("updater: invalid Ed25519 signature length %d", len(sig))
}

func verifyEd25519Signature(pubKeySpec string, message, sig []byte) error {
	pubKey, err := parseEd25519PublicKey(pubKeySpec)
	if err != nil {
		return err
	}
	sigBytes, err := decodeSignatureBytes(sig)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pubKey, message, sigBytes) {
		return fmt.Errorf("updater: Ed25519 signature verification failed for %s", releaseSHA256Sum)
	}
	return nil
}

func readSHA256Sums(r io.Reader, asset string) (assetDigest, error) {
	var digest assetDigest
	found := false
	scan := bufio.NewScanner(r)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name != asset {
			continue
		}
		if found {
			return assetDigest{}, fmt.Errorf("duplicate SHA256SUMS entry for %s", asset)
		}
		hash, hexErr := hex.DecodeString(fields[0])
		if hexErr != nil || len(hash) != sha256.Size {
			return assetDigest{}, fmt.Errorf("invalid SHA256SUMS entry for %s", asset)
		}
		digest = assetDigest{size: 0, hex: strings.ToLower(fields[0])}
		found = true
	}
	if err := scan.Err(); err != nil {
		return assetDigest{}, err
	}
	if !found {
		return assetDigest{}, fmt.Errorf("missing SHA256SUMS entry for %s", asset)
	}
	return digest, nil
}

func readAssetDigest(r io.Reader, asset string) (assetDigest, error) {
	var digest assetDigest
	scan := bufio.NewScanner(r)
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) != 3 || fields[2] != asset {
			continue
		}
		if digest.size != 0 {
			return assetDigest{}, fmt.Errorf("duplicate release asset %s", asset)
		}
		size, err := strconv.ParseInt(fields[1], 10, 64)
		hash, hexErr := hex.DecodeString(fields[0])
		if err != nil || size < 1 || size > maxAssetSize || hexErr != nil || len(hash) != sha256.Size {
			return assetDigest{}, fmt.Errorf("invalid release manifest entry for %s", asset)
		}
		digest = assetDigest{size, strings.ToLower(fields[0])}
	}
	if err := scan.Err(); err != nil {
		return assetDigest{}, err
	}
	if digest.size == 0 {
		return assetDigest{}, fmt.Errorf("missing release manifest entry for %s", asset)
	}
	return digest, nil
}

func (d assetDigest) verify(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	if d.size > 0 {
		n, err := io.Copy(hash, io.LimitReader(f, d.size+1))
		if err != nil {
			return err
		}
		if n != d.size || hex.EncodeToString(hash.Sum(nil)) != d.hex {
			return fmt.Errorf("download size or SHA-256 digest differs from signed release")
		}
		return nil
	}
	n, err := io.Copy(hash, io.LimitReader(f, maxAssetSize+1))
	if err != nil {
		return err
	}
	if n == 0 || n > maxAssetSize || hex.EncodeToString(hash.Sum(nil)) != d.hex {
		return fmt.Errorf("download size or SHA-256 digest differs from signed release")
	}
	return nil
}
