//go:build windows && amd64 && integration && observer_setup_lab

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"github.com/molicherry/Tailnet-Observer/internal/winsetup"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
	"golang.org/x/sys/windows"
)

var (
	labMSI      = flag.String("msi-root", "", "absolute path to the unsigned x64 clean MSI release")
	labTrial    = flag.String("preserve-root", "", "absolute path to the unsigned x64 same-device migration kit")
	labMeasured = flag.Bool("measured-guards", false, "also build both standalone operators for the pinned Full inventory")
)

// Exercise the real offline assembly without ever running an installer or
// producing an authorized launcher. No test private key is saved to disk.
func TestSetupOffline(t *testing.T) {
	if runtime.Version() != pinned.OfficialGo || !filepath.IsAbs(*labMSI) || !filepath.IsAbs(*labTrial) {
		t.Fatal("set the pinned compiler and both input directories")
	}
	t.Chdir("../..")
	ctx, dir := t.Context(), t.TempDir()
	makePublic := func(name string) (string, ed25519.PublicKey, ed25519.PrivateKey) {
		t.Helper()
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { clear(priv) })
		raw, err := x509.MarshalPKIXPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name+".pem")
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: raw}), 0600); err != nil {
			t.Fatal(err)
		}
		return path, pub, priv
	}
	outerPath, outer, discard := makePublic("setup")
	clear(discard)
	msiPath, msi, msiKey := makePublic("clean")
	migrationPath, migration, migrationKey := makePublic("preserve")
	key := winsetup.Keys{Setup: hex.EncodeToString(outer), Migration: hex.EncodeToString(migration), Installer: hex.EncodeToString(msi)}
	stage := func(name, src string) {
		t.Helper()
		target := filepath.Join(dir, name)
		if err := os.Mkdir(target, 0700); err != nil {
			t.Fatal(err)
		}
		if err := winsetup.CopyPart(ctx, os.DirFS(src), target); err != nil {
			t.Fatal(err)
		}
	}
	stage("Clean", *labMSI)
	stage("Full", filepath.Join(*labTrial, "Full"))
	if err := buildRecovery(ctx, dir, key.Migration, []string{"CGO_ENABLED=0", "GOAMD64=v1"}); err != nil {
		t.Fatal(err)
	}
	if winsetup.CheckPayload(ctx, dir, key) == nil {
		t.Fatal("unsigned inputs accepted")
	}
	for _, part := range []string{"Clean", "Full", "Recovery"} {
		signKey := migrationKey
		if part == "Clean" {
			signKey = msiKey
		}
		root := filepath.Join(dir, part)
		doc, err := os.ReadFile(filepath.Join(root, release.Manifest))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(root, release.Signature)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("unsigned development inputs required")
		}
		if err := os.WriteFile(filepath.Join(root, release.Signature), ed25519.Sign(signKey, doc), 0600); err != nil {
			t.Fatal(err)
		}
		if part != "Recovery" && winsetup.CheckPayload(ctx, dir, key) == nil {
			t.Fatal("incomplete set accepted")
		}
	}
	clear(msiKey)
	if *labMeasured {
		verifyMeasuredGuards(t, dir, key, migrationPath, migrationKey)
	}
	clear(migrationKey)
	if err := winsetup.CheckPayload(ctx, dir, key); err != nil {
		t.Fatal(err)
	}
	for _, k := range []winsetup.Keys{{Setup: key.Setup, Migration: key.Migration}, {Setup: key.Setup, Installer: key.Installer}} {
		if err := winsetup.CheckPayload(ctx, dir, k); err != nil {
			t.Fatal(err)
		}
	}
	if winsetup.CheckPayload(ctx, dir, winsetup.Keys{Setup: key.Setup, Migration: key.Installer, Installer: key.Migration}) == nil {
		t.Fatal("swapped authorities accepted")
	}
	t.Log("separate authorities and signed .6 payloads verified")

	name := "setup-lab-" + key.Setup[:20]
	out := filepath.Join("build", name)
	if _, err := os.Lstat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("output already exists")
	}
	var output bytes.Buffer
	if err := pinned.Run(ctx, ".", nil, nil, &output, "go", "run", "-mod=readonly", "./scripts/build-windows-setup", "-out", name, "-setup-pub", outerPath, "-migration", dir, "-migration-pub", migrationPath, "-msi", filepath.Join(dir, "Clean"), "-msi-pub", msiPath); err != nil {
		t.Fatalf("assembly: %v %s", err, output.String())
	}
	defer func() {
		if err := os.RemoveAll(out); err != nil {
			t.Error(err)
		}
	}()
	path, err := filepath.Abs(out)
	if err != nil {
		t.Fatal(err)
	}
	var lock windowsfull.TrialLock
	verify := lock.VerifySetup(ctx, path, outer)
	if err := lock.Close(); err != nil || verify == nil {
		t.Fatal("unsigned outer launcher accepted", err)
	}
	data, err := os.ReadFile(filepath.Join(out, "BUILD.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// The outer asInvoker launcher returns to its original non-elevated
	// user after the verified runas child. Read both the actual launcher
	// and the independent record. A preview is not an installable result.
	// The payload includes other PE files with their own manifests.
	// Query RT_MANIFEST #1 of the outer executable without executing it.
	mod, err := windows.LoadLibraryEx(filepath.Join(out, windowsfull.SetupName), 0, windows.LOAD_LIBRARY_AS_DATAFILE_EXCLUSIVE|windows.LOAD_LIBRARY_AS_IMAGE_RESOURCE)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := windows.FreeLibrary(mod); err != nil {
			t.Error(err)
		}
	}()
	ref, err := windows.FindResource(mod, windows.ResourceID(1), windows.RT_MANIFEST)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := windows.LoadResourceData(mod, ref)
	if err != nil || bytes.Count(binary, []byte("requestedExecutionLevel")) != 1 ||
		!bytes.Contains(binary, []byte(`<requestedExecutionLevel level="asInvoker" uiAccess="false"/>`)) ||
		bytes.Count(data, []byte("\nExecution ")) != 1 || bytes.Count(data, []byte("\nElevation: ")) != 1 {
		t.Fatalf("launcher permissions or elevation mode: read=%v bytes=%d levels=%d asInvoker=%d executionLines=%d elevationLines=%d", err, len(binary), bytes.Count(binary, []byte("requestedExecutionLevel")), bytes.Count(binary, []byte(`<requestedExecutionLevel level="asInvoker" uiAccess="false"/>`)), bytes.Count(data, []byte("\nExecution ")), bytes.Count(data, []byte("\nElevation: ")))
	}
	for _, part := range []string{"Full manifest", "Clean manifest", "Recovery manifest", "\nExecution asInvoker\n", "\nElevation: pinned setup via runas. Background enrollment requires a separate approval.\n"} {
		if strings.Count(string(data), part) != 1 {
			t.Fatal("invalid build record", part)
		}
	}
	t.Log("combined x64 GUI assembled, unsigned outer launcher refused")
	for _, part := range []string{"Clean", "Full", "Recovery"} {
		p := filepath.Join(dir, part, "BUILD.txt")
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, append(bytes.Clone(b), '!'), 0600); err != nil {
			t.Fatal(err)
		}
		if winsetup.CheckPayload(ctx, dir, key) == nil {
			t.Fatal("changed", part)
		}
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := winsetup.CheckPayload(ctx, dir, key); err != nil {
		t.Fatal(err)
	}
	t.Log("tampering rejected in each signed inner component")
}

