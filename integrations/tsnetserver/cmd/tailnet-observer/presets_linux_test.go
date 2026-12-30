//go:build !observer_container

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
)

func TestLinuxPresetStorePrivateAtomicAndDiscardOnError(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	b := fullpath.NewBook("example", "demo", "local", nil)
	store := func(write bool, use func([]byte) ([]byte, error)) error {
		return withPresetStore(t.Context(), home, b, write, use)
	}
	dir := filepath.Join(home, pathDirectory)
	dest := filepath.Join(dir, b.StorageID()+".json")
	if err := store(false, func(before []byte) ([]byte, error) {
		if before != nil {
			t.Fatal("unexpected data")
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read created file")
	}
	expect, err := b.Empty()
	if err != nil {
		t.Fatal(err)
	}
	put := func([]byte) ([]byte, error) { return expect, nil }
	if err := store(true, put); err != nil {
		t.Fatal(err)
	}
	if err := store(true, func(before []byte) ([]byte, error) {
		if !bytes.Equal(before, expect) {
			t.Fatal("previous version not readable")
		}
		if store(true, put) == nil {
			t.Fatal("second writer")
		}
		return []byte("partial"), errCore
	}); err == nil {
		t.Fatal("reported success")
	}
	ctx, cancel := context.WithCancel(t.Context())
	if err := withPresetStore(ctx, home, b, true, func([]byte) ([]byte, error) { cancel(); return []byte("cancelled"), nil }); err == nil {
		t.Fatal("cancellation ignored")
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, expect) {
		t.Fatal("lost prior value")
	}
	if err := os.Chmod(dest, 0644); err != nil || store(false, put) == nil {
		t.Fatal("public file accepted")
	}
	if err := os.Chmod(dest, 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "alias")
	if err := os.Link(dest, alias); err != nil || store(true, put) == nil {
		t.Fatal("hard link accepted")
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(alias, dest); err != nil || store(false, put) == nil || store(true, put) == nil {
		t.Fatal("symbolic link accepted")
	}
	if err := os.Chmod(dir, 0755); err != nil || store(false, put) == nil {
		t.Fatal("permissive directory accepted")
	}
}
