//go:build integration && busybox_kit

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
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/busyboxfull"
	"github.com/molicherry/Tailnet-Observer/scripts/internal/pinned"
)

var busyBoxSet = flag.String("busybox-dir", "", "read a freshly built ARM64 BusyBox package under build")

// Read the final ZIP as an operator would. Never extract or execute its payload.
func TestBuiltBusyBoxKit(t *testing.T) {
	root := filepath.Join("..", "..")
	if !transferName.MatchString(*busyBoxSet) || !filepath.IsLocal(*busyBoxSet) {
		t.Fatal("specify a build subdirectory with -args -busybox-dir NAME")
	}
	dir := filepath.Join(root, "build", *busyBoxSet)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("expected a real package directory")
	}
	file := filepath.Join(dir, busyboxfull.Archive)
	t.Run("managed", func(t *testing.T) { verifyManagedBusyBox(t, dir, file) })
	info, err = os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 256<<20 {
		t.Fatal("missing or invalid BusyBox ZIP")
	}
	z, err := zip.OpenReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := z.Close(); err != nil {
			t.Error(err)
		}
	}()
	names := append(busyboxfull.Files(), busyboxfull.Manifest)
	if len(z.File) != len(names) {
		t.Fatal("unexpected package inventory")
	}
	for i, f := range z.File {
		mode := fs.FileMode(0644)
		if strings.HasPrefix(names[i], "bin/") {
			mode = 0755
		}
		if f.Name != names[i] || f.Method != zip.Deflate || f.Mode() != mode || f.UncompressedSize64 == 0 || f.UncompressedSize64 > 128<<20 {
			t.Fatalf("invalid entry %d", i)
		}
	}
	if err := busyboxfull.Verify(t.Context(), &z.Reader, func(_ string, _ fs.FileInfo) bool { return true }); err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := fs.ReadFile(&z.Reader, name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	local := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for name, path := range map[string]string{"licenses/LICENSE": "LICENSE", "licenses/NOTICE": "NOTICE", "README.md": "deploy/full/busybox/README.md"} {
		if !bytes.Equal(read(name), local(path)) {
			t.Errorf("stale package file %s", name)
		}
	}
	notices := read("licenses/tailscale.md")
	if !bytes.Contains(notices, []byte("Modified "+pinned.TransportModule)) || !bytes.HasSuffix(notices, local("upstream/licenses/WireGuard-LICENSE")) {
		t.Fatal("missing modified transport notice")
	}
	meta := string(read("BUILD.txt"))
	for _, token := range []string{"Observer release " + buildversion.Current + "\n", "Modified upstream " + upstream + "\n", "Base commit " + revision + "\n", moduleSum, toolchain} {
		if !strings.Contains(meta, token) {
			t.Fatalf("missing provenance %q", token)
		}
	}
	if strings.Contains(meta, ":\\") || strings.Contains(meta, "/home/") || strings.Contains(meta, "/Users/") {
		t.Error("local build path in metadata")
	}
	for _, name := range patches {
		digest := sha256.Sum256(bytes.ReplaceAll(local(pinned.PatchPath(name)), []byte("\r\n"), []byte("\n")))
		if !strings.Contains(meta, fmt.Sprintf("Patch %x  %s\n", digest, name)) {
			t.Errorf("patch mismatch for %s", name)
		}
	}
	for _, name := range []string{"tailscaled", "tailscale", "observer-agent-full", "tailnet-observer"} {
		t.Run(name, func(t *testing.T) {
			r := bytes.NewReader(read("bin/" + name))
			obj, err := elf.NewFile(r)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkDockerELF(obj, "arm64"); err != nil {
				t.Fatal(err)
			}
			if err := obj.Close(); err != nil {
				t.Fatal(err)
			}
			b, err := buildinfo.Read(r)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkLinuxBuild(b, name, "arm64", busyBoxKit); err != nil {
				t.Fatal(err)
			}
			if name == "tailscaled" {
				if err := pinned.CheckFullTransport(b); err != nil {
					t.Fatal(err)
				}
			}
			if name == "observer-agent-full" && !pinned.LinuxClientPins(b) {
				t.Fatal("wrong client dependencies")
			}
			if !strings.Contains(meta, "\n"+name+"\n"+b.String()+"\n") {
				t.Fatal("metadata does not describe payload")
			}
		})
	}
}

func verifyManagedBusyBox(t *testing.T, dir, base string) {
	t.Helper()
	pin, err := busyBoxPin(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	outer := filepath.Join(dir, busyBoxManaged)
	st, err := os.Lstat(outer)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 256<<20 {
		t.Fatal("invalid outer archive")
	}
	z, err := zip.OpenReader(outer)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := z.Close(); err != nil {
			t.Error(err)
		}
	}()
	names := []string{busyboxfull.Archive, "observer-migrate", "BUSYBOX.md", busyboxfull.Manifest}
	if len(z.File) != len(names) {
		t.Fatal("unexpected outer archive inventory")
	}
	var manifest strings.Builder
	for i, name := range names {
		item := z.File[i]
		want := fs.FileMode(0644)
		if i == 1 {
			want = 0755
		}
		if item.Name != name || item.Mode() != want || item.Method != zip.Deflate || item.UncompressedSize64 == 0 || item.UncompressedSize64 > 128<<20 {
			t.Fatalf("unexpected managed entry %d", i)
		}
		r, e := item.Open()
		if e != nil {
			t.Fatal(e)
		}
		data, e := io.ReadAll(io.LimitReader(r, 128<<20+1))
		if closeErr := r.Close(); e != nil || closeErr != nil || uint64(len(data)) != item.UncompressedSize64 {
			t.Fatal("invalid managed entry")
		}
		if name != busyboxfull.Manifest {
			fmt.Fprintf(&manifest, "%x  %s\n", sha256.Sum256(data), name)
		}
		switch name {
		case busyboxfull.Archive:
			original, e := os.ReadFile(base)
			if e != nil || !bytes.Equal(data, original) {
				t.Fatal("offline archive changed inside managed package")
			}
		case "observer-migrate":
			reader := bytes.NewReader(data)
			obj, e := elf.NewFile(reader)
			if e != nil {
				t.Fatal(e)
			}
			if e = checkDockerELF(obj, "arm64"); e != nil {
				t.Fatal(e)
			}
			if e = obj.Close(); e != nil {
				t.Fatal(e)
			}
			info, e := buildinfo.Read(reader)
			if e != nil {
				t.Fatal(e)
			}
			if e = checkLinuxBuild(info, name, "arm64", busyBoxKit); e != nil {
				t.Fatal(e)
			}
			if !bytes.Contains(data, []byte(pin)) || bytes.Contains(data, []byte("OBSERVER_SYNTHETIC_ROOT")) {
				t.Fatal("missing offline manifest pin or included test operator")
			}
		case "BUSYBOX.md":
			doc, e := os.ReadFile(filepath.Join("..", "..", "deploy", "full", "busybox", "BUSYBOX.md"))
			if e != nil || !bytes.Equal(data, doc) {
				t.Fatal("stale administration instructions")
			}
		case busyboxfull.Manifest:
			if string(data) != manifest.String() {
				t.Fatal("outer manifest mismatch")
			}
		}
	}
}