// A lab authority may authenticate its own operators, but can never satisfy
// the production recovery digest. Never emit a complete signed launcher here.
func verifyMeasuredGuards(t *testing.T, dir string, keys winsetup.Keys, public string, private ed25519.PrivateKey) {
	t.Helper()
	ctx := t.Context()
	full := filepath.Join(dir, "Full")
	if windowsfull.ManifestDigest(ctx, full) != windowsupdate.Full {
		t.Fatal("expected the two-build verified Full inventory")
	}
	for _, role := range []string{"Recovery", "Maintenance"} {
		managed := role == "Maintenance"
		name := "guard-lab-" + role + "-" + keys.Setup[:20]
		out, err := target(name, "amd64")
		if err != nil {
			t.Fatal(err)
		}
		if err := buildGuard(ctx, name, full, public, managed); err != nil {
			t.Fatal("build operator", role, err)
		}
		defer func() {
			if err := os.RemoveAll(out); err != nil {
				t.Error(err)
			}
		}()
		if !managed {
			if windowsfull.ManifestDigest(ctx, out) != windowsfull.ManifestDigest(ctx, filepath.Join(dir, "Recovery")) {
				t.Fatal("separate recovery build differs from paired build")
			}
			continue
		}
		dest := filepath.Join(dir, role)
		if err := os.Mkdir(dest, 0700); err != nil {
			t.Fatal(err)
		}
		if err := winsetup.CopyPart(ctx, os.DirFS(out), dest); err != nil {
			t.Fatal(err)
		}
		doc, err := os.ReadFile(filepath.Join(dest, release.Manifest))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dest, release.Signature), ed25519.Sign(private, doc), 0600); err != nil {
			t.Fatal(err)
		}
		var lock windowsfull.TrialLock
		if err := errors.Join(lock.VerifyMaintenance(ctx, dest, private.Public().(ed25519.PublicKey)), lock.Close()); err != nil {
			t.Fatal("local operator verification", err)
		}
		if winsetup.CheckPayload(ctx, dir, keys) == nil {
			t.Fatal("a lab recovery unexpectedly satisfied the production pin")
		}
		if err := os.RemoveAll(dest); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("separate recovery reproduced, maintenance verified, different-authority recovery rejected")
}
