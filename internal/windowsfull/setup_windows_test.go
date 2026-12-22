//go:build windows && amd64

package windowsfull

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// Use non-executable markers throughout. A valid test signature here
// never creates a test-authorized installation program.
func placeholderSetup(t *testing.T, target string, extra bool) (string, ed25519.PublicKey, []byte) {
	t.Helper()
	dir := t.TempDir()
	names := []string{"BUILD.txt", "Go-LICENSE.txt", "Sys-LICENSE.txt", SetupName}
	if extra {
		names = append(names, "extra.bin")
	}
	for _, name := range names {
		content := "placeholder"
		if name == "BUILD.txt" {
			content += "\n" + release.SingleSetupRecord + "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := release.Prepare(t.Context(), dir, release.Target{Version: target, Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(filepath.Join(dir, release.Manifest))
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(priv)
	sig := ed25519.Sign(priv, doc)
	if err := os.WriteFile(filepath.Join(dir, release.Signature), sig, 0600); err != nil {
		t.Fatal(err)
	}
	return dir, pub, sig
}

func TestSingleSetupPinnedWithoutSidecars(t *testing.T) {
	ctx := t.Context()
	dir, key, _ := placeholderSetup(t, release.WindowsSetup, false)
	path := filepath.Join(t.TempDir(), SetupName)
	var image bytes.Buffer
	if err := release.PackSetup(ctx, dir, key, &image); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, image.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, extra := range []bool{false, true} {
		if extra {
			if err := os.WriteFile(filepath.Join(filepath.Dir(path), release.Signature), []byte("unrelated"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		var lock TrialLock
		if err := lock.VerifySetupFile(ctx, path, key); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, path+".replaced"); err == nil {
			t.Fatal("unlocked image")
		}
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var lock TrialLock
	defer func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	}()
	if lock.VerifySetupFile(ctx, filepath.Join(dir, SetupName), key) == nil {
		t.Fatal("detached image used as customer launcher")
	}
	body := image.Bytes()
	body[0] ^= 1
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	if lock.VerifySetupFile(ctx, path, key) == nil {
		t.Fatal("accepted a changed launcher")
	}
}

func TestSetupPinsExactAuthorizedRelease(t *testing.T) {
	dir, pub, sig := placeholderSetup(t, release.WindowsSetup, false)
	path := filepath.Join(dir, SetupName)
	var pins TrialLock
	defer func() {
		if err := pins.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := pins.VerifySetup(t.Context(), dir, pub); err != nil {
		t.Fatal(err)
	}
	if !MatchSignature(t.Context(), dir, sig) || MatchSignature(t.Context(), dir, sig[1:]) || MatchSignature(t.Context(), dir, make([]byte, len(sig))) {
		t.Fatal("signature comparison")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if MatchSignature(ctx, dir, sig) {
		t.Fatal("canceled comparison")
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err == nil {
		t.Fatal("pinned file overwritten")
	}
	if err := os.Rename(path, path+".old"); err == nil {
		t.Fatal("pinned file moved")
	}
	if err := pins.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if pins.VerifySetup(t.Context(), dir, pub) == nil {
		t.Fatal("tampered launcher")
	}
}

func TestSetupRefusesOtherTargets(t *testing.T) {
	for _, scenario := range []string{"preview", "recovery", "extra", "other-key", "missing-key", "mixed-kit"} {
		t.Run(scenario, func(t *testing.T) {
			target := release.WindowsSetup
			if scenario == "preview" {
				target = release.WindowsPreview
			}
			if scenario == "recovery" {
				target = release.WindowsRecovery
			}
			dir, pub, sig := placeholderSetup(t, target, scenario == "extra")
			switch scenario {
			case "other-key":
				pub = bytes.Repeat([]byte{3}, ed25519.PublicKeySize)
			case "missing-key":
				pub = nil
			case "mixed-kit":
				other, _, _ := placeholderSetup(t, target, false)
				if MatchSignature(t.Context(), other, sig) {
					t.Fatal("cross-package equality")
				}
				if err := os.WriteFile(filepath.Join(other, release.Signature), sig, 0600); err != nil {
					t.Fatal(err)
				}
				// Same placeholder bytes and label, different authority.
				if err := os.WriteFile(filepath.Join(other, SetupName), []byte("different marker"), 0600); err != nil {
					t.Fatal(err)
				}
				dir = other
			}
			var pins TrialLock
			defer func() {
				if err := pins.Close(); err != nil {
					t.Error(err)
				}
			}()
			if pins.VerifySetup(t.Context(), dir, pub) == nil {
				t.Fatal("setup boundary")
			}
		})
	}
}
