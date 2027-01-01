package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/busyboxfull"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

const monitorArchive = "observer-full-linux-arm64-busybox-monitor.zip"

func validMonitorBuild(dir, base, sum string, race bool) bool {
	if base == "" && sum == "" {
		return true
	}
	b, err := hex.DecodeString(sum)
	return dir != "" && !race && base != "" && len(b) == sha256.Size && err == nil && sum == strings.ToLower(sum)
}

// Read the exact installed release, including both nested manifests.
// Never execute its binaries or extract archive-controlled paths.
func monitorBase(ctx context.Context, work, path, expected string) (kit, op string, err error) {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 128<<20 {
		return "", "", busyboxfull.ErrInvalid
	}
	raw, e := os.ReadFile(path)
	if e != nil || int64(len(raw)) != st.Size() || fmt.Sprintf("%x", sha256.Sum256(raw)) != expected {
		return "", "", busyboxfull.ErrInvalid
	}
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	names := []string{busyboxfull.Archive, "observer-migrate", "BUSYBOX.md", "SHA256SUMS"}
	if e != nil || len(z.File) != len(names) {
		return "", "", busyboxfull.ErrInvalid
	}
	var lines strings.Builder
	for i, name := range names {
		v := z.File[i]
		if v.Name != name || !v.Mode().IsRegular() || v.UncompressedSize64 == 0 || v.UncompressedSize64 > 128<<20 ||
			(v.Mode().Perm()&0111 != 0) != (name == "observer-migrate") {
			return "", "", busyboxfull.ErrInvalid
		}
		data, e := fs.ReadFile(z, name)
		if e != nil || ctx.Err() != nil {
			return "", "", busyboxfull.ErrInvalid
		}
		if name == "SHA256SUMS" {
			if !bytes.Equal(data, []byte(lines.String())) {
				return "", "", busyboxfull.ErrInvalid
			}
			break
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(data))
		fmt.Fprintf(&lines, "%s  %s\n", digest, name)
		switch name {
		case busyboxfull.Archive:
			inner := filepath.Join(work, "installed.zip")
			if e = os.WriteFile(inner, data, 0600); e != nil {
				return "", "", e
			}
			kit, e = busyBoxPin(ctx, inner)
			if e != nil {
				return "", "", e
			}
		case "observer-migrate":
			prior := filepath.Join(work, "previous")
			if e = os.WriteFile(prior, data, 0600); e != nil {
				return "", "", e
			}
			if e = checkLinuxProgram(prior, name, "arm64", busyBoxKit); e != nil {
				return "", "", e
			}
			op = digest
		}
	}
	return kit, op, nil
}

func buildMonitorUpdate(parent context.Context, name, base, expected string) (err error) {
	if runtime.Version() != toolchain || !validMonitorBuild(name, base, expected, false) || base == "" {
		return busyboxfull.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	out, err := transferTarget("build", name)
	if err != nil {
		return err
	}
	st, e := os.Lstat("build")
	if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return busyboxfull.ErrInvalid
	}
	work, err := os.MkdirTemp("build", "monitor-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(work)) }()
	kit, old, err := monitorBase(ctx, work, base, expected)
	if err != nil {
		return err
	}
	mod, err := pinned.LinuxAgentModule(work)
	if err != nil {
		return err
	}
	env := []string{"GOOS=linux", "GOARCH=arm64", "GOARM64=v8.0", "CGO_ENABLED=0"}
	writer, err := filepath.Abs(filepath.Join(work, "observer-agent-full"))
	if err != nil {
		return err
	}
	if err = pinned.Run(ctx, integration, env, nil, os.Stdout, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-tags=ts_omit_logtail", "-ldflags=-s -w", "-modfile="+mod, "-o", writer, "."); err != nil {
		return err
	}
	if err = checkLinuxProgram(writer, "observer-agent-full", "arm64", busyBoxKit); err != nil {
		return err
	}
	raw, err := os.ReadFile(writer)
	if err != nil {
		return err
	}
	flags := fmt.Sprintf("-ldflags=-s -w -X main.busyBoxManifest=%s -X main.busyBoxPrevious=%s -X main.busyBoxWriterPin=%x", kit, old, sha256.Sum256(raw))
	op := filepath.Join(work, "observer-migrate")
	if err = pinned.Run(ctx, ".", env, nil, os.Stdout, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-tags=ts_omit_logtail", flags, "-o", op, "./cmd/observer-migrate"); err != nil {
		return err
	}
	if err = checkLinuxProgram(op, "observer-migrate", "arm64", busyBoxKit); err != nil {
		return err
	}
	dir := filepath.Join(work, "kit")
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	files := []member{
		{name: "observer-migrate", path: op, mode: 0755},
		{name: "observer-agent-full", path: writer, mode: 0755},
		{name: "BUSYBOX.md", path: filepath.Join("deploy", "full", "busybox", "BUSYBOX.md"), mode: 0644},
	}
	if err = archive(ctx, filepath.Join(work, "runtime.zip"), filepath.Join(dir, monitorArchive), files, false); err != nil {
		return err
	}
	if _, err = transferTarget("build", name); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(dir, out)
}
