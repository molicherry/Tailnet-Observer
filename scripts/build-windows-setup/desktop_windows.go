//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/branding"
	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/clientupdate"
	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
	"golang.org/x/sys/windows"
)

// A complete installer can update the user interface without invalidating
// the migration pair, changing the MSI or replacing a running VPN service.
func embedDesktop(ctx context.Context, work string, updates clientupdate.Trust) error {
	base := filepath.Join(work, "payload")
	out := filepath.Join(base, "Desktop")
	if err := os.Mkdir(out, 0700); err != nil {
		return err
	}
	mod, err := pinned.WindowsAgentModule(work)
	if err != nil {
		return err
	}
	desktopDir, err := pinned.DesktopModule(ctx, work)
	if err != nil {
		return err
	}
	var record strings.Builder
	fmt.Fprintf(&record, "Observer Desktop for Windows Full %s\nToolchain %s\nUpstream %s %s\n", release.WindowsCoreBase, pinned.OfficialGo, pinned.WindowsModule, pinned.WindowsSum)
	// Packaging must reject a stale dist from an older desktop, even when
	// that generation already supported enrollment and passive monitoring.
	assets, err := filepath.Glob(filepath.Join(desktopDir, "frontend", "dist", "assets", "index-*.js"))
	if err != nil || len(assets) != 1 {
		return errors.New("build the Windows desktop frontend first")
	}
	js, err := os.ReadFile(assets[0])
	if err != nil || !hasDesktopFeatures(js) {
		return errors.New("rebuild the desktop frontend with receiver discovery, enrollment, tray, connection quality, path history, measurements, file/account actions, background collection and update controls")
	}
	marks, err := filepath.Glob(filepath.Join(filepath.Dir(assets[0]), "observer-*.svg"))
	if err != nil || len(marks) != 1 || !bytes.Contains(js, []byte(filepath.Base(marks[0]))) {
		return errors.New("rebuild desktop with the shared Observer mark")
	}
	logo, err := os.ReadFile(marks[0])
	dashboard, sourceErr := os.ReadFile(filepath.Join("web", "public", "observer.svg"))
	if err != nil || sourceErr != nil || len(logo) == 0 || !bytes.Equal(logo, dashboard) {
		return errors.New("desktop and web artwork differ")
	}
	fmt.Fprintf(&record, "Desktop UI SHA-256 %x\nObserver SVG SHA-256 %x\nObserver ICO SHA-256 %x\n", sha256.Sum256(js), sha256.Sum256(logo), sha256.Sum256(branding.WindowsIcon()))
	env := []string{"GOOS=windows", "GOARCH=amd64", "GOAMD64=v1", "CGO_ENABLED=0"}
	for _, p := range []struct {
		dir, name, tags, flags string
		subsystem              uint16
	}{
		{"desktop", "Observer-Desktop.exe", "desktop,production,ts_omit_logtail", "-s -w -H=windowsgui", pe.IMAGE_SUBSYSTEM_WINDOWS_GUI},
		{pinned.Integration, "observer-agent-full.exe", "ts_omit_logtail,observer_windows_full", "-s -w", pe.IMAGE_SUBSYSTEM_WINDOWS_CUI},
	} {
		dest := filepath.Join(out, p.name)
		if p.dir == "desktop" && updates != (clientupdate.Trust{}) {
			if !updates.Valid(buildversion.Current) {
				return release.ErrInvalid
			}
			p.flags += " -X main.updateRoot=" + updates.Root + " -X main.updateChannel=" + updates.Channel + " -X main.updateFeedKey=" + updates.FeedKey + " -X main.updateSetupKey=" + updates.SetupKey
		}
		args := []string{"build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-tags=" + p.tags, "-ldflags=" + p.flags, "-o", dest}
		dir := p.dir
		if dir == "desktop" {
			dir = desktopDir
		}
		if p.dir == pinned.Integration {
			args = append(args, "-modfile="+mod)
		}
		if err := pinned.Run(ctx, dir, env, nil, os.Stdout, "go", append(args, ".")...); err != nil {
			return err
		}
		if p.dir == "desktop" {
			if err := checkDesktopIcon(dest); err != nil {
				return fmt.Errorf("desktop icon verification: %w", err)
			}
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
		if name == "Wails-LICENSE.txt" {
			// A new desktop may intentionally accompany an older signed core.
			terms, err := pinned.DesktopLicenses(ctx, desktopDir, filepath.Join(out, "Observer-Desktop.exe"), "amd64")
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(out, name), terms, 0600); err != nil {
				return err
			}
			continue
		}
		src := filepath.Join(base, "Full", name)
		if name == "Desktop-Notices.txt" {
			src = filepath.Join(desktopDir, "frontend", "dist", "licenses.txt")
		}
		data, err := os.ReadFile(src)
		if err != nil || len(data) == 0 || len(data) > 1<<20 {
			return release.ErrInvalid
		}
		if err := os.WriteFile(filepath.Join(out, name), data, 0600); err != nil {
			return err
		}
	}
	// Keep the project terms in the signed desktop inventory. The Vite
	// notices must stay byte-identical to the UI for the SBOM check.
	for _, name := range []string{"LICENSE", "NOTICE"} {
		data, err := os.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read project %s: %w", name, err)
		}
		if len(bytes.TrimSpace(data)) == 0 || len(data) > 1<<20 {
			return release.ErrInvalid
		}
		fmt.Fprintf(&record, "\nTailnet Observer %s\n%s\n", name, data)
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

// Read resource data only. The launcher and Wails use group 3. Its image IDs
// are assigned by windres and may differ between the two executables.
func checkDesktopIcon(dest string) (err error) {
	module, err := windows.LoadLibraryEx(dest, 0, windows.LOAD_LIBRARY_AS_DATAFILE_EXCLUSIVE|windows.LOAD_LIBRARY_AS_IMAGE_RESOURCE)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, windows.FreeLibrary(module)) }()
	return checkAppIcon(module)
}

