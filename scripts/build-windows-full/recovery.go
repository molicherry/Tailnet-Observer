package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

func buildRecovery(ctx context.Context, root, key string, env []string) error {
	dir := filepath.Join(root, "Recovery")
	if err := os.Mkdir(dir, 0755); err != nil {
		return err
	}
	recovery := component{"observer-migrate.exe", ".", "./cmd/observer-migrate", "ts_omit_logtail,observer_migration", "github.com/molicherry/Tailnet-Observer/cmd/observer-migrate"}
	exe := filepath.Join(dir, recovery.file)
	ld := linkerFlags(recovery)
	status := "No trust anchor. Live migration disabled."
	if key != "" {
		ld += " -X main.trialPublicKey=" + key
		status = "Requires independent release verification and explicit local approval."
		// A recovery executable may only refresh to its own independently
		// signed Full. Non-preserving and standalone lab builds get no pin.
		dir := filepath.Join(root, "Full")
		record, err := os.ReadFile(filepath.Join(dir, "BUILD.txt"))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if release.CurrentWindowsBuild(record, release.WindowsPreserve) && bytes.Contains(record, []byte("  wireguard-go/0001-passive-receive.patch\n")) {
			manifest, err := os.ReadFile(filepath.Join(dir, release.Manifest))
			if err != nil {
				return err
			}
			ld += fmt.Sprintf(" -X main.qualityManifest=%x", sha256.Sum256(manifest))
		}
	}
	if err := pinned.Run(ctx, ".", env, nil, os.Stdout, "go", "build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-tags="+recovery.tags, "-ldflags="+ld, "-o", exe, recovery.pkg); err != nil {
		return err
	}
	if err := checkImage(exe, "amd64", recovery); err != nil {
		return err
	}
	info, err := buildinfo.ReadFile(exe)
	if err != nil {
		return err
	}
	meta := fmt.Sprintf("Tailnet Observer Windows Recovery %s\nPrivate development build. Unsigned. %s\nWindows migration journal versions 1,2.\n%s\n%s\n%s\n%s\n%s\n", release.WindowsRecovery, status, release.WindowsWizard, release.WindowsOriginalRecord(), release.WindowsRevisionRecord, release.WindowsPreparedRecord, info)
	if err := os.WriteFile(filepath.Join(dir, "BUILD.txt"), []byte(meta), 0644); err != nil {
		return err
	}
	for dest, mod := range map[string]string{"Go-LICENSE.txt": "", "WinIO-LICENSE.txt": "github.com/tailscale/go-winio", "Sys-LICENSE.txt": "golang.org/x/sys"} {
		source := runtime.GOROOT()
		if mod != "" {
			var b bytes.Buffer
			if err := pinned.Run(ctx, ".", nil, nil, &b, "go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", mod); err != nil {
				return err
			}
			source = strings.TrimSpace(b.String())
		}
		if !filepath.IsAbs(source) {
			return errors.New("missing license source")
		}
		raw, err := os.ReadFile(filepath.Join(source, "LICENSE"))
		if err != nil || len(raw) == 0 {
			return errors.New("missing recovery notice")
		}
		if err := os.WriteFile(filepath.Join(dir, dest), raw, 0644); err != nil {
			return err
		}
	}
	return release.Prepare(ctx, dir, release.Target{Version: release.WindowsRecovery, Arch: "amd64"})
}
