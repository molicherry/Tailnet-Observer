package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func TestPrepareOnlyApprovedImageAndFreshOutput(t *testing.T) {
	dir := t.TempDir()
	name := func(p string) string { return filepath.Join(dir, p) }
	write := func(p string, data []byte) {
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(name("BUILD.txt"), []byte("synthetic\n"+release.SingleSetupRecord+"\n"+release.UpdateVersionLine+"25j\n"))
	write(name("Sys-LICENSE.txt"), []byte("fixture"))
	write(name("Go-LICENSE.txt"), []byte("fixture"))
	exe := name(release.SetupName)
	write(exe, bytes.Repeat([]byte("not an executable"), 5000))
	ctx := t.Context()
	if err := release.Prepare(ctx, dir, release.Target{Version: release.WindowsSetup, Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	manifest, err := os.ReadFile(name(release.Manifest))
	if err != nil {
		t.Fatal(err)
	}
	write(name(release.Signature), ed25519.Sign(key, manifest))
	var data bytes.Buffer
	if err := release.PackSetup(ctx, dir, pub, &data); err != nil {
		t.Fatal(err)
	}
	write(exe, data.Bytes())
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	pemFile := name("setup.pem")
	write(pemFile, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	out := name("preview.json")
	call := func(pub, version, channel string) error {
		return prepare(ctx, exe, pub, channel, version, 3, 1800000000, 1800086400, out)
	}
	if call("", "25j", "preview") == nil || call(pemFile, "25i", "preview") == nil || call(pemFile, "25j", "stable") == nil {
		t.Fatal("invalid inputs accepted")
	}
	if err := call(pemFile, "25j", "preview"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Contains(got, []byte("\"version\":\"25j\"")) || !bytes.HasSuffix(got, []byte("\n")) {
		t.Fatal("record not canonical")
	}
	write(out, []byte("already exists"))
	if call(pemFile, "25j", "preview") == nil {
		t.Fatal("reused output")
	}
	got, err = os.ReadFile(out)
	if err != nil || string(got) != "already exists" {
		t.Fatal("prior file changed")
	}
}