func checkAppIcon(module windows.Handle) error {
	read := func(id, typeID windows.ResourceID) ([]byte, error) {
		ref, err := windows.FindResource(module, id, typeID)
		if err != nil {
			return nil, err
		}
		return windows.LoadResourceData(module, ref)
	}
	group, err := read(3, windows.RT_GROUP_ICON)
	ico := branding.WindowsIcon()
	if err != nil || len(group) < 6 || !bytes.Equal(group[:6], ico[:6]) {
		return errors.New("Observer icon group missing or incomplete")
	}
	n := int(binary.LittleEndian.Uint16(ico[4:6]))
	if len(group) != 6+n*14 {
		return release.ErrInvalid
	}
	for i := 0; i < n; i++ {
		entry := group[6+i*14:]
		width := int(ico[6+i*16])
		if entry[0] != byte(width) || entry[1] != byte(width) {
			return release.ErrInvalid
		}
		if width == 0 {
			width = 256
		}
		img, err := read(windows.ResourceID(binary.LittleEndian.Uint16(entry[12:])), windows.RT_ICON)
		if err != nil || !bytes.Equal(img, branding.PNG(width)) {
			return fmt.Errorf("Observer icon mismatch at %d px", width)
		}
	}
	return nil
}

func hasDesktopFeatures(js []byte) bool {
	for _, name := range []string{
		"monitor-configure", "monitor-compare", "observer:tray", "monitor-probe", "monitor-passive",
		"connections", "handshake", "transfers", "rttMs", "canPassive", "account-switch",
		"file-send", "file-receive", "drive-list", "drive-share", "drive-start", "drive-stop", "drive-unshare",
		"data-page", "help-topics", "device-summary", "traffic-summary", "localName",
		"quality-reading", "quality-line", "quality-detail",
		"switch-count", "minute-info", "path.first", "path.direct",
		"monitor-start", "receiver-check",
		"background-enable", "background-compare", "background-pause", "background-resume", "background-remove",
		"checking-core", "checking-feed", "checking-receiver",
		"update-check", "update-download", "update-open", "update-on", "update-off", "update-cancel",
	} {
		if !bytes.Contains(js, []byte(name)) {
			return false
		}
	}
	return true
}
