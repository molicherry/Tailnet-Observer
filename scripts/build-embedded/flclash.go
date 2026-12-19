package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The app module excludes Flutter and the nested gitlink in its Go archive.
// Use the exact two revisions in ADR-0001. A similarly named standalone
// Mihomo build is not a substitute for the pinned FlClash submodule.
var appCore = track{"flclash", "github.com/chen08209/FlClash/core@v0.0.0-20261126075533-deba70d80d2a", "h1:F/MoNHS2F0Bp91HbziSsYGMqAdvB+7Y47zxSHC5t0qI=", []string{"0001-embedded-core-dependencies.patch", "0002-protected-observer-network.patch"}}
var appProxy = track{"mihomo", "github.com/chen08209/Clash.Meta@v1.11.9-0.20261121052809-fea29264f541", "h1:4BSAapT7vtyWFBdmKjoa5W0i+L+rlIVVBA6iwWaK3bM=", tracks[1].patches}

func buildMobile(ctx context.Context, work, stageName, dest string) error {
	if err := stage(ctx, work, tracks[0]); err != nil {
		return err
	}
	app := filepath.Join(work, "flclash")
	core := filepath.Join(app, "core")
	proxy := filepath.Join(core, "Clash.Meta")
	if err := stageAt(ctx, core, app, appCore); err != nil {
		return err
	}
	if err := stageAt(ctx, proxy, proxy, appProxy); err != nil {
		return err
	}
	// Go only applies replacements in the main module.
	if err := command(ctx, core, "go", "mod", "edit", "-replace=github.com/metacubex/tailscale=../../metacubex-tailscale", "-replace=github.com/molicherry/Tailnet-Observer=../../../..").Run(); err != nil {
		return err
	}
	if stageName != "" {
		if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
			return errors.New("output location changed")
		}
		return os.Rename(work, dest)
	}
	if err := command(ctx, core, "go", "test", "-mod=readonly", "-count=1", "-race", "-run", "^TestTailscaleInbound_Log", "github.com/metacubex/mihomo/log").Run(); err != nil {
		return fmt.Errorf("FlClash log level during reload: %w", err)
	}
	for _, tags := range []string{"with_gvisor", "with_gvisor,no_tailscale"} {
		env := []string{"CGO_ENABLED=0", "GOOS=android", "GOARCH=arm64"}
		check := command(ctx, core, "go", "list", "-deps", "-mod=readonly", "-tags="+tags, "./mobile")
		check.Env = append(check.Env, env...)
		var deps bytes.Buffer
		check.Stdout = &deps
		if err := check.Run(); err != nil {
			return fmt.Errorf("list FlClash mobile packages: %w", err)
		}
		if err := checkMobileDeps(deps.String(), tags == "with_gvisor"); err != nil {
			return err
		}
		c := command(ctx, core, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-tags="+tags, "./mobile")
		c.Env = append(c.Env, env...)
		if err := c.Run(); err != nil {
			return fmt.Errorf("FlClash Android mobile %s: %w", tags, err)
		}
		fmt.Println("FlClash core/mobile Android arm64 Go build passed", tags)
	}
	if err := verifyProfile(ctx, work, core); err != nil {
		return err
	}
	return verifyBindings(ctx, work, core)
}

// Exercise the pinned core's actual parser and merge functions. The Go
// overlay exists only during this host test, never in the mobile binaries.
func verifyProfile(ctx context.Context, work, core string) error {
	source, err := filepath.Abs("test/phase3b/testdata/profile_test.go")
	if err != nil {
		return err
	}
	dest, err := filepath.Abs(filepath.Join(core, "observer_profile_lab_test.go"))
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return errors.New("unexpected profile test in upstream core")
	}
	overlay, err := filepath.Abs(filepath.Join(work, "profile-overlay.json"))
	if err != nil {
		return err
	}
	data, err := json.Marshal(struct{ Replace map[string]string }{map[string]string{dest: source}})
	if err != nil {
		return err
	}
	if err := os.WriteFile(overlay, data, 0600); err != nil {
		return err
	}
	c := command(ctx, core, "go", "test", "-json", "-count=1", "-mod=readonly", "-trimpath", "-buildvcs=false", "-tags=integration,with_gvisor", "-overlay="+overlay, "-run", "^TestObserverPrivateProfile$", ".")
	c.Env = append(c.Env, "CGO_ENABLED=0")
	var results bytes.Buffer
	c.Stdout = &results
	if err := c.Run(); err != nil {
		return fmt.Errorf("FlClash core profile tests: %w", err)
	}
	if err := checkProfileResults(&results); err != nil {
		return err
	}
	fmt.Printf("FlClash subscription parsing and merging passed all %d host cases\n", len(profileStyles)*len(profileModes))
	return nil
}

var (
	profileStyles = [...]string{"snake", "kebab"}
	profileModes  = [...]string{"enabled", "rotated", "bootstrap", "reference", "disabled", "removed"}
)

func checkProfileResults(r io.Reader) error {
	passed := map[string]bool{}
	decoder := json.NewDecoder(r)
	for {
		var event struct{ Action, Test, Package string }
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return errors.New("invalid profile test output")
		}
		if event.Package != "core" || !strings.HasPrefix(event.Test, "TestObserverPrivateProfile/") {
			continue
		}
		switch event.Action {
		case "pass":
			if passed[event.Test] {
				return errors.New("duplicate profile test result")
			}
			passed[event.Test] = true
		case "fail", "skip":
			return errors.New("profile test failed or skipped")
		}
	}
	for _, style := range profileStyles {
		for _, mode := range profileModes {
			if !passed["TestObserverPrivateProfile/"+style+"/"+mode] {
				return fmt.Errorf("missing passing profile test for %s/%s", style, mode)
			}
		}
	}
	return nil
}

func checkMobileDeps(raw string, enabled bool) error {
	pkgs := map[string]bool{}
	for _, p := range strings.Fields(raw) {
		if p == "tailscale.com/tsnet" || p == "tailscale.com/wgengine/magicsock" {
			return errors.New("unexpected official transport in FlClash")
		}
		pkgs[p] = true
	}
	if !pkgs["core/mobile"] || !pkgs["github.com/metacubex/mihomo/adapter/outbound"] ||
		pkgs["github.com/metacubex/tailscale/tsnet"] != enabled ||
		pkgs["github.com/molicherry/Tailnet-Observer/integrations/embedded"] != enabled {
		return errors.New("unexpected FlClash mobile build dependencies")
	}
	return nil
}
