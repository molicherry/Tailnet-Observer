//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/pe"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

// A complete installer can update the user interface without invalidating
// the migration pair, changing the MSI or replacing a running VPN service.
func embedDesktop(ctx context.Context, work string) error {
	base := filepath.Join(work, "payload")
	out := filepath.Join(base, "Desktop")
	if err := os.Mkdir(out, 0700); err != nil {
		return err
	}
	mod, err := pinned.WindowsAgentModule(work)
	if err != nil {
		return err
	}
	var record strings.Builder
	fmt.Fprintf(&record, "Observer Desktop for Windows Full %s\nToolchain %s\nUpstream %s %s\n", release.WindowsCoreBase, pinned.OfficialGo, pinned.WindowsModule, pinned.WindowsSum)
	// Require a prepared production frontend, not stale assets from a
	// pre-enrollment Desktop build.
	assets, err := filepath.Glob(filepath.Join("desktop", "frontend", "dist", "assets", "index-*.js"))
	if err != nil || len(assets) != 1 {
		return errors.New("build the Windows desktop frontend first")
	}
	js, err := os.ReadFile(assets[0])
	if err != nil || !bytes.Contains(js, []byte("monitor-configure")) || !bytes.Contains(js, []byte("monitor-compare")) ||
		!bytes.Contains(js, []byte("observer:tray")) || !bytes.Contains(js, []byte("monitor-probe")) || !bytes.Contains(js, []byte("monitor-passive")) {
		return errors.New("desktop frontend missing native enrollment, tray or measurement actions")
	}
	fmt.Fprintf(&record, "Desktop UI SHA-256 %x\n", sha256.Sum256(js))
	env := []string{"GOOS=windows", "GOARCH=amd64", "GOAMD64=v1", "CGO_ENABLED=0"}
	for _, p := range []struct {
		dir, name, tags, flags string
		subsystem              uint16
	}{
		{"desktop", "Observer-Desktop.exe", "desktop,production,ts_omit_logtail", "-s -w -H=windowsgui", pe.IMAGE_SUBSYSTEM_WINDOWS_GUI},
		{pinned.Integration, "observer-agent-full.exe", "ts_omit_logtail,observer_windows_full", "-s -w", pe.IMAGE_SUBSYSTEM_WINDOWS_CUI},
	} {
		dest := filepath.Join(out, p.name)
		args := []string{"build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-tags=" + p.tags, "-ldflags=" + p.flags, "-o", dest}
		if p.dir == pinned.Integration {
			args = append(args, "-modfile="+mod)
		}
		if err := pinned.Run(ctx, p.dir, env, nil, os.Stdout, "go", append(args, ".")...); err != nil {
			return err
		}
		image, err := pe.Open(dest)
		if err != nil {
			return err
		}
		h, ok := image.OptionalHeader.(*pe.OptionalHeader64)
		if image.Close() != nil || !ok || image.Machine != pe.IMAGE_FILE_MACHINE_AMD64 ||
			image.Characteristics&pe.IMAGE_FILE_DLL != 0 || h.Subsystem != p.subsystem {
			return release.ErrInvalid
		}
		info, err := buildinfo.ReadFile(dest)
		if err != nil || info.GoVersion != pinned.OfficialGo {
			return release.ErrInvalid
		}
		found := false
		for _, dep := range info.Deps {
			if dep.Path == "tailscale.com" && dep.Replace == nil && dep.Path+"@"+dep.Version == pinned.WindowsModule && dep.Sum == pinned.WindowsSum {
				found = true
			}
		}
		if !found {
			return release.ErrInvalid
		}
		fmt.Fprintf(&record, "\n%s\n%s\n", p.name, info.String())
	}
	for _, name := range windowsfull.DesktopFiles() {
		if strings.HasSuffix(name, ".exe") || name == "BUILD.txt" {
			continue
		}
		src := filepath.Join(base, "Full", name)
		if name == "Desktop-Notices.txt" {
			src = filepath.Join("desktop", "frontend", "dist", "licenses.txt")
		}
		data, err := os.ReadFile(src)
		if err != nil || len(data) == 0 || len(data) > 1<<20 {
			return release.ErrInvalid
		}
		if err := os.WriteFile(filepath.Join(out, name), data, 0600); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(out, "BUILD.txt"), []byte(record.String()), 0600)
}

func desktopRecord(ctx context.Context, work string, notes *strings.Builder) (err error) {
	dir := filepath.Join(work, "payload", "Desktop")
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if err := lock.PinDesktop(ctx, dir, os.DirFS(dir)); err != nil {
		return err
	}
	for _, name := range windowsfull.DesktopFiles() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		fmt.Fprintf(notes, "Desktop/%s SHA-256 %x\n", name, sha256.Sum256(data))
	}
	return ctx.Err()
}
