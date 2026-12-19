// Command build-embedded checks the two independent Mihomo patch tracks.
// Staging never starts a VPN, installs an APK or changes a module cache.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

type track struct {
	dir, module, sum string
	patches          []string
}

var tracks = []track{
	{"metacubex-tailscale", "github.com/metacubex/tailscale@v0.0.0-20260821153257-ff0ecd818181", "h1:hWsSSzuCHe+WvPV1zhoJ8gXTXbp/5nhpPKxtpqgIXu0=", []string{"0001-magicsock-observer-hooks.patch", "0002-embedded-journal.patch"}},
	{"mihomo", "github.com/metacubex/mihomo@v1.19.34", "h1:+nkzw4xRehvk2ldLHMelXszd0ES1ysE/ArL92KPfQno=", []string{"0001-tailscale-observer-lifecycle.patch", "0002-tailscale-inbound-forwarding.patch", "0003-embedded-private-writer.patch", "0004-inbound-lifecycle.patch", "0005-inbound-profile-handoff.patch", "0006-synchronize-log-level.patch", "0007-embedded-enrollment-and-probes.patch", "0008-embedded-sample-clock.patch", "0009-ephemeral-profile-handoff.patch"}},
}

func main() {
	dir := flag.String("stage-dir", "", "leave a new patched tree under build instead of running the checks")
	out := flag.String("out", "", "also build Windows amd64 and Linux amd64/arm64 programs below a new build directory")
	mobile := flag.Bool("flclash", false, "check the pinned FlClash Android core and its original submodule instead of standalone Mihomo")
	lab := flag.Bool("inbound-lab", false, "with -out, build only offline Linux amd64 test programs for isolated Docker")
	flag.Parse()
	if flag.NArg() != 0 || (*dir != "" && *out != "") || (*mobile && *out != "") || (*lab && *out == "") {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	err := build(ctx, *dir, *out, *mobile, *lab)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "build Embedded:", err)
		os.Exit(1)
	}
}

func command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	c.Dir = dir
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	c.Env = append(c.Environ(), "GOWORK=off", "GOFLAGS=", "GOEXPERIMENT=", "GOTOOLCHAIN=local")
	return c
}

func stage(ctx context.Context, work string, item track) error {
	dir := filepath.Join(work, item.dir)
	return stageAt(ctx, dir, dir, item)
}

func stageAt(ctx context.Context, dir, patchRoot string, item track) error {
	cmd := command(ctx, ".", "go", "mod", "download", "-json", item.module)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("download pinned %s: %w", item.dir, err)
	}
	var meta struct{ Path, Version, Sum, Zip string }
	if json.Unmarshal(out.Bytes(), &meta) != nil || meta.Path+"@"+meta.Version != item.module || meta.Sum != item.sum || !filepath.IsAbs(meta.Zip) {
		return errors.New("unexpected upstream module")
	}
	if err := pinned.Extract(ctx, meta.Zip, dir, item.module, item.sum); err != nil {
		return err
	}
	for _, name := range item.patches {
		if err := applyPatch(ctx, patchRoot, item.dir, name); err != nil {
			return err
		}
	}
	return nil
}

func applyPatch(ctx context.Context, patchRoot, dir, name string) error {
	raw, err := os.ReadFile(filepath.Join("upstream", dir, name))
	if err != nil {
		return err
	}
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	for _, extra := range [][]string{{"--check"}, nil} {
		args := []string{"git", "-c", "core.autocrlf=false", "apply", "--whitespace=error-all", "--directory=" + filepath.ToSlash(patchRoot)}
		c := command(ctx, ".", append(args, extra...)...)
		c.Stdin = bytes.NewReader(raw)
		if err := c.Run(); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
	}
	fmt.Println(dir, name, "applied")
	return nil
}

func build(parent context.Context, stageName, outputName string, mobile, lab bool) (err error) {
	name := stageName
	if outputName != "" {
		name = outputName
	}
	if runtime.Version() != "go1.27.4" {
		return errors.New("use Go 1.27.4 for the integration checks")
	}
	if name != "" && (!regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$").MatchString(name) || !filepath.IsLocal(name)) {
		return errors.New("invalid staging name")
	}
	if err := os.MkdirAll("build", 0755); err != nil {
		return err
	}
	if info, err := os.Lstat("build"); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("expected local build directory")
	}
	dest := filepath.Join("build", name)
	if name != "" {
		if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
			return errors.New("choose a new staging directory")
		}
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Minute)
	defer cancel()
	work, err := os.MkdirTemp("build", "embedded-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	if mobile {
		return buildMobile(ctx, work, stageName, dest)
	}
	for _, item := range tracks {
		if err := stage(ctx, work, item); err != nil {
			return err
		}
	}
	dir := filepath.Join(work, "mihomo")
	if err := command(ctx, dir, "go", "mod", "edit", "-replace=github.com/metacubex/tailscale=../metacubex-tailscale", "-replace=github.com/molicherry/Tailnet-Observer=../../..").Run(); err != nil {
		return err
	}
	if stageName != "" {
		return os.Rename(work, dest)
	}
	if lab {
		return buildInboundLab(ctx, work, dir, dest)
	}
	if err := verify(ctx, dir); err != nil || outputName == "" {
		return err
	}
	out, err := filepath.Abs(filepath.Join(work, "programs"))
	if err != nil {
		return err
	}
	if err := os.Mkdir(out, 0755); err != nil {
		return err
	}
	for _, target := range []struct{ os, arch, ext string }{{"windows", "amd64", ".exe"}, {"linux", "amd64", ""}, {"linux", "arm64", ""}} {
		file := "mihomo-observer-" + target.os + "-" + target.arch + target.ext
		c := command(ctx, dir, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-tags=with_gvisor", "-ldflags=-s -w", "-o", filepath.Join(out, file), ".")
		c.Env = append(c.Env, "CGO_ENABLED=0", "GOOS="+target.os, "GOARCH="+target.arch)
		if err := c.Run(); err != nil {
			return fmt.Errorf("build %s: %w", file, err)
		}
		if err := checkProxyImage(filepath.Join(out, file), target.os, target.arch); err != nil {
			return fmt.Errorf("check %s: %w", file, err)
		}
		fmt.Println("Built and verified", file)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return errors.New("output location changed")
	}
	return os.Rename(out, dest)
}

func verify(ctx context.Context, dir string) error {
	if err := command(ctx, dir, "go", "test", "-mod=readonly", "-count=1", "-race", "-tags=with_gvisor", "-run", "^TestObserver", "github.com/metacubex/tailscale/wgengine/magicsock").Run(); err != nil {
		return fmt.Errorf("MetaCubeX observer: %w", err)
	}
	args := []string{"go", "test", "-mod=readonly", "-count=1", "-race", "-tags=with_gvisor", "-run", "^TestTailscale(Observer|Inbound)_", "./log", "./adapter", "./adapter/outbound", "./config", "./hub/executor"}
	if err := command(ctx, dir, args...).Run(); err != nil {
		return err
	}
	for _, tags := range []string{"with_gvisor", "with_gvisor,no_tailscale"} {
		c := command(ctx, dir, "go", "build", "-mod=readonly", "-tags="+tags, "./adapter", "./adapter/outbound", "./config", "./hub/executor")
		c.Env = append(c.Env, "CGO_ENABLED=0", "GOOS=android", "GOARCH=arm64")
		if err := c.Run(); err != nil {
			return fmt.Errorf("Android %s: %w", strings.ReplaceAll(tags, ",", "+"), err)
		}
		fmt.Println("Android arm64 adapter build passed", tags)
	}
	return nil
}
