package release

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

var expected = Target{"v0.0.0-dev", "amd64"}

func signed(t *testing.T) (string, ed25519.PublicKey) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"BUILD.txt", "Observer-Desktop.exe", "tailscaled.exe"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("synthetic "+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Prepare(t.Context(), dir, expected); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(private)
	if Verify(t.Context(), dir, expected, public) == nil {
		t.Fatal("unsigned checksums accepted")
	}
	doc, err := os.ReadFile(filepath.Join(dir, Manifest))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, Signature), ed25519.Sign(private, doc), 0600); err != nil {
		t.Fatal(err)
	}
	return dir, public
}

func TestWindowsManifest(t *testing.T) {
	dir, key := signed(t)
	if err := Verify(t.Context(), dir, expected, key); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(Verify(ctx, dir, expected, key), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	if Prepare(t.Context(), dir, expected) == nil {
		t.Fatal("overwriting existing manifest")
	}
	for _, wrong := range []Target{{"v0.0.0-dev", "arm64"}, {"v0.0.1-dev", "amd64"}, {"v0.0.0-dev\n", "amd64"}, {"v0.0.0-dev", "other"}} {
		if Verify(t.Context(), dir, wrong, key) == nil {
			t.Fatal("wrong version or platform accepted")
		}
	}
	other := slices.Clone(key)
	other[0] ^= 1
	if Verify(t.Context(), dir, expected, other) == nil || Verify(t.Context(), dir, expected, key[:12]) == nil {
		t.Fatal("wrong key accepted")
	}
}

func TestChangedRelease(t *testing.T) {
	for _, name := range []string{"BUILD.txt", "tailscaled.exe", Manifest, Sums, Signature, "extra.exe", "missing", "subdir"} {
		t.Run(name, func(t *testing.T) {
			dir, key := signed(t)
			var err error
			switch name {
			case "missing":
				err = os.Remove(filepath.Join(dir, "tailscaled.exe"))
			case "subdir":
				err = os.Mkdir(filepath.Join(dir, "subdir"), 0700)
			default:
				err = os.WriteFile(filepath.Join(dir, name), []byte("changed"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if Verify(t.Context(), dir, expected, key) == nil {
				t.Fatal("modified payload verified")
			}
		})
	}
}

func TestUntrustedPaths(t *testing.T) {
	for _, name := range []string{"../bad", "a/b", "a\\b", "sub:stream", "A\nB", "A.exe.", "nul.txt", "COM2", "a b", "", ".", "..", "\\\\server\\path", "a\rb"} {
		if validName(name) {
			t.Errorf("unsafe name %q", name)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "BUILD.txt"), []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "BUILD.txt"), filepath.Join(dir, "alias")); err == nil && Prepare(t.Context(), dir, expected) == nil {
		t.Fatal("linked payload accepted")
	}
}

func TestVerifiedFilesFromSameRead(t *testing.T) {
	dir, key := signed(t)
	ctx := t.Context()
	got, err := VerifiedFiles(ctx, dir, expected, key)
	if err != nil || len(got) != 3 {
		t.Fatal("failed to return signed payload digests", err)
	}
	for _, name := range []string{"BUILD.txt", "Observer-Desktop.exe", "tailscaled.exe"} {
		if got[name] != sha256.Sum256([]byte("synthetic "+name)) {
			t.Fatal("wrong verified digest")
		}
	}
	got["BUILD.txt"] = [sha256.Size]byte{}
	second, err := VerifiedFiles(ctx, dir, expected, key)
	if err != nil || second["BUILD.txt"] != sha256.Sum256([]byte("synthetic BUILD.txt")) {
		t.Fatal("shared result across calls")
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if partial, err := VerifiedFiles(stopped, dir, expected, key); partial != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled verification returned evidence")
	}
	if err := os.WriteFile(filepath.Join(dir, "tailscaled.exe"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if partial, err := VerifiedFiles(ctx, dir, expected, key); partial != nil || !errors.Is(err, ErrInvalid) {
		t.Fatal("returned digests before comparing the full checksum list")
	}
}
