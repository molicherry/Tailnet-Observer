//go:build windows && amd64 && integration && observer_setup_release

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/winsetup"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

var (
	deliveryDir = flag.String("delivery", "", "unpacked signed x64 setup directory")
	deliveryPub = flag.String("delivery-pub", "", "independently obtained setup public PEM")
	cleanDir    = flag.String("signed-msi", "", "signed clean MSI directory")
	cleanPub    = flag.String("signed-msi-pub", "", "independently obtained clean MSI public PEM")
	pairDir     = flag.String("signed-pair", "", "signed Full and Recovery pair")
	pairPub     = flag.String("signed-pair-pub", "", "independently obtained preserve public PEM")
	priorPair   = flag.String("previous-migration", "", "optional previous pair pinned by this launcher")
	stablePair  = flag.String("stable-migration", "", "optional 14-release pair pinned by this launcher")
	clientFile  = flag.String("customer-setup", "", "absolute path to the single delivered setup image")
)

// Reproduce the complete delivery from reviewed inner releases. Do not
// launch the installer or put the outer signature in the rebuild directory.
func TestSetupRelease(t *testing.T) {
	ctx := t.Context()
	o := options{name: "setup-check-" + rand.Text(), installer: *cleanDir, migration: *pairDir, previous: *priorPair, stable: *stablePair}
	if o.previous != "" && !filepath.IsAbs(o.previous) || o.stable != "" && !filepath.IsAbs(o.stable) {
		t.Fatal("explicit absolute previous release required")
	}
	for _, path := range []string{*deliveryDir, *deliveryPub, *cleanDir, *cleanPub, *pairDir, *pairPub, *clientFile} {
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
	if err := checkLauncher(filepath.Join(*deliveryDir, windowsfull.SetupName), "asInvoker"); err != nil {
		t.Fatal("unexpected GUI or privilege request", err)
	}
	if err := lock.VerifySetupFile(ctx, *clientFile, key); err != nil {
		t.Fatal("client failed self-contained verification", err)
	}
	if err := checkLauncher(*clientFile, "asInvoker"); err != nil {
		t.Fatal("unexpected packaged launcher", err)
	}
	expected, delivered := sha256.New(), sha256.New()
	if err := release.PackSetup(ctx, *deliveryDir, key, expected); err != nil {
		t.Fatal(err)
	}
	client, err := os.Open(*clientFile)
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := io.Copy(delivered, client)
	if client.Close() != nil || readErr != nil || !bytes.Equal(expected.Sum(nil), delivered.Sum(nil)) {
		t.Fatal("published single executable differs from the signed directory")
	}
	checkDistributionRejection(t, key)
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
	t.Run("desktop-delivery", func(t *testing.T) {
		checkDesktopDelivery(t, o)
	})
	t.Log("signed setup reproduced from the reviewed MSI, Full and Recovery")
}

// The signed launcher's go:embed data must contain the actual desktop
// programs and notices. Exercise the same copy and pin operations used
// across UAC without writing Program Files or launching either program.
func checkDesktopDelivery(t *testing.T, o options) {
	t.Helper()
	ctx := t.Context()
	// DesktopModule writes a relative module replacement. Stage it at
	// the same depth and on the same drive as build(), even when Windows
	// TEMP is on a different volume. Keep the mock installation separate.
	root, err := filepath.Abs("build")
	if err != nil || windowsfull.TrialLocation(ctx, root, true) != "present" {
		t.Fatal("verified build directory required")
	}
	work, err := os.MkdirTemp(root, ".setup-review-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if filepath.Dir(work) != root {
			t.Fatal("unexpected desktop review directory")
		}
		if err := os.RemoveAll(work); err != nil {
			t.Error(err)
		}
	})
	if _, err := o.materialize(ctx, work); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(work, "payload", "Desktop")
	record, err := os.ReadFile(filepath.Join(source, "BUILD.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"LICENSE", "NOTICE"} {
		original, err := os.ReadFile(name)
		if err != nil || len(original) == 0 || !bytes.Contains(record, original) {
			t.Fatal("missing project terms in desktop delivery", name, err)
		}
	}
	files := os.DirFS(source)
	body, err := os.ReadFile(filepath.Join(*deliveryDir, windowsfull.SetupName))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range windowsfull.DesktopFiles() {
		data, err := os.ReadFile(filepath.Join(source, name))
		if err != nil || len(data) == 0 || !bytes.Contains(body, data) {
			t.Fatal("missing desktop payload in signed launcher", name, err)
		}
	}
	dest := filepath.Join(t.TempDir(), windowsfull.DesktopDirectory)
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := winsetup.CopyPart(ctx, files, dest); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		var lock windowsfull.TrialLock
		err := lock.PinDesktop(ctx, dest, files)
		if closeErr := lock.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if (err == nil) != want {
			t.Fatalf("desktop match wanted %t, got %v", want, err)
		}
	}
	check(true)
	if err := winsetup.CopyPart(ctx, files, dest); err == nil {
		t.Fatal("second copy overwrote installed components")
	}
	check(true)
	program := filepath.Join(dest, "observer-agent-full.exe")
	modified, err := os.ReadFile(program)
	if err != nil || len(modified) == 0 {
		t.Fatal("missing companion agent", err)
	}
	modified[len(modified)-1] ^= 1
	if err := os.WriteFile(program, modified, 0600); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := winsetup.CopyPart(ctx, files, dest); err == nil {
		t.Fatal("different installed agent overwritten")
	}
	if got, err := os.ReadFile(program); err != nil || !bytes.Equal(got, modified) {
		t.Fatal("changed bytes in existing directory", err)
	}
}

// Exercise the final bytes, including the boundary between the signed
// executable and its notices. Corruptions are confined to reader buffers.
type changedSetup struct {
	io.ReaderAt
	offset int64
}

func (r changedSetup) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.ReaderAt.ReadAt(p, off)
	if r.offset >= off && r.offset < off+int64(n) {
		p[r.offset-off] ^= 1
	}
	return n, err
}

func checkDistributionRejection(t *testing.T, key ed25519.PublicKey) {
	t.Helper()
	body, err := os.Stat(filepath.Join(*deliveryDir, windowsfull.SetupName))
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(*clientFile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	info, err := file.Stat()
	if err != nil || info.Size() <= body.Size() {
		t.Fatal("missing metadata", err)
	}
	for _, pos := range []int64{0, body.Size() / 2, body.Size() - 1, body.Size(), body.Size() + 44, info.Size() - 1} {
		if release.VerifySetupFile(t.Context(), changedSetup{file, pos}, info.Size(), key) == nil {
			t.Fatal("modified setup accepted at", pos)
		}
	}
	if release.VerifySetupFile(t.Context(), file, info.Size()-1, key) == nil || release.VerifySetupFile(t.Context(), file, body.Size(), key) == nil {
		t.Fatal("incomplete download accepted")
	}
	for _, path := range []string{*cleanPub, *pairPub} {
		pub, err := pinned.ReadReleasePublicKey(path)
		if err != nil {
			t.Fatal(err)
		}
		wrong, err := hex.DecodeString(pub)
		if err != nil || len(wrong) != ed25519.PublicKeySize || release.VerifySetupFile(t.Context(), file, info.Size(), wrong) == nil {
			t.Fatal("verification with another release role")
		}
	}
	if err := release.VerifySetupFile(t.Context(), file, info.Size(), key); err != nil {
		t.Fatal("original file no longer verified", err)
	}
	t.Log("final setup rejected six byte changes, two truncations and two other signing roles")
}
