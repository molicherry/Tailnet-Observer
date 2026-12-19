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
	build := t.TempDir()
	dir := filepath.Join(build, "private-runtime")
	archive := filepath.Join(build, "observer-private-runtime.zip")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range append(members[:], "unrelated.tmp") {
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
	if err := pack(build); err != nil {
		t.Fatal(err)
	}
	original := read()
	z, err := zip.NewReader(bytes.NewReader(original), int64(len(original)))
	if err != nil || len(z.File) != len(members) {
		t.Fatalf("unexpected archive or unlisted file: %v", err)
	}
	for i, entry := range z.File {
		mode := os.FileMode(0644)
		if entry.Name == "observer-server" {
			mode = 0755
		}
		if entry.Name != members[i] || entry.CreatorVersion>>8 != 3 || entry.Mode() != mode {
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
	chosen := filepath.Join(dir, "observer-server")
	when := time.Unix(1800000000, 0)
	if err := os.Chtimes(chosen, when, when); err != nil {
		t.Fatal(err)
	}
	if err := pack(build); err != nil || !bytes.Equal(original, read()) {
		t.Fatalf("archive must be independent of local timestamps: %v", err)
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
		if err := pack(build); err == nil || !bytes.Equal(original, read()) {
			t.Fatalf("bad %s input must leave the previous archive untouched", invalid)
		}
		if invalid == "missing" {
			if err := os.WriteFile(chosen, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
}
