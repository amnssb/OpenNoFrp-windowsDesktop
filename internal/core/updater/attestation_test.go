package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReleaseScriptsAreLFNormalized(t *testing.T) {
	if ReleaseScript == "" {
		t.Fatal("ReleaseScript is empty")
	}
	if strings.Contains(ReleaseScript, "\r\n") || strings.Contains(ReleaseScript, "\r") {
		t.Fatal("ReleaseScript contains CR characters; expected pure LF")
	}
	if ReleasePowerShellScript == "" {
		t.Fatal("ReleasePowerShellScript is empty")
	}
	if strings.Contains(ReleasePowerShellScript, "\r\n") {
		t.Fatal("ReleasePowerShellScript contains CRLF; expected LF")
	}
	for i := 0; i < len(ReleasePowerShellScript); i++ {
		if ReleasePowerShellScript[i] > 127 {
			t.Fatalf("ReleasePowerShellScript contains non-ASCII byte 0x%02x at offset %d (unsafe in PowerShell 5.1 without BOM)", ReleasePowerShellScript[i], i)
		}
	}
	if got := normalizeLF("a\r\nb\r\nc\n"); got != "a\nb\nc\n" {
		t.Fatalf("normalizeLF = %q, want %q", got, "a\nb\nc\n")
	}
}

func TestResolveGHBinaryFallback(t *testing.T) {
	dir := t.TempDir()
	pfDir := filepath.Join(dir, "ProgramFiles")
	ghPath := filepath.Join(pfDir, "GitHub CLI", "gh.exe")
	if err := os.MkdirAll(filepath.Dir(ghPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ghPath, []byte("stub"), 0o600); err != nil {
		t.Fatal(err)
	}

	lookPathFail := func(string) (string, error) { return "", errors.New("not found") }
	lookPathOK := func(string) (string, error) { return "/usr/bin/gh", nil }

	t.Run("prefers PATH when available", func(t *testing.T) {
		got := resolveGHBinaryForOS("windows", lookPathOK, func(string) string { return "" }, os.Stat)
		if got != "/usr/bin/gh" {
			t.Fatalf("got %q, want /usr/bin/gh", got)
		}
	})

	t.Run("falls back to ProgramFiles on windows", func(t *testing.T) {
		got := resolveGHBinaryForOS("windows", lookPathFail, func(k string) string {
			if k == "ProgramFiles" {
				return pfDir
			}
			return ""
		}, os.Stat)
		if got != ghPath {
			t.Fatalf("got %q, want %q", got, ghPath)
		}
	})

	t.Run("falls back to ProgramFiles(x86) on windows", func(t *testing.T) {
		got := resolveGHBinaryForOS("windows", lookPathFail, func(k string) string {
			if k == "ProgramFiles(x86)" {
				return pfDir
			}
			return ""
		}, os.Stat)
		if got != ghPath {
			t.Fatalf("got %q, want %q", got, ghPath)
		}
	})

	t.Run("returns bare gh when missing everywhere", func(t *testing.T) {
		got := resolveGHBinaryForOS("windows", lookPathFail, func(string) string { return "" }, os.Stat)
		if got != "gh" {
			t.Fatalf("got %q, want gh", got)
		}
		gotLinux := resolveGHBinaryForOS("linux", lookPathFail, func(k string) string { return pfDir }, os.Stat)
		if gotLinux != "gh" {
			t.Fatalf("got %q, want gh", gotLinux)
		}
	})
}

func TestSignedAssetMetadataAndContents(t *testing.T) {
	content := []byte("verified release binary")
	name := "opennofrp-client-linux-amd64"
	entry := fmt.Sprintf("%x %d %s\n", sha256.Sum256(content), len(content), name)
	digest, err := readAssetDigest(strings.NewReader(entry), name)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), name)
	for _, c := range []struct {
		data []byte
		pass bool
	}{
		{content, true},
		{content[:len(content)-1], false},
		{append(append([]byte(nil), content...), 'x'), false},
		{[]byte(strings.Repeat("x", len(content))), false},
	} {
		if err := os.WriteFile(path, c.data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := digest.verify(path); (err == nil) != c.pass {
			t.Fatalf("verify release bytes: expected pass=%v, got %v", c.pass, err)
		}
	}
	for _, manifest := range []string{entry + entry, strings.ReplaceAll(entry, name, "other-platform")} {
		if _, err := readAssetDigest(strings.NewReader(manifest), name); err == nil {
			t.Fatal("ambiguous or missing platform entry accepted")
		}
	}
}

func TestCreateSecureTempDirPreferenceAndFallback(t *testing.T) {
	root := t.TempDir()
	preferred := filepath.Join(root, "exec-dir")
	fallback := filepath.Join(root, "fallback-dir")
	if err := os.MkdirAll(preferred, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fallback, 0o755); err != nil {
		t.Fatal(err)
	}

	dir, err := createSecureTempDir([]string{preferred, fallback}, "opennofrp-attestation-*")
	if err != nil {
		t.Fatalf("createSecureTempDir failed: %v", err)
	}
	defer os.RemoveAll(dir)
	if filepath.Dir(dir) != preferred {
		t.Fatalf("expected dir under %q, got %q", preferred, dir)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("secure temp dir perm = %#o, want 0700", perm)
		}
	}

	notADir := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir2, err := createSecureTempDir([]string{notADir, fallback}, "opennofrp-attestation-*")
	if err != nil {
		t.Fatalf("createSecureTempDir fallback failed: %v", err)
	}
	defer os.RemoveAll(dir2)
	if filepath.Dir(dir2) != fallback {
		t.Fatalf("expected fallback dir under %q, got %q", fallback, dir2)
	}

	envDir := filepath.Join(root, "env-override")
	t.Setenv("OPENNOFRP_UPDATER_TMPDIR", envDir)
	dir3, err := createSecureAttestationTempDir()
	if err != nil {
		t.Fatalf("createSecureAttestationTempDir failed: %v", err)
	}
	defer os.RemoveAll(dir3)
	if filepath.Dir(dir3) != envDir {
		t.Fatalf("expected env override dir under %q, got %q", envDir, dir3)
	}
}

