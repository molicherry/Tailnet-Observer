//go:build windows && amd64 && integration && observer_trial_kit

package windowsfull

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

var trialDirectory = flag.String("trial-root", "", "absolute path to a newly built, unsigned Windows migration kit")
var preserveKit = flag.Bool("preserve-identity", false, "verify the same-device migration target")

// An ephemeral signature on a private copy verifies the release contract.
// No private key is written, and no binary from the candidate is executed.
func TestTrialKit(t *testing.T) {
	if !filepath.IsAbs(*trialDirectory) {
		t.Fatal("set -trial-root to a fresh migration build")
	}
	key, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(private)
	ctx := t.Context()
	dirs := map[string]string{"Full": release.WindowsMigration, "Recovery": release.WindowsRecovery}
	if *preserveKit {
		dirs["Full"] = release.WindowsPreserve
	}
	for name, version := range dirs {
		t.Run(name, func(t *testing.T) {
			from, dir := filepath.Join(*trialDirectory, name), t.TempDir()
			entries, err := os.ReadDir(from)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if !e.Type().IsRegular() || e.Name() == release.Signature {
					t.Fatal("unexpected test input")
				}
				copyTrialFile(t, filepath.Join(from, e.Name()), filepath.Join(dir, e.Name()))
			}
			manifest, err := os.ReadFile(filepath.Join(dir, release.Manifest))
			if err != nil {
				t.Fatal(err)
			}
			target := release.Target{Version: version, Arch: "amd64"}
			if release.Verify(ctx, dir, target, key) == nil {
				t.Fatal("unsigned test kit accepted")
			}
			if err := os.WriteFile(filepath.Join(dir, release.Signature), ed25519.Sign(private, manifest), 0600); err != nil {
				t.Fatal(err)
			}
			if err := release.Verify(ctx, dir, target, key); err != nil {
				t.Fatal(err)
			}
			if release.Verify(ctx, dir, release.Target{Version: release.WindowsDevelopment, Arch: "amd64"}, key) == nil {
				t.Fatal("clean installer target accepted")
			}
			if name == "Full" {
				p := TrialPaths{FullDir: dir}
				verify := func(ctx context.Context) (string, error) {
					pin := new(TrialLock)
					id, err := pin.VerifyTrial(ctx, p, key)
					same, daemon, preserveErr := pin.VerifyPreservedTrial(ctx, p, key)
					if *preserveKit {
						if err == nil || preserveErr == nil && len(daemon) != 64 {
							t.Fatal("accepted same-device kit as a fresh login or lacked daemon proof")
						}
						id, err = same, preserveErr
					} else if preserveErr == nil {
						t.Fatal("accepted fresh login for same-device use")
					}
					if err == nil {
						if os.WriteFile(p.Core(true), []byte("change"), 0600) == nil {
							t.Fatal("unsigned replacement was allowed")
						}
					}
					if e := pin.Close(); e != nil {
						t.Fatal(e)
					}
					return id, err
				}
				if id, err := verify(ctx); err != nil || len(id) != 64 {
					t.Fatal("signed candidate rejected", err)
				}
				if err := os.WriteFile(filepath.Join(dir, "BUILD.txt"), []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := verify(ctx); err == nil {
					t.Fatal("tampered candidate accepted")
				}
			} else {
				if err := os.WriteFile(filepath.Join(dir, "observer-migrate.exe"), []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
				if release.Verify(ctx, dir, target, key) == nil {
					t.Fatal("replaced guard accepted")
				}
			}
		})
	}
}

func copyTrialFile(t *testing.T, from, to string) {
	t.Helper()
	r, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	w, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		if e := r.Close(); e != nil {
			t.Error(e)
		}
		t.Fatal(err)
	}
	_, err = io.Copy(w, r)
	e1, e2 := w.Close(), r.Close()
	if err != nil || e1 != nil || e2 != nil {
		t.Fatal("trial test copy failed")
	}
}
