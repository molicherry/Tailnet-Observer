package busyboxfull

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"testing"
	"testing/fstest"
)

func sampleTree() fstest.MapFS {
	files := fstest.MapFS{}
	var sums bytes.Buffer
	for _, name := range Files() {
		data := []byte("synthetic " + name)
		files[name] = &fstest.MapFile{Data: data}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(data), name)
	}
	files[Manifest] = &fstest.MapFile{Data: sums.Bytes()}
	return files
}

func TestVerifyClosedTree(t *testing.T) {
	accept := func(string, fs.FileInfo) bool { return true }
	if err := Verify(t.Context(), sampleTree(), accept); err != nil {
		t.Fatal(err)
	}
	for _, name := range append(Files(), Manifest) {
		t.Run("missing/"+name, func(t *testing.T) {
			m := sampleTree()
			delete(m, name)
			if !errors.Is(Verify(t.Context(), m, accept), ErrInvalid) {
				t.Fatal("accepted missing member")
			}
		})
		t.Run("tamper/"+name, func(t *testing.T) {
			m := sampleTree()
			m[name].Data[0] ^= 1
			if !errors.Is(Verify(t.Context(), m, accept), ErrInvalid) {
				t.Fatal("accepted changed contents")
			}
		})
	}
	for name, change := range map[string]func(fstest.MapFS){
		"extra executable":  func(m fstest.MapFS) { m["bin/observer-migrate"] = &fstest.MapFile{Data: []byte("x")} },
		"extra directory":   func(m fstest.MapFS) { m["state"] = &fstest.MapFile{Mode: fs.ModeDir} },
		"symlink":           func(m fstest.MapFS) { m["bin/tailscale"].Mode = fs.ModeSymlink },
		"symlink directory": func(m fstest.MapFS) { m["bin"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("elsewhere")} },
		"fifo":              func(m fstest.MapFS) { m["bin/tailscaled"].Mode = fs.ModeNamedPipe },
		"empty member":      func(m fstest.MapFS) { m["licenses/NOTICE"].Data = nil },
		"trailing item":     func(m fstest.MapFS) { m[Manifest].Data = append(m[Manifest].Data, m[Manifest].Data...) },
		"invalid path": func(m fstest.MapFS) {
			m[Manifest].Data = bytes.Replace(m[Manifest].Data, []byte("bin/tailscale"), []byte("../tailscale"), 1)
		},
		"truncated": func(m fstest.MapFS) { m[Manifest].Data = bytes.TrimRight(m[Manifest].Data, "\n") },
		"overlong":  func(m fstest.MapFS) { m[Manifest].Data = make([]byte, 4097) },
	} {
		t.Run(name, func(t *testing.T) {
			m := sampleTree()
			change(m)
			if !errors.Is(Verify(t.Context(), m, accept), ErrInvalid) {
				t.Fatal("accepted invalid package")
			}
		})
	}
	for _, reject := range []string{".", "bin", "licenses", "bin/tailnet-observer", Manifest} {
		if !errors.Is(Verify(t.Context(), sampleTree(), func(name string, _ fs.FileInfo) bool { return name != reject }), ErrInvalid) {
			t.Errorf("ignored permissions for %q", reject)
		}
	}
}

func TestVerifyCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(Verify(ctx, sampleTree(), func(string, fs.FileInfo) bool { t.Fatal("checked after cancellation"); return false }), context.Canceled) {
		t.Fatal("cancellation not propagated")
	}
	r := contextReader{ctx, bytes.NewReader([]byte("synthetic"))}
	if n, err := r.Read(make([]byte, 8)); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("read after cancellation, n=%d err=%v", n, err)
	}
}
