//go:build windows && amd64 && integration && observer_setup_release

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

var (
	deliveryDir = flag.String("delivery", "", "unpacked signed x64 setup directory")
	deliveryPub = flag.String("delivery-pub", "", "independently obtained setup public PEM")
	cleanDir    = flag.String("signed-msi", "", "signed clean MSI directory")
	cleanPub    = flag.String("signed-msi-pub", "", "independently obtained clean MSI public PEM")
	pairDir     = flag.String("signed-pair", "", "signed Full and Recovery pair")
	pairPub     = flag.String("signed-pair-pub", "", "independently obtained preserve public PEM")
)

// Reproduce the complete delivery from reviewed inner releases. Do not
// launch the installer or put the outer signature in the rebuild directory.
func TestSetupRelease(t *testing.T) {
	ctx := t.Context()
	o := options{name: "setup-check-" + rand.Text(), installer: *cleanDir, migration: *pairDir}
	for _, path := range []string{*deliveryDir, *deliveryPub, *cleanDir, *cleanPub, *pairDir, *pairPub} {
		if !filepath.IsAbs(path) {
			t.Fatal("explicit absolute paths required for all three releases and public keys")
		}
	}
	for path, dest := range map[*string]*string{
		deliveryPub: &o.keys.Setup, cleanPub: &o.keys.Installer, pairPub: &o.keys.Migration,
	} {
		key, err := pinned.ReadReleasePublicKey(*path)
		if err != nil {
			t.Fatal(err)
		}
		*dest = key
	}
	if !o.valid() {
		t.Fatal("expected independent setup, clean MSI and preserve keys")
	}
	key, err := hex.DecodeString(o.keys.Setup)
	if err != nil {
		t.Fatal(err)
	}
	var lock windowsfull.TrialLock
	defer func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := lock.VerifySetup(ctx, *deliveryDir, key); err != nil {
		t.Fatal("delivery failed the launcher's signature or file checks", err)
	}
	if err := checkLauncher(filepath.Join(*deliveryDir, windowsfull.SetupName), "requireAdministrator"); err != nil {
		t.Fatal("unexpected GUI or privilege request", err)
	}
	t.Chdir("../..")
	if err := build(ctx, o); err != nil {
		t.Fatal("could not independently reproduce setup", err)
	}
	rebuilt := filepath.Join("build", o.name)
	defer func() {
		if err := os.RemoveAll(rebuilt); err != nil {
			t.Error(err)
		}
	}()
	// Compare the freshly generated canonical inventory and manifest to
	// the pinned and already measured package, not just the version label.
	for _, name := range []string{release.Sums, release.Manifest} {
		want, err := os.ReadFile(filepath.Join(*deliveryDir, name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(rebuilt, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal("signed delivery differs from rebuild", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(rebuilt, release.Signature)); !os.IsNotExist(err) {
		t.Fatal("rebuild must remain unsigned")
	}
	t.Log("signed setup reproduced from the reviewed MSI, Full and Recovery")
}
