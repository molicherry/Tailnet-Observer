//go:build windows && amd64 && integration && observer_setup_release && observer_previous_desktop

package main

import (
	"bytes"
	"encoding/hex"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

var priorVersion = flag.String("previous-desktop-version", "21h", "signed desktop revision")

// Check historical compatibility against a separately signed inventory.
// Rebuilding a historical release with the current source is not a valid
// test of its published contents. TestSetupRelease remains mandatory
// for every new release.
func TestPriorDesktopInventory(t *testing.T) {
	ctx := t.Context()
	raw, err := pinned.ReadReleasePublicKey(*deliveryPub)
	if err != nil {
		t.Fatal(err)
	}
	key, err := hex.DecodeString(raw)
	if err != nil {
		t.Fatal(err)
	}
	var lock windowsfull.TrialLock
	t.Cleanup(func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	})
	if lock.VerifySetup(ctx, *deliveryDir, key) != nil || lock.VerifySetupFile(ctx, *clientFile, key) != nil {
		t.Fatal("signed desktop delivery required")
	}
	record, err := os.ReadFile(filepath.Join(*deliveryDir, "BUILD.txt"))
	if err != nil {
		t.Fatal(err)
	}
	old := windowsfull.Desktop21h()
	if *priorVersion == "22b" {
		old = windowsfull.Desktop22b()
	} else if *priorVersion == "22d" {
		old = windowsfull.Desktop22d()
	} else if *priorVersion == "22e" {
		old = windowsfull.Desktop22e()
	} else if *priorVersion == "23a" {
		old = windowsfull.Desktop23a()
	} else if *priorVersion == "23b" {
		old = windowsfull.Desktop23b()
	} else if *priorVersion == "23c" {
		old = windowsfull.Desktop23c()
	} else if *priorVersion == "23d" {
		old = windowsfull.Desktop23d()
	} else if *priorVersion != "21h" {
		t.Fatal("unknown previous desktop revision")
	}
	if len(old) != len(windowsfull.DesktopFiles()) || bytes.Count(record, []byte("\nDesktop/")) != len(old) {
		t.Fatal("desktop inventory size mismatch")
	}
	for _, name := range windowsfull.DesktopFiles() {
		if len(old[name]) != 64 || bytes.Count(record, []byte("\nDesktop/"+name+" SHA-256 "+old[name]+"\n")) != 1 {
			t.Fatal("unverified desktop predecessor", name)
		}
	}
}
