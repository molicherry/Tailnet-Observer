package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	cu "github.com/molicherry/Tailnet-Observer/internal/clientupdate"
	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func TestUpdateExclusiveStageAndLaunch(t *testing.T) {
	ctx := t.Context()
	dir, e := privateUpdateDir(ctx, t.TempDir())
	if e != nil {
		t.Fatal("directory", e)
	}
	fixture := []byte("inert fixture, never run")
	n := new(atomic.Int64)
	good := func(dst cu.Image) error {
		if _, e := dst.Write(fixture); e != nil {
			return e
		}
		return dst.Sync()
	}
	bad := func(dst cu.Image) error {
		if err := good(dst); err != nil {
			return err
		}
		return cu.ErrSignature
	}
	if _, e := stageUpdate(ctx, dir, n, bad); !errors.Is(e, cu.ErrSignature) {
		t.Fatalf("failed stage: %v", e)
	}
	if files, e := os.ReadDir(dir); e != nil || len(files) != 0 {
		t.Fatal("unverified file published")
	}
	n.Store(0)
	path, e := stageUpdate(ctx, dir, n, good)
	if e != nil || n.Load() != int64(len(fixture)) || filepath.Base(path) != release.SetupName {
		t.Fatalf("stage failed: %v", e)
	}
	if _, e := stageUpdate(ctx, dir, n, good); e == nil {
		t.Fatal("replacement")
	}
	verify := func(f *os.File, size int64) error {
		if size != int64(len(fixture)) {
			return cu.ErrSignature
		}
		b := make([]byte, len(fixture))
		if _, e := f.ReadAt(b, 0); e != nil || !bytes.Equal(b, fixture) {
			return cu.ErrSignature
		}
		return nil
	}
	calls := 0
	launch := func(name string) error {
		calls++
		if name != path {
			t.Fatal("wrong launch path")
		}
		if err := os.Rename(name, name+".different"); err == nil {
			t.Fatal("launched without a pin")
		}
		return nil
	}
	if err := launchUpdate(ctx, path, verify, launch); err != nil || calls != 1 {
		t.Fatalf("pinned handoff: %v", err)
	}
	if err := os.WriteFile(path, []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := launchUpdate(ctx, path, verify, launch); err == nil || calls != 1 {
		t.Fatal("replaced image accepted")
	}
	if err := os.WriteFile(path, fixture, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := launchUpdate(ctx, path, verify, launch); err == nil || calls != 1 {
		t.Fatal("new hardlink accepted")
	}
}