func TestFetchVerifiedDigest_ManifestWithoutGH(t *testing.T) {
	content := []byte("desktop-binary-payload")
	asset := "opennofrp-desktop-windows-amd64.exe"
	manifest := fmt.Sprintf("%x %d %s\n", sha256.Sum256(content), len(content), asset)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release-manifest.txt":
			_, _ = w.Write([]byte(manifest))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	digest, err := fetchVerifiedDigestWithConfig(ctx, srv.URL, "v1.0.0", asset, "", "", false, "gh")
	if err != nil {
		t.Fatalf("fetchVerifiedDigestWithConfig failed without gh: %v", err)
	}
	binPath := filepath.Join(t.TempDir(), asset)
	if err := os.WriteFile(binPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := digest.verify(binPath); err != nil {
		t.Fatalf("digest.verify failed: %v", err)
	}
}

func TestFetchVerifiedDigest_SHA256SumsAndEd25519(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)

	content := []byte("desktop-binary-via-sha256sums")
	asset := "opennofrp-desktop-windows-amd64.exe"
	sums := fmt.Sprintf("%x  %s\n", sha256.Sum256(content), asset)
	sig := ed25519.Sign(priv, []byte(sums))

	t.Run("valid SHA256SUMS.txt + Ed25519 signature via mirror fallback", func(t *testing.T) {
		directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}))
		defer directSrv.Close()

		mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/SHA256SUMS.txt"):
				_, _ = w.Write([]byte(sums))
			case strings.HasSuffix(r.URL.Path, "/SHA256SUMS.txt.sig"):
				_, _ = w.Write(sig)
			default:
				http.NotFound(w, r)
			}
		}))
		defer mirrorSrv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		digest, err := fetchVerifiedDigestWithConfig(ctx, directSrv.URL, "v1.0.0", asset, mirrorSrv.URL+"/", pubHex, false, "gh")
		if err != nil {
			t.Fatalf("fetchVerifiedDigestWithConfig failed: %v", err)
		}
		binPath := filepath.Join(t.TempDir(), asset)
		if err := os.WriteFile(binPath, content, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := digest.verify(binPath); err != nil {
			t.Fatalf("digest.verify failed: %v", err)
		}
	})

	t.Run("rejects tampered Ed25519 signature", func(t *testing.T) {
		badSig := append([]byte(nil), sig...)
		badSig[0] ^= 0xff

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/SHA256SUMS.txt":
				_, _ = w.Write([]byte(sums))
			case "/SHA256SUMS.txt.sig":
				_, _ = w.Write(badSig)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := fetchVerifiedDigestWithConfig(ctx, srv.URL, "v1.0.0", asset, "", pubHex, false, "gh"); err == nil {
			t.Fatal("expected error for tampered Ed25519 signature")
		}
	})
}

func TestFetchVerifiedDigest_SHA256SumsFetchedBeforeManifest(t *testing.T) {
	content := []byte("desktop-binary-order-test")
	asset := "opennofrp-desktop-windows-amd64.exe"
	sums := fmt.Sprintf("%x  %s\n", sha256.Sum256(content), asset)
	manifest := fmt.Sprintf("%x %d %s\n", sha256.Sum256(content), len(content), asset)

	t.Run("fetches SHA256SUMS.txt first without touching release-manifest.txt", func(t *testing.T) {
		var mu sync.Mutex
		var paths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			mu.Unlock()
			switch r.URL.Path {
			case "/SHA256SUMS.txt":
				_, _ = w.Write([]byte(sums))
			case "/release-manifest.txt":
				_, _ = w.Write([]byte(manifest))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := fetchVerifiedDigestWithConfig(ctx, srv.URL, "v1.0.0", asset, "", "", false, "gh"); err != nil {
			t.Fatalf("fetchVerifiedDigestWithConfig failed: %v", err)
		}
		if len(paths) != 1 || paths[0] != "/SHA256SUMS.txt" {
			t.Fatalf("requested paths = %v, want [/SHA256SUMS.txt]", paths)
		}
	})

	t.Run("falls back to release-manifest.txt only after SHA256SUMS.txt 404", func(t *testing.T) {
		var mu sync.Mutex
		var paths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			paths = append(paths, r.URL.Path)
			mu.Unlock()
			switch r.URL.Path {
			case "/release-manifest.txt":
				_, _ = w.Write([]byte(manifest))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := fetchVerifiedDigestWithConfig(ctx, srv.URL, "v1.0.0", asset, "", "", false, "gh"); err != nil {
			t.Fatalf("fetchVerifiedDigestWithConfig failed: %v", err)
		}
		if len(paths) != 2 || paths[0] != "/SHA256SUMS.txt" || paths[1] != "/release-manifest.txt" {
			t.Fatalf("requested paths = %v, want [/SHA256SUMS.txt /release-manifest.txt]", paths)
		}
	})
}
