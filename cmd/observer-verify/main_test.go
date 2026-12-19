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
