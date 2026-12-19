package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

// The baseline and patched test use the same Go module bytes, toolchain,
// harness, flags and dependencies. The test binaries never enter the kit.
func buildLab(parent context.Context, name string) (err error) {
	if runtime.Version() != toolchain {
		return fmt.Errorf("use %s for the pinned upstream", toolchain)
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	if err := os.MkdirAll("build", 0755); err != nil {
		return err
	}
	if info, err := os.Lstat("build"); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("expected local build directory")
	}
	dest, err := transferTarget("build", name)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("build", "full-lab-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
	src := filepath.Join(tmp, "core")
	if err := pinned.StageOfficial(ctx, src); err != nil {
		return err
	}
	out, err := filepath.Abs(filepath.Join(tmp, "tests"))
	if err != nil {
		return err
	}
	if err := os.Mkdir(out, 0700); err != nil {
		return err
	}
	lab, err := filepath.Abs(filepath.Join("test", "phase3a", "testdata", "transport_test.go"))
	if err != nil {
		return err
	}
	env := []string{"GOOS=linux", "GOARCH=amd64", "GOAMD64=v1", "CGO_ENABLED=0"}
	compile := func(dir, name, pkg string) error {
		fmt.Println("Building", name)
		return pinned.Run(ctx, dir, env, nil, os.Stdout, "go", "test", "-c", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-mod=readonly", "-tags=integration,ts_omit_logtail,observer_full", "-o", filepath.Join(out, name), pkg)
	}
	if err := compile(src, "stock.test", lab); err != nil {
		return err
	}
	if err := pinned.PatchOfficial(ctx, src); err != nil {
		return err
	}
	if err := compile(src, "full.test", lab); err != nil {
		return err
	}
	if err := compile(".", "replay.test", "./internal/lite"); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(out, dest)
}
