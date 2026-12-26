package winsec

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDPAPIRoundTrip(t *testing.T) {
	secrets := []string{
		"super-secret-client-credential",
		"中文密码-token-123!@#",
		"line1\nline2\nline3",
	}
	for _, plain := range secrets {
		enc, err := ProtectString(plain)
		if err != nil {
			t.Fatalf("ProtectString(%q) failed: %v", plain, err)
		}
		if runtime.GOOS == "windows" {
			if !strings.HasPrefix(enc, "dpapi:v1:") {
				t.Fatalf("ProtectString(%q) = %q, want dpapi:v1: prefix", plain, enc)
			}
			if enc == plain {
				t.Fatalf("ProtectString(%q) returned plaintext", plain)
			}
		}
		dec, err := UnprotectString(enc)
		if err != nil {
			t.Fatalf("UnprotectString failed: %v", err)
		}
		if dec != plain {
			t.Fatalf("round-trip mismatch: got %q, want %q", dec, plain)
		}
	}
}

func TestDPAPIEmptyAndLegacyPlaintext(t *testing.T) {
	enc, err := ProtectString("")
	if err != nil {
		t.Fatalf("ProtectString(\"\") failed: %v", err)
	}
	if enc != "" {
		t.Fatalf("ProtectString(\"\") = %q, want empty", enc)
	}

	decEmpty, err := UnprotectString("")
	if err != nil {
		t.Fatalf("UnprotectString(\"\") failed: %v", err)
	}
	if decEmpty != "" {
		t.Fatalf("UnprotectString(\"\") = %q, want empty", decEmpty)
	}

	legacy := "legacy-unencrypted-secret"
	decLegacy, err := UnprotectString(legacy)
	if err != nil {
		t.Fatalf("UnprotectString(legacy) failed: %v", err)
	}
	if decLegacy != legacy {
		t.Fatalf("UnprotectString(legacy) = %q, want %q", decLegacy, legacy)
	}

	if runtime.GOOS == "windows" {
		if _, err := UnprotectString("dpapi:v1:!!!not-base64!!!"); err == nil {
			t.Fatal("expected error for invalid base64 dpapi payload")
		}
	}
}

func TestIsPathWithinDir(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "sub", "nonexistent", "file.toml")
	ok, err := IsPathWithinDir(inside, root)
	if err != nil || !ok {
		t.Fatalf("IsPathWithinDir(%q, %q) = (%v, %v), want (true, nil)", inside, root, ok, err)
	}

	okSelf, err := IsPathWithinDir(root, root)
	if err != nil || !okSelf {
		t.Fatalf("IsPathWithinDir(root, root) = (%v, %v), want (true, nil)", okSelf, err)
	}

	outside := filepath.Join(root, "..", "outside", "file.toml")
	okOut, err := IsPathWithinDir(outside, root)
	if err != nil || okOut {
		t.Fatalf("IsPathWithinDir(%q, %q) = (%v, %v), want (false, nil)", outside, root, okOut, err)
	}

	if runtime.GOOS == "windows" {
		upperInside := strings.ToUpper(inside)
		okCase, err := IsPathWithinDir(upperInside, root)
		if err != nil || !okCase {
			t.Fatalf("Windows case-insensitive IsPathWithinDir = (%v, %v), want (true, nil)", okCase, err)
		}
	}
}

func TestEnsurePrivateDirRejectsEscapingSymlink(t *testing.T) {
	parent := t.TempDir()
	outside := t.TempDir()
	linkPath := filepath.Join(parent, "escape-link")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("symlinks unavailable in this environment: %v", err)
	}
	if err := EnsurePrivateDir(linkPath); err == nil {
		t.Fatalf("expected EnsurePrivateDir to reject symlink escaping parent (%s -> %s)", linkPath, outside)
	}
}
