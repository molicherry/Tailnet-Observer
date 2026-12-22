package windowsfull

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectDLL(t *testing.T) {
	// A private fixture exercises digest comparison without loading a DLL.
	data := []byte("synthetic bytes")
	sum := sha256.Sum256(data)
	pin := dllPin{int64(len(data)), hex.EncodeToString(sum[:])}
	dir := t.TempDir()
	path := filepath.Join(dir, "wintun.dll")
	check := func(want string) {
		t.Helper()
		if got, err := inspectDLL(t.Context(), dir, pin); err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	}
	check("missing")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	check("match")
	data[0] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	check("mismatch")
	if err := os.WriteFile(path, data[:1], 0600); err != nil {
		t.Fatal(err)
	}
	check("mismatch")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := inspectDLL(ctx, dir, pin); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	dir = t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "wintun.dll"), 0700); err != nil {
		t.Fatal(err)
	}
	check("unreadable")
	pin = dllPin{}
	check("unsupported_arch")
}

func TestMatchesPinnedWintun(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		p := wintun[arch]
		raw, err := hex.DecodeString(p.digest)
		if err != nil || len(raw) != sha256.Size {
			t.Fatal("bad fixture pin")
		}
		sum := [sha256.Size]byte(raw)
		if !MatchesPinnedWintun(arch, p.size, sum) || MatchesPinnedWintun(arch, p.size-1, sum) || MatchesPinnedWintun("other", p.size, sum) {
			t.Fatal("driver pin not bound to size and target")
		}
		sum[0] ^= 1
		if MatchesPinnedWintun(arch, p.size, sum) {
			t.Fatal("altered driver pin")
		}
	}
}
