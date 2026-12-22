package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func TestDetachedSignatureCLI(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "BUILD.txt"), []byte("local test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := release.Prepare(t.Context(), dir, release.Target{Version: "v0.0.0-test", Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(priv)
	args := []string{"-public-key", hex.EncodeToString(pub), "-version", "v0.0.0-test", dir}
	check := func(want int) {
		t.Helper()
		var out, diag bytes.Buffer
		if got := run(t.Context(), args, &out, &diag); got != want || (out.Len() != 0) != (want == 0) || strings.Contains(diag.String(), dir) {
			t.Fatal("unexpected CLI result", got)
		}
	}
	check(1)
	data, err := os.ReadFile(filepath.Join(dir, release.Manifest))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, release.Signature), ed25519.Sign(priv, data), 0600); err != nil {
		t.Fatal(err)
	}
	check(0)
	args[1] = "invalid"
	check(2)
}

func TestVerifySingleInstaller(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"BUILD.txt", "Go-LICENSE.txt", "Sys-LICENSE.txt", release.SetupName} {
		content := "test marker"
		if name == "BUILD.txt" {
			content += "\n" + release.SingleSetupRecord + "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := release.Prepare(t.Context(), dir, release.Target{Version: release.WindowsSetup, Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(priv)
	doc, err := os.ReadFile(filepath.Join(dir, release.Manifest))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, release.Signature), ed25519.Sign(priv, doc), 0600); err != nil {
		t.Fatal(err)
	}
	var image bytes.Buffer
	if err := release.PackSetup(t.Context(), dir, pub, &image); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), release.SetupName)
	if err := os.WriteFile(file, image.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(version, arch, path string, want int) {
		t.Helper()
		var out, diag bytes.Buffer
		args := []string{"-public-key", hex.EncodeToString(pub), "-version", version, "-arch", arch, "-setup-file", path}
		if got := run(t.Context(), args, &out, &diag); got != want || (out.Len() != 0) != (want == 0) || strings.Contains(diag.String(), path) {
			t.Fatal("unexpected verifier result", got)
		}
	}
	check(release.WindowsSetup, "amd64", file, 0)
	check(release.WindowsSetup, "amd64", dir, 1)
	check(release.WindowsSetup, "amd64", filepath.Join(dir, release.SetupName), 1)
	check(release.WindowsRecovery, "amd64", file, 2)
	check(release.WindowsSetup, "arm64", file, 2)
	if err := os.Truncate(file, int64(image.Len()-1)); err != nil {
		t.Fatal(err)
	}
	check(release.WindowsSetup, "amd64", file, 1)
}
