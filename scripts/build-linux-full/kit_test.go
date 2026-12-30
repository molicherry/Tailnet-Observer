//go:build integration

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

var transferSet = flag.String("full-transfer-dir", "", "check a named transfer set under build instead of the default kit")

func TestBuiltFullKit(t *testing.T) {
	root := filepath.Join("..", "..")
	dir := filepath.Join(root, "build")
	if name := *transferSet; name != "" {
		if !transferName.MatchString(name) || !filepath.IsLocal(name) {
			t.Fatal("invalid transfer set name")
		}
		dir = filepath.Join(dir, name)
		checkTransferSet(t, dir)
	}
	z, err := zip.OpenReader(filepath.Join(dir, kitName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := z.Close(); err != nil {
			t.Error(err)
		}
	}()
	expected := map[string]fs.FileMode{
		"bin/tailscaled": 0755, "bin/tailscale": 0755, "bin/observer-agent-full": 0755,
		"bin/observer-migrate": 0755, "MIGRATION.md": 0644,
		"bin/tailnet-observer": 0755, "client.py": 0644, "tailnet-observer.desktop": 0644,
		"BUILD.txt": 0644, "SHA256SUMS": 0644, "licenses/Go-LICENSE": 0644, "licenses/Tailscale-LICENSE": 0644,
		"licenses/LICENSE": 0644, "licenses/NOTICE": 0644,
		"licenses/Tailscale-PATENTS": 0644, "licenses/tailscale.md": 0644,
		"README.md": 0644, "preflight.sh": 0755, "check-full.sh": 0755, "setup.sh": 0755,
		"systemd/observer-tailscaled.service": 0644, "systemd/observer-agent-full.service": 0644,
		"systemd/observer-migrate-recover.service": 0644, "systemd/observer-migrate-recover.timer": 0644,
		"Dockerfile": 0644, "compose.yaml": 0644, ".dockerignore": 0644,
	}
	var checks strings.Builder
	var manifest string
	var kitFiles, preparedFiles []string
	for _, f := range z.File {
		mode, ok := expected[f.Name]
		if !ok || f.Mode() != mode || f.UncompressedSize64 == 0 || f.UncompressedSize64 > 128<<20 {
			t.Fatalf("unexpected entry or mode %q", f.Name)
		}
		delete(expected, f.Name)
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(io.LimitReader(r, int64(f.UncompressedSize64)+1))
		if e := r.Close(); err != nil || e != nil || uint64(len(data)) != f.UncompressedSize64 {
			t.Fatalf("read %s: %v, %v", f.Name, err, e)
		}
		if f.Name == "SHA256SUMS" {
			if _, err := linuxupdate.Digests(data); err != nil {
				t.Fatal("kit cannot be verified by the Linux update operator", err)
			}
			manifest = string(data)
			continue
		}
		kitFiles = append(kitFiles, f.Name)
		fmt.Fprintf(&checks, "%x  %s\n", sha256.Sum256(data), f.Name)
		switch {
		case strings.HasPrefix(f.Name, "bin/"):
			checkBinary(t, f.Name, data)
		case f.Name == "licenses/tailscale.md":
			notice, err := os.ReadFile(filepath.Join(root, "upstream", "licenses", "WireGuard-LICENSE"))
			if err != nil || len(notice) == 0 || !bytes.Contains(data, []byte("Modified "+pinned.TransportModule)) || !bytes.HasSuffix(data, notice) {
				t.Fatal("missing transport notice")
			}
		case f.Name == "licenses/LICENSE" || f.Name == "licenses/NOTICE":
			original, err := os.ReadFile(filepath.Join(root, filepath.Base(f.Name)))
			if err != nil || !bytes.Equal(original, data) {
				t.Fatalf("%s differs from repository copy: %v", f.Name, err)
			}
		case f.Name == "BUILD.txt":
			info := string(data)
			if len(data) > 128<<10 || !strings.HasPrefix(info, "Tailnet Observer Full, Linux amd64, development kit\nModified upstream tailscale.com@v"+linuxupdate.Current+"\nBase commit "+pinned.LinuxRevision+"\n") ||
				strings.Count(info, "\nObserver release ") != 1 || !strings.Contains(info, "\nObserver release "+buildversion.Current+"\n") {
				t.Fatal("unrecognized build identity")
			}
			for _, part := range []string{revision, moduleSum, upstream, toolchain,
				"Original service template SHA-256 b975caad21103ab3086998b56e0003181e7473819921226bb22d243a4df7e7f6"} {
				if !strings.Contains(info, part) {
					t.Errorf("missing provenance: %q", part)
				}
			}
			for _, name := range patches {
				raw, err := os.ReadFile(filepath.Join(root, pinned.PatchPath(name)))
				if err != nil {
					t.Fatal(err)
				}
				line := fmt.Sprintf("Patch %x  %s\n", sha256.Sum256(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))), name)
				if !strings.Contains(info, line) {
					t.Errorf("missing patch fingerprint for %s", name)
				}
			}
			if strings.Contains(info, ":\\") || strings.Contains(info, "/home/") || strings.Contains(info, "/Users/") {
				t.Fatal("local build path in provenance")
			}
		case !strings.HasPrefix(f.Name, "licenses/"):
			raw, err := os.ReadFile(filepath.Join(root, "deploy", "full", filepath.FromSlash(f.Name)))
			if err != nil || !bytes.Equal(data, raw) || bytes.Contains(data, []byte{'\r'}) {
				t.Fatalf("%s has changed or contains CR", f.Name)
			}
			if f.Name == "setup.sh" {
				// The installer copies a fixed list, never the contents of a
				// download directory or arbitrary names from SHA256SUMS.
				_, body, ok := strings.Cut(string(data), "\nfiles='")
				list, _, end := strings.Cut(body, "'\n")
				if !ok || !end {
					t.Fatal("missing fixed install inventory")
				}
				preparedFiles = strings.Fields(list)
			}
			if f.Name == "compose.yaml" {
				for _, bad := range []string{"ports:", "privileged:", "network_mode: host", "docker.sock"} {
					if bytes.Contains(raw, []byte(bad)) {
						t.Fatalf("unexpected Compose setting: %s", bad)
					}
				}
				for _, required := range []string{"network_mode: service:core", "user: \"10001:10001\"", "local-api:/run/tailscale:ro", "cap_drop: [ALL]", "profiles: [monitor]"} {
					if !bytes.Contains(raw, []byte(required)) {
						t.Fatalf("missing Compose setting: %s", required)
					}
				}
			}
		}
	}
	if len(expected) > 0 || manifest != checks.String() {
		t.Fatalf("missing members or mismatched checksums: %v", expected)
	}
	if !slices.Equal(preparedFiles, kitFiles) {
		t.Fatal("systemd preparation and archive inventories differ")
	}
}

