//go:build integration && msilab

package winmsi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

var kit = flag.String("kit", "", "absolute path to the unsigned x64 desktop kit")
var archive = flag.String("archive", "", "absolute path to original Wintun zip")

// TestOfflineMSI never runs the package. The temporary test signing key has
// no relationship to release credentials and is never written to disk.
func TestOfflineMSI(t *testing.T) {
	if !filepath.IsAbs(*kit) || !filepath.IsAbs(*archive) {
		t.Fatal("pass -kit and -archive with absolute local paths")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	stage := t.TempDir()
	for _, name := range payload {
		if strings.HasPrefix(strings.ToLower(name), "wintun") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(*kit, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stage, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(t.TempDir(), "package")
	if err := Build(ctx, stage, out, *archive); err != nil {
		t.Fatal(err)
	}
	checkRealInventory(t, stage, out)
	target := release.Target{Version: kitVersion, Arch: "amd64"}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := release.Verify(ctx, out, target, pub); !errors.Is(err, release.ErrInvalid) {
		t.Fatal("unsigned kit not rejected")
	}
	if !errors.Is(VerifyPayload(ctx, out, stage, kitVersion, pub), ErrRelease) {
		t.Fatal("unsigned package reached the payload check")
	}
	m, err := os.ReadFile(filepath.Join(out, release.Manifest))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, release.Signature), ed25519.Sign(priv, m), 0600); err != nil {
		t.Fatal(err)
	}
	if err := release.Verify(ctx, out, target, pub); err != nil {
		t.Fatal(err)
	}
	clear(priv)
	checkOfflinePayload(t, ctx, stage, out, pub)
	// A valid package is not enough. The accompanying file inventory is
	// part of the same signed release and cannot be exchanged independently.
	manifestPath := filepath.Join(out, inventoryName)
	original, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	altered := append([]byte(nil), original...)
	altered[len(altered)-1] = ' '
	if err := os.WriteFile(manifestPath, altered, 0600); err != nil {
		t.Fatal(err)
	}
	if err := release.Verify(ctx, out, target, pub); !errors.Is(err, release.ErrInvalid) {
		t.Fatal("changed inventory not rejected")
	}
	if err := os.WriteFile(manifestPath, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := release.Verify(ctx, out, target, pub); err != nil {
		t.Fatal("restored inventory did not verify")
	}
	if err := os.Truncate(filepath.Join(out, fileName), 64); err != nil {
		t.Fatal(err)
	}
	if err := release.Verify(ctx, out, target, pub); !errors.Is(err, release.ErrInvalid) {
		t.Fatal("changed installer not rejected")
	}
}

// Reconstruct a clean program directory without invoking Windows Installer.
// Never write to a supplied program, distribution directory or system DLL.
func checkOfflinePayload(t *testing.T, ctx context.Context, stage, out string, pub ed25519.PublicKey) {
	t.Helper()
	dir := t.TempDir()
	copyMember := func(src, dst, name string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range payload {
		copyMember(stage, dir, name)
	}
	matches := func() {
		t.Helper()
		if err := VerifyPayload(ctx, out, dir, kitVersion, pub); err != nil {
			t.Fatal("original payload failed verification", err)
		}
	}
	matches()
	for _, name := range payload {
		path := filepath.Join(dir, name)
		b, err := os.ReadFile(path)
		if err != nil || len(b) < 1 {
			t.Fatal("invalid lab member")
		}
		b[len(b)-1] ^= 1
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(VerifyPayload(ctx, out, dir, kitVersion, pub), errInventory) {
			t.Fatal("changed file accepted", name)
		}
		copyMember(stage, dir, name)
	}
	matches()
	t.Logf("verified payload before and after %d independent, same-length file changes, each rejected", len(payload))

	// A signature over a mismatched set authenticates its provenance but
	// does not make its internal relationships true. Sign new scratch copies.
	for _, changed := range []string{inventoryName, "BUILD.txt", fileName} {
		other := t.TempDir()
		for _, name := range []string{inventoryName, "BUILD.txt", fileName} {
			copyMember(out, other, name)
		}
		path := filepath.Join(other, changed)
		b, err := os.ReadFile(path)
		if err != nil || len(b) == 0 {
			t.Fatal("scratch reference missing")
		}
		b[len(b)-1] ^= 1
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		key := testSignDirectory(t, other)
		if err := release.Verify(ctx, other, release.Target{Version: kitVersion, Arch: "amd64"}, key); err != nil {
			t.Fatal("expected a valid detached signature on the modified reference", err)
		}
		if !errors.Is(VerifyPayload(ctx, other, dir, kitVersion, key), errInventory) {
			t.Fatal("mismatched signed release accepted", changed)
		}
	}
	t.Log("rejected three separately signed sets with inconsistent inventory, external build record or installer")
	matches()
}
