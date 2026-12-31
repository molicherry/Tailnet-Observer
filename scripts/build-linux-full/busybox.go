package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io/fs"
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
	if err := stageBusyBoxRuntime(ctx, work, dir); err != nil {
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
	fmt.Println("ARM64 BusyBox managed kit:", filepath.Join(output, busyBoxManaged))
	return nil
}

const busyBoxManaged = "observer-full-linux-arm64-busybox-managed.zip"

// Keep the offline kit byte-for-byte usable. The outer archive also binds
// the independently runnable operator to that specific inner manifest.
func busyBoxPin(ctx context.Context, archivePath string) (pin string, err error) {
	z, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, z.Close()) }()
	names := append(busyboxfull.Files(), busyboxfull.Manifest)
	if len(z.File) != len(names) {
		return "", busyboxfull.ErrInvalid
	}
	for i, name := range names {
		if z.File[i].Name != name || !z.File[i].Mode().IsRegular() {
			return "", busyboxfull.ErrInvalid
		}
	}
	if err = busyboxfull.Verify(ctx, z, func(name string, st fs.FileInfo) bool {
		return st.IsDir() || (st.Mode().Perm()&0111 != 0) == strings.HasPrefix(name, "bin/")
	}); err != nil {
		return "", err
	}
	data, err := fs.ReadFile(z, busyboxfull.Manifest)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func stageBusyBoxRuntime(ctx context.Context, work, dir string) error {
	base := filepath.Join(dir, busyboxfull.Archive)
	pin, err := busyBoxPin(ctx, base)
	if err != nil {
		return err
	}
	operator := filepath.Join(work, "observer-migrate-arm64")
	env := []string{"GOOS=linux", "GOARCH=arm64", "GOARM64=v8.0", "CGO_ENABLED=0"}
	if err = pinned.Run(ctx, ".", env, nil, os.Stdout, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-tags=ts_omit_logtail", "-ldflags=-s -w -X main.busyBoxManifest="+pin, "-o", operator, "./cmd/observer-migrate"); err != nil {
		return err
	}
	if err = checkLinuxProgram(operator, "observer-migrate", "arm64", busyBoxKit); err != nil {
		return err
	}
	files := []member{
		{name: busyboxfull.Archive, path: base, mode: 0644},
		{name: "observer-migrate", path: operator, mode: 0755},
		{name: "BUSYBOX.md", path: filepath.Join("deploy", "full", "busybox", "BUSYBOX.md"), mode: 0644},
	}
	return archive(ctx, filepath.Join(work, "busybox-runtime.zip"), filepath.Join(dir, busyBoxManaged), files, false)
}
