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
	"github.com/molicherry/Tailnet-Observer/internal/winsetup"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

var (
	labMSI   = flag.String("msi-root", "", "absolute path to the unsigned x64 clean MSI release")
	labTrial = flag.String("preserve-root", "", "absolute path to the unsigned x64 same-device migration kit")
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
	for _, part := range []string{"Full manifest", "Clean manifest", "Recovery manifest", "Execution requireAdministrator"} {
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
