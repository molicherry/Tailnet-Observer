package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTransferSet(t *testing.T) {
	root := t.TempDir()
	temp := func() string { return filepath.Join(t.TempDir(), "kit.zip") }
	plain := filepath.Join(root, kitName)
	members := []member{
		{name: "bin/example", data: []byte("test executable"), mode: 0755},
		{name: "licenses/notice", data: []byte("example license"), mode: 0644},
	}
	if err := archive(t.Context(), temp(), plain, members, false); err != nil {
		t.Fatal(err)
	}
	read := func(file string) []byte {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	expected := read(plain)
	for _, name := range []string{"test-a", "test_b"} {
		dest, err := transferTarget(root, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := archive(t.Context(), temp(), dest, members, true); err != nil {
			t.Fatal(err)
		}
		if files, err := os.ReadDir(dest); err != nil || len(files) != 3 {
			t.Fatalf("incomplete or extra transfer output: %v", err)
		}
		manifest := fmt.Sprintf("%x  full.zip.001\n", sha256.Sum256(expected))
		if !bytes.Equal(read(filepath.Join(dest, kitName)), expected) ||
			!bytes.Equal(read(filepath.Join(dest, "full.zip.001")), expected) ||
			string(read(filepath.Join(dest, "TRANSFER.sha256"))) != manifest {
			t.Fatal("the kit, volume or manifest changed")
		}
		if _, err := transferTarget(root, name); err == nil {
			t.Fatal("existing directory accepted")
		}
		if err := archive(t.Context(), temp(), dest, members, true); err == nil || !bytes.Equal(read(filepath.Join(dest, kitName)), expected) {
			t.Fatal("existing transfer set replaced")
		}
	}
}

func TestTransferBoundaries(t *testing.T) {
	for _, size := range []int{volumeBytes - 1, volumeBytes, volumeBytes + 1, 2*volumeBytes + 31} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			root := t.TempDir()
			data := make([]byte, size)
			for i := range data {
				data[i] = byte(i % 251)
			}
			sum := sha256.Sum256(data)
			got, err := splitKit(t.Context(), bytes.NewReader(data), root, sum[:])
			if err != nil {
				t.Fatal(err)
			}
			files, err := os.ReadDir(root)
			if err != nil || len(files) != (size+volumeBytes-1)/volumeBytes {
				t.Fatalf("unexpected volume count: %v", err)
			}
			var checks strings.Builder
			for i, file := range files {
				name := fmt.Sprintf("full.zip.%03d", i+1)
				raw, err := os.ReadFile(filepath.Join(root, name))
				if err != nil || file.Name() != name || !bytes.Equal(raw, data[i*volumeBytes:min(size, (i+1)*volumeBytes)]) {
					t.Fatalf("volume %d did not reproduce its exact byte range", i+1)
				}
				fmt.Fprintf(&checks, "%x  %s\n", sha256.Sum256(raw), name)
			}
			if got != checks.String() {
				t.Fatal("incorrect volume digests")
			}
		})
	}
}

func TestTransferRejectsIncompleteOrUnsafeOutput(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"", ".", "..", "../dir", "dir/sub", `dir\sub`, "/abs", "a:b", "-options", "a.", "x\n", strings.Repeat("a", 65)} {
		if _, err := transferTarget(root, bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	dest := filepath.Join(root, "set")
	for _, data := range [][]byte{nil, []byte("wrong contents")} {
		tmp := filepath.Join(t.TempDir(), "kit.zip")
		if err := os.WriteFile(tmp, data, 0600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(nil)
		if err := publishTransfer(t.Context(), tmp, dest, sum[:]); err == nil {
			t.Fatal("published an empty or mismatched set")
		}
		if _, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("partial transfer set became visible", err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	raw := []byte("source")
	sum := sha256.Sum256(raw)
	if _, err := splitKit(ctx, bytes.NewReader(raw), root, sum[:]); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored", err)
	}
	first := filepath.Join(root, "full.zip.001")
	if err := os.WriteFile(first, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := splitKit(t.Context(), bytes.NewReader(raw), root, sum[:]); !errors.Is(err, fs.ErrExist) {
		t.Fatal("existing part accepted", err)
	}
	if out, err := os.ReadFile(first); err != nil || string(out) != "original" {
		t.Fatal("existing part modified", err)
	}
}
