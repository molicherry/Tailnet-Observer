//go:build linux && amd64 && integration && migrationlab

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	up "github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
)

func makeUpdateKit(t *testing.T, version string) (string, string) {
	t.Helper()
	dir := labDir(t)
	for _, d := range []string{"bin", "systemd", "licenses"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0755); err != nil {
			t.Fatal(err)
		}
	}
	var manifest bytes.Buffer
	for _, name := range up.Members() {
		data := []byte("synthetic " + name)
		if name == "BUILD.txt" {
			rev, tag := ingest.FullRevision, ""
			if version == up.Current {
				rev, tag = ingest.LinuxFullRevision, "Observer release "+buildversion.Current+"\n"
			}
			data = fmt.Appendf(nil, "Tailnet Observer Full, Linux amd64, development kit\nModified upstream tailscale.com@v%s\nBase commit %s\n%s", version, rev, tag)
		}
		if err := writeExclusive(filepath.Join(dir, name), kitMode(name), data); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&manifest, "%s  %s\n", up.SHA(data), name)
	}
	if err := writeExclusive(filepath.Join(dir, up.Manifest), 0644, manifest.Bytes()); err != nil {
		t.Fatal(err)
	}
	return dir, up.SHA(manifest.Bytes())
}

func TestLinuxUpdatePrivateInventory(t *testing.T) {
	before, sum := makeUpdateKit(t, up.Legacy)
	dir, next := makeUpdateKit(t, up.Current)
	a := up.Approval{FromCore: up.Legacy, ToCore: up.Current, From: sum, To: next, Version: buildversion.Current, Format: up.Format, Sequence: 1, Issued: 1, Expires: 3600}
	b, err := inventory(t.Context(), before, sum, up.Legacy, false)
	c, e := inventory(t.Context(), dir, next, up.Current, false)
	if e != nil || err != nil || a.Matches(b, c) != nil || stagedRelease(dir) != nil || stagedRelease(before) == nil {
		t.Fatal("kit inventory", err, e)
	}
	if _, e = inventory(t.Context(), dir, next, up.Legacy, false); e == nil {
		t.Fatal("wrong revision accepted")
	}
	extra := filepath.Join(dir, "bin", "unknown")
	if err := writeExclusive(extra, 0600, []byte("other")); err != nil {
		t.Fatal(err)
	}
	if _, e = inventory(t.Context(), dir, next, up.Current, true); e == nil {
		t.Fatal("unknown input")
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir+"/"+updateTool, 0644); err != nil {
		t.Fatal(err)
	}
	if _, e = inventory(t.Context(), dir, next, up.Current, false); e == nil {
		t.Fatal("nonexecuting operator")
	}
}

func TestLinuxUpdateSeparateOperatorAndAtomicExchange(t *testing.T) {
	original, _ := makeUpdateKit(t, up.Legacy)
	candidate, _ := makeUpdateKit(t, up.Current)
	base := labDir(t)
	dest := filepath.Join(base, "operator")
	if err := cloneFile(t.Context(), candidate+"/"+updateTool, dest, 0700); err != nil {
		t.Fatal(err)
	}
	if cloneFile(t.Context(), candidate+"/"+updateTool, dest, 0700) == nil {
		t.Fatal("replaced existing operator")
	}
	if a, e := os.Stat(dest); e != nil || a.Mode().Perm() != 0700 {
		t.Fatal("operator mode")
	}
	if e := os.Link(dest, base+"/alias"); e != nil {
		t.Fatal(e)
	}
	if _, e := fileHash(t.Context(), dest, true); e == nil {
		t.Fatal("hardlinked operator")
	}
	if e := os.Symlink(original+"/"+updateTool, base+"/linked"); e != nil {
		t.Fatal(e)
	}
	if cloneFile(t.Context(), base+"/linked", base+"/copy", 0700) == nil {
		t.Fatal("symlink source accepted")
	}
	stop, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(cloneFile(stop, original+"/"+updateTool, base+"/cancelled", 0700), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
	for _, want := range []string{up.Current, up.Legacy} {
		if err := exchangeKitDirs(original, candidate); err != nil {
			t.Fatal(err)
		}
		info, e := os.ReadFile(original + "/BUILD.txt")
		if e != nil || !strings.Contains(string(info), "@v"+want+"\n") {
			t.Fatal("exchange")
		}
	}
}
