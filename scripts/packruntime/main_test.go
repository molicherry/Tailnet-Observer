package main

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPrivateKit(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) { checkKit(t, arch) })
	}
	if err := pack(t.TempDir(), "unknown"); err == nil {
		t.Fatal("unknown platform accepted")
	}
}

func checkKit(t *testing.T, arch string) {
	want, err := inventory(arch)
	if err != nil {
		t.Fatal(err)
	}
	build := t.TempDir()
	dir := staging(build, arch)
	if staging(build, "amd64") == staging(build, "arm64") {
		t.Fatal("platforms must not share their staging directory")
	}
	archive := filepath.Join(build, "observer-private-runtime.zip")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	all, err := inventory("amd64")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append(all, "unrelated.tmp") {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() []byte {
		b, err := os.ReadFile(archive)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if err := pack(build, arch); err != nil {
		t.Fatal(err)
	}
	original := read()
	z, err := zip.NewReader(bytes.NewReader(original), int64(len(original)))
	if err != nil || len(z.File) != len(want) {
		t.Fatalf("unexpected archive or unlisted file: %v", err)
	}
	gotFull := false
	for i, entry := range z.File {
		if entry.Name == "observer-full-linux-amd64.zip" {
			gotFull = true
		}
		mode := os.FileMode(0644)
		if entry.Name == "observer-server" {
			mode = 0755
		}
		if entry.Name != want[i] || entry.CreatorVersion>>8 != 3 || entry.Mode() != mode {
			t.Fatalf("unexpected name, creator or Unix mode for %q: %v", entry.Name, entry.Mode())
		}
		r, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(io.LimitReader(r, 128))
		if closeErr := r.Close(); err != nil || closeErr != nil || string(data) != entry.Name {
			t.Fatalf("read %q: %v, %v", entry.Name, err, closeErr)
		}
	}
	if gotFull != (arch == "amd64") {
		t.Fatal("wrong Full payload")
	}
	chosen := filepath.Join(dir, "observer-server")
	when := time.Unix(1800000000, 0)
	if err := os.Chtimes(chosen, when, when); err != nil {
		t.Fatal(err)
	}
	if err := pack(build, arch); err != nil || !bytes.Equal(original, read()) {
		t.Fatalf("archive must be independent of local timestamps: %v", err)
	}
	if gotFull {
		const name = "observer-full-linux-amd64.zip"
		full := filepath.Join(dir, name)
		if err := os.Remove(full); err != nil {
			t.Fatal(err)
		}
		if err := pack(build, arch); err == nil || !bytes.Equal(original, read()) {
			t.Fatal("missing Full silently produced a receiver-only archive")
		}
		if err := os.WriteFile(full, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if err := pack(build, arch); err != nil || !bytes.Equal(original, read()) {
			t.Fatal("restoring the missing Full kit did not recover the archive")
		}
	}
	for _, invalid := range []string{"missing", "empty", "directory"} {
		if err := os.Remove(chosen); err != nil {
			t.Fatal(err)
		}
		switch invalid {
		case "empty":
			if err := os.WriteFile(chosen, nil, 0600); err != nil {
				t.Fatal(err)
			}
		case "directory":
			if err := os.Mkdir(chosen, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := pack(build, arch); err == nil || !bytes.Equal(original, read()) {
			t.Fatalf("bad %s input must leave the previous archive untouched", invalid)
		}
		if invalid == "missing" {
			if err := os.WriteFile(chosen, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
}
