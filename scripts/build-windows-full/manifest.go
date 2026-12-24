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

const devVersion = release.WindowsDevelopment

// Only artifacts selected in code enter this local development directory.
// Never bundle a profile, host driver, signing identity or installed service.
func recordBuild(ctx context.Context, src, out, arch string, desktop bool, programs []component, migration bool) error {
	var record strings.Builder
	version, detail := devVersion, "No driver, installer or release approval."
	patches := pinned.WindowsPatches(programs[0].tags == release.WindowsPreserveTags)
	if migration {
		switch programs[0].tags {
		case release.WindowsTrialTags:
			version, detail = release.WindowsMigration, "Isolated migration candidate. Verified Wintun 0.14.1. No installer or release approval."
		case release.WindowsPreserveTags:
			version, detail = release.WindowsPreserve, "Same-device migration candidate. Verified Wintun 0.14.1. No installer or release approval."
		default:
			return errors.New("unknown migration core")
		}
	}
	fmt.Fprintf(&record, "Tailnet Observer Windows Full %s %s\nPrivate development build. Unsigned. %s\n", arch, version, detail)
	fmt.Fprintf(&record, "Toolchain %s\nUpstream %s\nRevision %s\nModule %s\n", pinned.OfficialGo, pinned.WindowsModule, pinned.WindowsRevision, pinned.WindowsSum)
	fmt.Fprintf(&record, "Core and CLI %s (%s)\n", release.WindowsCoreLong, release.WindowsCoreShort)
	for _, name := range patches {
		raw, err := os.ReadFile(pinned.PatchPath(name))
		if err != nil {
			return err
		}
		fmt.Fprintf(&record, "Patch %x  %s\n", sha256.Sum256(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))), name)
	}
	for _, c := range programs {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := buildinfo.ReadFile(filepath.Join(out, c.file))
		if err != nil {
			return err
		}
		if c.file == "tailscaled.exe" {
			if err := pinned.CheckFullTransport(b); err != nil {
				return err
			}
		}
		fmt.Fprintf(&record, "\n%s\n%s\n", c.file, b.String())
	}
	if err := os.WriteFile(filepath.Join(out, "BUILD.txt"), []byte(record.String()), 0644); err != nil {
		return err
	}
	notices := map[string]string{
		"Go-LICENSE.txt":        filepath.Join(runtime.GOROOT(), "LICENSE"),
		"Tailscale-LICENSE.txt": filepath.Join(src, "LICENSE"),
		"Tailscale-PATENTS.txt": filepath.Join(src, "PATENTS"),
		"Tailscale-Windows.md":  filepath.Join(src, "licenses", "windows.md"),
		"Tailscale-Notices.md":  filepath.Join(src, "licenses", "tailscale.md"),
	}
	if desktop {
		var dir bytes.Buffer
		if err := pinned.Run(ctx, "desktop", nil, nil, &dir, "go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", "github.com/wailsapp/wails/v2"); err != nil {
			return err
		}
		module := strings.TrimSpace(dir.String())
		if !filepath.IsAbs(module) {
			return errors.New("invalid Wails source")
		}
		notices["Wails-LICENSE.txt"] = filepath.Join(module, "LICENSE")
		notices["Desktop-Notices.txt"] = filepath.Join("desktop", "frontend", "dist", "licenses.txt")
	}
	for dest, path := range notices {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if len(raw) == 0 {
			return errors.New("missing development notices")
		}
		if err := os.WriteFile(filepath.Join(out, dest), raw, 0644); err != nil {
			return err
		}
	}
	return release.Prepare(ctx, out, release.Target{Version: version, Arch: arch})
}
