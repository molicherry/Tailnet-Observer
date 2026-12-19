package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestServiceDirectoryLock(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := lockService(root)
	if err != nil {
		t.Fatal(err)
	}
	if next, err := lockService(root); err == nil {
		if next.Close() != nil {
			t.Fatal("second lock close failed")
		}
		t.Fatal("concurrent service accepted")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", filepath.Join(root, "private.sqlite")); err != nil {
		t.Fatal(err)
	}
	if _, err := lockService(root); err == nil {
		t.Fatal("database symlink accepted")
	}
}

func TestEnrollmentDoesNotClaimUnknownState(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := provisionNode(ctx, root); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	s, fresh, err := provisionNode(t.Context(), root)
	if err != nil || !fresh || s.Ephemeral || s.Store == nil || s.Hostname != "observer-server" {
		t.Fatal("incorrect fresh node settings")
	}
	if _, _, err := provisionNode(t.Context(), root); !errors.Is(err, errState) {
		t.Fatal("reused directory without verified enrollment")
	}
	if err := publishPrivate(t.Context(), filepath.Join(root, "enrolled-node"), []byte("test")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := provisionNode(t.Context(), root); err == nil {
		t.Fatal("accepted incomplete tsnet identity")
	}
}
