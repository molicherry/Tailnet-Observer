package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func fixtureZip(t *testing.T, names []string, mode fs.FileMode) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	h := sha256.New()
	for _, name := range names {
		f := &zip.FileHeader{Name: name}
		f.SetMode(mode)
		entry, err := z.CreateHeader(f)
		if err != nil {
			t.Fatal(err)
		}
		const contents = "synthetic source\n"
		if _, err := io.WriteString(entry, contents); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(h, "%x  %s\n", sha256.Sum256([]byte(contents)), name)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "module.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path, "h1:" + base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func TestVerifyModuleContents(t *testing.T) {
	const name = upstream + "/pkg/source.go"
	file, h := fixtureZip(t, []string{name}, 0644)
	path := t.TempDir()
	if err := extract(t.Context(), file, path, h); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(path, "pkg", "source.go")); err != nil || string(got) != "synthetic source\n" {
		t.Fatal("extracted bytes differ", err)
	}
	if err := extract(t.Context(), file, t.TempDir(), moduleSum); err == nil {
		t.Fatal("wrong digest accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := extract(ctx, file, t.TempDir(), h); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		names []string
		mode  fs.FileMode
	}{
		{[]string{name, name}, 0644},
		{[]string{upstream + "/../outside"}, 0644},
		{[]string{upstream + "/pkg\\bad"}, 0644},
		{[]string{"other/source.go"}, 0644},
		{[]string{name}, os.ModeSymlink | 0777},
	} {
		file, h := fixtureZip(t, tc.names, tc.mode)
		dest := filepath.Join(t.TempDir(), "source")
		if err := extract(t.Context(), file, dest, h); err == nil {
			t.Errorf("accepted unexpected entry: %s, %v", tc.names, tc.mode)
		}
	}
}

func TestArchiveReproducibleAndPreservesLastKit(t *testing.T) {
	path := t.TempDir()
	dest := filepath.Join(path, "kit.zip")
	disk := filepath.Join(path, "notice")
	if err := os.WriteFile(disk, []byte("license\n"), 0600); err != nil {
		t.Fatal(err)
	}
	members := []member{{name: "bin/example", data: []byte("sample\n"), mode: 0755}, {name: "NOTICE", path: disk, mode: 0644}}
	temp := func() string { return filepath.Join(t.TempDir(), "part") }
	var original []byte
	for i := range 2 {
		if err := archive(t.Context(), temp(), dest, members, false); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(dest)
		if err != nil {
			t.Fatal(err)
		}
		if i != 0 && !bytes.Equal(original, got) {
			t.Fatal("non-reproducible archive")
		}
		original = got
	}
	zr, err := zip.NewReader(bytes.NewReader(original), int64(len(original)))
	if err != nil || len(zr.File) != 3 || zr.File[0].Mode() != 0755 || zr.File[1].Mode() != 0644 {
		t.Fatal("kit metadata", err)
	}
	manifest, err := fs.ReadFile(zr, "SHA256SUMS")
	expected := fmt.Sprintf("%x  bin/example\n%x  NOTICE\n", sha256.Sum256(members[0].data), sha256.Sum256([]byte("license\n")))
	if err != nil || string(manifest) != expected {
		t.Fatal("bad manifest", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := archive(ctx, temp(), dest, members, false); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled build published", err)
	}
	for _, list := range [][]member{
		nil, {members[0], members[0]},
		{{name: "SHA256SUMS", data: []byte("bad"), mode: 0644}},
		{{name: "../out", data: []byte("bad"), mode: 0644}},
		{{name: "missing", path: filepath.Join(path, "missing"), mode: 0644}},
		{{name: "root", path: path, mode: 0644}},
	} {
		if err := archive(t.Context(), temp(), dest, list, false); err == nil {
			t.Fatal("invalid input accepted")
		}
		if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(original, got) {
			t.Fatal("existing archive changed", err)
		}
	}
}
