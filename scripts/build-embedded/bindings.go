package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Only generate Java/Go/JNI sources. AAR packaging requires a separately
// provisioned Android SDK and NDK. Do not fetch SDKs or sign an application.
func verifyBindings(ctx context.Context, work, core string) error {
	abs, err := filepath.Abs(work)
	if err != nil {
		return err
	}
	tool := filepath.Join(abs, "gobind")
	if runtime.GOOS == "windows" {
		tool += ".exe"
	}
	if err := command(ctx, core, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", tool, "golang.org/x/mobile/cmd/gobind").Run(); err != nil {
		return fmt.Errorf("build pinned gobind: %w", err)
	}
	// Never reuse the patched source tree as the control.
	stock := filepath.Join(work, "stock", "core")
	cleanCore, cleanProxy := appCore, appProxy
	cleanCore.patches, cleanProxy.patches = nil, nil
	if err := stageAt(ctx, stock, stock, cleanCore); err != nil {
		return err
	}
	if err := stageAt(ctx, filepath.Join(stock, "Clash.Meta"), stock, cleanProxy); err != nil {
		return err
	}
	generate := func(dir, name string) (map[string][32]byte, error) {
		env := []string{"GOOS=android", "GOARCH=arm64", "CGO_ENABLED=0", "GOFLAGS=-mod=readonly"}
		list := command(ctx, dir, "go", "list", "-mod=readonly", "-deps", "-tags=with_gvisor", "./mobile")
		list.Env = append(list.Env, env...)
		list.Stdout = nil
		if err := list.Run(); err != nil {
			return nil, fmt.Errorf("resolve %s mobile dependencies: %w", name, err)
		}
		out := filepath.Join(abs, name+"-bindings")
		c := command(ctx, dir, tool, "-lang=go,java", "-javapkg=com.follow.clash.core", "-tags=with_gvisor", "-outdir="+out, "./mobile")
		c.Env = append(c.Env, env...)
		if err := c.Run(); err != nil {
			return nil, fmt.Errorf("generate %s mobile bindings: %w", name, err)
		}
		return bindingDigests(ctx, out)
	}
	original, err := generate(stock, "stock")
	if err != nil {
		return err
	}
	modified, err := generate(core, "enhanced")
	if err != nil {
		return err
	}
	if !maps.Equal(original, modified) {
		return errors.New("FlClash generated bindings differ from stock")
	}
	fmt.Printf("Verified %d identical Java, Go and JNI files against the original FlClash core. No AAR or APK packaged.\n", len(original))
	return nil
}

func bindingDigests(ctx context.Context, dir string) (map[string][32]byte, error) {
	sums := map[string][32]byte{}
	if err := fs.WalkDir(os.DirFS(dir), ".", func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() || len(sums) >= 64 {
			return errors.New("invalid gobind output")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() == 0 || info.Size() > 4<<20 {
			return errors.New("invalid binding size")
		}
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			return err
		}
		if strings.HasSuffix(p, "/Mobile.java") && (!strings.Contains(string(data), "package com.follow.clash.core.mobile;") || !strings.Contains(string(data), "native void invokeMethod(") || !strings.Contains(string(data), "native boolean startTun(")) {
			return errors.New("mobile binding is missing expected methods")
		}
		sums[p] = sha256.Sum256(data)
		return nil
	}); err != nil {
		return nil, err
	}
	for _, key := range []string{"java/com/follow/clash/core/mobile/Mobile.java", "java/com/follow/clash/core/mobile/ResultHandler.java", "java/com/follow/clash/core/mobile/TunHandler.java", "src/gobind/mobile_android.c", "src/gobind/go_mobilemain.go", "src/gobind/seq_android.h"} {
		if _, ok := sums[key]; !ok {
			return nil, errors.New("missing binding file")
		}
	}
	return sums, nil
}
