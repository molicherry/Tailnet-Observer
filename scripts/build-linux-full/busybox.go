package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/busyboxfull"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

// No conversion of the native amd64 installer, update inventory or Docker
// login entry point. Only the actual core, CLI and Full writer are shared.
func stageBusyBox(ctx context.Context, work, src, bin, output string) error {
	if err := buildPrograms(ctx, src, bin, "arm64", busyBoxKit); err != nil {
		return err
	}
	var info strings.Builder
	fmt.Fprintf(&info, "Tailnet Observer Full, Linux arm64 BusyBox, offline preparation only\nObserver release %s\nModified upstream %s\nBase commit %s\n%s\nToolchain %s\n", buildversion.Current, upstream, revision, moduleSum, toolchain)
	for _, patch := range patches {
		data, err := os.ReadFile(pinned.PatchPath(patch))
		if err != nil {
			return err
		}
		fmt.Fprintf(&info, "Patch %x  %s\n", sha256.Sum256(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))), patch)
	}
	paths := map[string]string{
		"README.md":        filepath.Join("deploy", "full", "busybox", "README.md"),
		"licenses/LICENSE": "LICENSE", "licenses/NOTICE": "NOTICE",
		"licenses/Go-LICENSE":        filepath.Join(runtime.GOROOT(), "LICENSE"),
		"licenses/Tailscale-LICENSE": filepath.Join(src, "LICENSE"),
		"licenses/Tailscale-PATENTS": filepath.Join(src, "PATENTS"),
		"licenses/tailscale.md":      filepath.Join(src, "licenses", "tailscale.md"),
	}
	var files []member
	for _, name := range busyboxfull.Files() {
		m := member{name: name, mode: 0644}
		switch {
		case strings.HasPrefix(name, "bin/"):
			exe := strings.TrimPrefix(name, "bin/")
			m.path, m.mode = filepath.Join(bin, exe), 0755
			if err := checkLinuxProgram(m.path, exe, "arm64", busyBoxKit); err != nil {
				return fmt.Errorf("arm64 BusyBox %s: %w", exe, err)
			}
			meta, err := buildinfo.ReadFile(m.path)
			if err != nil {
				return err
			}
			fmt.Fprintf(&info, "\n%s\n%s\n", exe, meta.String())
		case name == "BUILD.txt":
			m.data = []byte(info.String())
		default:
			m.path = paths[name]
		}
		files = append(files, m)
	}
	dir := filepath.Join(work, "busybox")
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err := archive(ctx, filepath.Join(work, "kit.zip"), filepath.Join(dir, busyboxfull.Archive), files, false); err != nil {
		return err
	}
	if _, err := transferTarget(filepath.Dir(output), filepath.Base(output)); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(dir, output); err != nil {
		return err
	}
	fmt.Println("ARM64 BusyBox offline kit:", filepath.Join(output, busyboxfull.Archive))
	return nil
}
