package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

func buildRecovery(ctx context.Context, root, key string, env []string) error {
	return compileRecovery(ctx, filepath.Join(root, "Recovery"), filepath.Join(root, "Full"), key, env, false)
}

// Produce an additional private recovery release without rebuilding either
// previously accepted VPN core. The two modes never share a service path.
func buildGuard(parent context.Context, name, full, public string, managed bool) error {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" || runtime.Version() != pinned.OfficialGo || public == "" || full == "" {
		return release.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	root, err := target(name, "amd64")
	if err != nil {
		return err
	}
	key, err := pinned.ReadReleasePublicKey(public)
	if err != nil || key == "" {
		return release.ErrInvalid
	}
	pub, err := hex.DecodeString(key)
	if err != nil || release.Verify(ctx, full, release.Target{Version: release.WindowsPreserve, Arch: "amd64"}, pub) != nil {
		return release.ErrInvalid
	}
	manifest, err := os.ReadFile(filepath.Join(full, release.Manifest))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(manifest)) != windowsupdate.Full {
		return release.ErrInvalid
	}
	env := []string{"GOOS=windows", "GOARCH=amd64", "GOAMD64=v1", "GOARM64=v8.0", "CGO_ENABLED=0"}
	if err := compileRecovery(ctx, root, full, key, env, managed); err != nil {
		return err
	}
	after, err := os.ReadFile(filepath.Join(full, release.Manifest))
	if err != nil || !bytes.Equal(manifest, after) || release.Verify(ctx, full, release.Target{Version: release.WindowsPreserve, Arch: "amd64"}, pub) != nil {
		return release.ErrInvalid
	}
	record, err := os.ReadFile(filepath.Join(root, "BUILD.txt"))
	if err != nil || !validGuardRole(record, managed, windowsupdate.Full) {
		return release.ErrInvalid
	}
	return ctx.Err()
}

// ADR-0117 applies only to the original 25d core. A current migration
// guard must not claim it can service a different core's restored journal.
func validGuardRole(record []byte, managed bool, full string) bool {
	if full != windowsupdate.Full || bytes.Count(record, []byte("\n"+release.WindowsWizard+"\n")) != 1 {
		return false
	}
	wantRestored := !managed && full == windowsupdate.RestoredFull
	count := func(label, mark string, want bool) bool {
		n := bytes.Count(record, []byte("\n"+label))
		if !want {
			return n == 0
		}
		return n == 1 && bytes.Contains(record, []byte("\n"+mark+"\n"))
	}
	return count("Restored x64 predecessor:", windowsupdate.RestoredMark, wantRestored) &&
		count("Managed Full update", release.MaintenanceMark, managed) &&
		count("Managed Full inventories:", "Managed Full inventories: "+full+"/"+windowsupdate.Clean, managed)
}

func compileRecovery(ctx context.Context, dir, full, key string, env []string, managed bool) error {
	if err := os.Mkdir(dir, 0755); err != nil {
		return err
	}
	recovery := component{"observer-migrate.exe", ".", "./cmd/observer-migrate", "ts_omit_logtail,observer_migration", "github.com/molicherry/Tailnet-Observer/cmd/observer-migrate"}
	exe := filepath.Join(dir, recovery.file)
	ld := linkerFlags(recovery)
	status := "No trust anchor. Live migration disabled."
	mark := ""
	if key != "" {
		ld += " -X main.trialPublicKey=" + key
		status = "Requires independent release verification and explicit local approval."
		// A recovery executable may only refresh to its own independently
		// signed Full. Non-preserving and standalone lab builds get no pin.
		record, err := os.ReadFile(filepath.Join(full, "BUILD.txt"))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if release.WindowsBuildToolchain(record, release.WindowsPreserve) == release.WindowsGo && bytes.Contains(record, []byte("  wireguard-go/0001-passive-receive.patch\n")) {
			manifest, err := os.ReadFile(filepath.Join(full, release.Manifest))
			if err != nil {
				return err
			}
			id := fmt.Sprintf("%x", sha256.Sum256(manifest))
			ld += " -X main.qualityManifest=" + id
			if id == windowsupdate.Full {
				if managed {
					mark = release.MaintenanceMark + "\nManaged Full inventories: " + windowsupdate.Full + "/" + windowsupdate.Clean + "\n"
					ld += " -X main.recoveryRole=managed-v1"
				} else if id == windowsupdate.RestoredFull {
					mark = windowsupdate.RestoredMark + "\n"
				}
			}
		}
	}
	if managed && mark == "" {
		return release.ErrInvalid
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
	meta := fmt.Sprintf("Tailnet Observer Windows Recovery %s\nPrivate development build. Unsigned. %s\nWindows migration journal versions 1,2.\n%s\n%s\n%s\n%s\n%s%s\n", release.WindowsRecovery, status, release.WindowsWizard, release.WindowsOriginalRecord(), release.WindowsRevisionRecord, release.WindowsPreparedRecord, mark, info)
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
