package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

type member struct {
	name, path string
	data       []byte
	mode       fs.FileMode
}

// Explicit manifest only. Never include the working directory, Go cache,
// service state, local credentials, signing material or workstation paths.
func pack(ctx context.Context, work, src, bin, output string, transfer bool) error {
	var members []member
	var info strings.Builder
	fmt.Fprintf(&info, "Tailnet Observer Full, Linux amd64, development kit\nModified upstream %s\nBase commit %s\n%s\nToolchain %s\n", upstream, revision, moduleSum, toolchain)
	fmt.Fprintf(&info, "Observer release %s\n", buildversion.Current)
	vendor, err := os.ReadFile(filepath.Join(src, "cmd", "tailscaled", "tailscaled.service"))
	if err != nil {
		return err
	}
	fmt.Fprintf(&info, "Original service template SHA-256 %x\n", sha256.Sum256(vendor))
	for _, patch := range patches {
		raw, err := os.ReadFile(pinned.PatchPath(patch))
		if err != nil {
			return err
		}
		fmt.Fprintf(&info, "Patch %x  %s\n", sha256.Sum256(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))), patch)
	}
	for _, name := range []string{"tailscaled", "tailscale", "observer-agent-full", "observer-migrate", "tailnet-observer"} {
		path := filepath.Join(bin, name)
		meta, err := buildinfo.ReadFile(path)
		if err != nil {
			return err
		}
		if name == "tailscaled" {
			if err := pinned.CheckFullTransport(meta); err != nil {
				return err
			}
		}
		if (name == "tailnet-observer" || name == "observer-agent-full") && !pinned.LinuxClientPins(meta) {
			return errors.New("unexpected Linux Full Client dependencies")
		}
		settings := map[string]string{}
		for _, s := range meta.Settings {
			settings[s.Key] = s.Value
		}
		if meta.GoVersion != toolchain || settings["GOOS"] != "linux" || settings["GOARCH"] != "amd64" || settings["CGO_ENABLED"] != "0" ||
			!strings.Contains(settings["-tags"], "ts_omit_logtail") || (name == "tailscaled") != strings.Contains(settings["-tags"], "observer_full") {
			return fmt.Errorf("unexpected build settings for %s", name)
		}
		fmt.Fprintf(&info, "\n%s\n%s\n", name, meta.String())
		members = append(members, member{"bin/" + name, path, nil, 0755})
	}
	members = append(members,
		member{"BUILD.txt", "", []byte(info.String()), 0644},
		member{"licenses/LICENSE", "LICENSE", nil, 0644},
		member{"licenses/NOTICE", "NOTICE", nil, 0644},
		member{"licenses/Go-LICENSE", filepath.Join(runtime.GOROOT(), "LICENSE"), nil, 0644},
		member{"licenses/Tailscale-LICENSE", filepath.Join(src, "LICENSE"), nil, 0644},
		member{"licenses/Tailscale-PATENTS", filepath.Join(src, "PATENTS"), nil, 0644},
		member{"licenses/tailscale.md", filepath.Join(src, "licenses", "tailscale.md"), nil, 0644})
	for _, name := range []string{"README.md", "MIGRATION.md", "systemd/observer-tailscaled.service", "systemd/observer-agent-full.service",
		"systemd/observer-migrate-recover.service", "systemd/observer-migrate-recover.timer",
		".dockerignore", "Dockerfile", "compose.yaml", "preflight.sh", "check-full.sh", "setup.sh", "client.py", "tailnet-observer.desktop"} {
		mode := fs.FileMode(0644)
		if strings.HasSuffix(name, ".sh") {
			mode = 0755
		}
		members = append(members, member{name, filepath.Join("deploy", "full", name), nil, mode})
	}
	names := linuxupdate.Members()
	if len(names) != len(members) {
		return linuxupdate.ErrKit
	}
	for i, member := range members {
		if names[i] != member.name {
			return linuxupdate.ErrKit
		}
	}
	return archive(ctx, filepath.Join(work, "kit.zip"), output, members, transfer)
}

func archive(ctx context.Context, tmp, dest string, members []member, transfer bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(members) == 0 {
		return errors.New("empty kit")
	}
	seen := map[string]bool{"sha256sums": true}
	for _, m := range members {
		key := strings.ToLower(m.name)
		if seen[key] || (m.path == "") == (len(m.data) == 0) || (m.mode != 0644 && m.mode != 0755) {
			return errors.New("invalid kit manifest")
		}
		seen[key] = true
	}
	if st, err := os.Lstat(dest); err == nil && (transfer || !st.Mode().IsRegular()) {
		if transfer {
			return errors.New("transfer destination already exists")
		}
		return errors.New("expected regular output file")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	hash := sha256.New()
	z := zip.NewWriter(io.MultiWriter(f, hash))
	var manifest strings.Builder
	for _, m := range members {
		if err = ctx.Err(); err != nil {
			break
		}
		var digest []byte
		if digest, err = writeMember(z, m); err != nil {
			break
		}
		fmt.Fprintf(&manifest, "%x  %s\n", digest, m.name)
	}
	if err == nil {
		_, err = writeMember(z, member{"SHA256SUMS", "", []byte(manifest.String()), 0644})
	}
	if err = errors.Join(err, z.Close(), f.Close(), ctx.Err()); err != nil {
		return err
	}
	if transfer {
		return publishTransfer(ctx, tmp, dest, hash.Sum(nil))
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	fmt.Printf("SHA256 %x  %s\n", hash.Sum(nil), dest)
	return nil
}

func writeMember(z *zip.Writer, m member) (digest []byte, err error) {
	if m.name == "." || !fs.ValidPath(m.name) || strings.ContainsAny(m.name, "\\:\r\n") {
		return nil, errors.New("invalid archive name")
	}
	var input io.Reader = bytes.NewReader(m.data)
	if m.path != "" {
		st, statErr := os.Lstat(m.path)
		if statErr != nil {
			return nil, statErr
		}
		if !st.Mode().IsRegular() || st.Size() == 0 {
			return nil, fmt.Errorf("invalid package member %s", m.name)
		}
		f, openErr := os.Open(m.path)
		if openErr != nil {
			return nil, openErr
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		opened, statErr := f.Stat()
		if statErr != nil || !os.SameFile(st, opened) {
			return nil, errors.New("package member changed")
		}
		input = f
	}
	h := &zip.FileHeader{Name: m.name, Method: zip.Deflate, Modified: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)}
	h.SetMode(m.mode)
	w, err := z.CreateHeader(h)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, hash), input); err != nil {
		return nil, err
	}
	return hash.Sum(nil), nil
}