// Compare every volume to the corresponding range of the exact canonical ZIP
// undergoing the ELF, provenance and member checks above.
func checkTransferSet(t *testing.T, dir string) {
	t.Helper()
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		t.Fatal("expected a regular transfer directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range entries {
		if !file.Type().IsRegular() {
			t.Fatal("only regular transfer files are allowed")
		}
	}
	f, err := os.Open(filepath.Join(dir, kitName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	st, err = f.Stat()
	if err != nil || st.Size() <= 0 || st.Size() > 999*volumeBytes {
		t.Fatal("invalid transfer size")
	}
	parts := int((st.Size() + volumeBytes - 1) / volumeBytes)
	if len(entries) != parts+2 {
		t.Fatal("missing or extra transfer files")
	}
	buf := make([]byte, volumeBytes)
	var sums strings.Builder
	for i := 1; i <= parts; i++ {
		name := fmt.Sprintf("full.zip.%03d", i)
		path := filepath.Join(dir, name)
		size := min(int64(volumeBytes), st.Size()-int64(i-1)*volumeBytes)
		if part, err := os.Lstat(path); err != nil || part.Size() != size {
			t.Fatalf("incorrect length for %s", name)
		}
		if _, err := io.ReadFull(f, buf[:size]); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(raw, buf[:size]) {
			t.Fatalf("incorrect content for %s", name)
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(raw), name)
	}
	path := filepath.Join(dir, "TRANSFER.sha256")
	if sum, err := os.Lstat(path); err != nil || sum.Size() != int64(sums.Len()) {
		t.Fatal("missing or incomplete transfer manifest")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != sums.String() {
		t.Fatal("incorrect transfer manifest")
	}
}

func checkBinary(t *testing.T, name string, data []byte) {
	t.Helper()
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	if f.Class != elf.ELFCLASS64 || f.Machine != elf.EM_X86_64 || f.Type != elf.ET_EXEC || f.Section(".interp") != nil {
		t.Fatalf("%s is not a static Linux amd64 executable", name)
	}
	info, err := buildinfo.Read(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{
		"bin/tailscaled":          "tailscale.com/cmd/tailscaled",
		"bin/tailscale":           "tailscale.com/cmd/tailscale",
		"bin/observer-agent-full": "github.com/molicherry/Tailnet-Observer/integrations/tsnetserver",
		"bin/observer-migrate":    "github.com/molicherry/Tailnet-Observer/cmd/observer-migrate",
		"bin/tailnet-observer":    "github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/cmd/tailnet-observer",
	}
	if info.Path != paths[name] || info.GoVersion != toolchain {
		t.Fatalf("wrong main or toolchain for %s", name)
	}
	if (name == "bin/tailnet-observer" || name == "bin/observer-agent-full") && !pinned.LinuxClientPins(info) {
		t.Fatal("client built with a different upstream version", name)
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	tags := "ts_omit_logtail"
	if name == "bin/tailscaled" {
		tags += ",observer_full"
		if err := pinned.CheckFullTransport(info); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{"GOOS": "linux", "GOARCH": "amd64", "GOAMD64": "v1", "CGO_ENABLED": "0", "-trimpath": "true", "-tags": tags} {
		if settings[k] != v {
			t.Errorf("unexpected %s for %s, got %q", k, name, settings[k])
		}
	}
}
