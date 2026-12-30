//go:build integration && linuxupgradekit

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	up "github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
)

var (
	candidateKit = flag.String("linux-upgrade-kit", "", "absolute path to the newly built amd64 Linux kit")
	priorKit     = flag.String("linux-upgrade-22a", "", "optional path to the original 22a zip, in addition to its tracked inventory")
)

// Check the archive directly. Nothing in the ZIP is run, extracted by name,
// sent for signing or interpreted as an authorized migration.
func readInventory(t *testing.T, path, core string) ([]byte, []byte) {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil || !filepath.IsAbs(path) || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 256<<20 {
		t.Fatal("expected local Linux archive")
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := z.Close(); err != nil {
			t.Error(err)
		}
	}()
	items := map[string]*zip.File{}
	for _, f := range z.File {
		if items[f.Name] != nil || !f.Mode().IsRegular() || f.UncompressedSize64 == 0 || f.UncompressedSize64 > 128<<20 {
			t.Fatal("unexpected archive entry")
		}
		items[f.Name] = f
	}
	small := func(name string, limit int64) []byte {
		t.Helper()
		f := items[name]
		if f == nil || f.Mode().Perm() != 0644 || f.UncompressedSize64 > uint64(limit) {
			t.Fatal("invalid metadata")
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(io.LimitReader(rc, limit+1))
		if rc.Close() != nil || err != nil || len(raw) != int(f.UncompressedSize64) {
			t.Fatal("unreadable metadata")
		}
		return raw
	}
	raw := small(up.Manifest, 8192)
	sums, err := up.SourceDigests(raw, core)
	if err != nil || len(sums)+1 != len(items) {
		t.Fatal("unexpected kit inventory")
	}
	for name, sum := range sums {
		f := items[name]
		mode := os.FileMode(0644)
		if strings.HasPrefix(name, "bin/") || strings.HasSuffix(name, ".sh") {
			mode = 0755
		}
		if f == nil || f.Mode() != mode {
			t.Fatal("missing or wrong mode", name)
		}
		hash := sha256.New()
		rc, err := f.Open()
		if err != nil {
			t.Fatal("member", name)
		}
		n, err := io.Copy(hash, io.LimitReader(rc, int64(f.UncompressedSize64)+1))
		if rc.Close() != nil || err != nil || n != int64(f.UncompressedSize64) || fmt.Sprintf("%x", hash.Sum(nil)) != sum {
			t.Fatal("member mismatch", name)
		}
	}
	// Match the migration host limits. The build inventory includes the Go module list.
	info := small("BUILD.txt", 128<<10)
	if !bytes.HasPrefix(info, []byte("Tailnet Observer Full, Linux amd64, development kit\nModified upstream tailscale.com@v"+core+"\n")) {
		t.Fatal("bad Linux core marker")
	}
	t.Logf("Verified the %d archived members for Linux Full %s", len(sums), core)
	return raw, info
}

func TestLinuxUpgradeArchive(t *testing.T) {
	fresh, info := readInventory(t, *candidateKit, up.Current)
	if bytes.Count(info, []byte("\nObserver release ")) != 1 || !bytes.Contains(info, []byte("\nObserver release "+buildversion.Current+"\n")) {
		t.Fatal("wrong candidate version")
	}
	prev, err := os.ReadFile("../../internal/linuxupdate/testdata/22a.sha256")
	if err != nil {
		t.Fatal(err)
	}
	a := up.Approval{Format: up.Format, FromCore: up.Legacy, ToCore: up.Current, From: up.SHA(prev), To: up.SHA(fresh),
		Version: buildversion.Current, Sequence: 1, Issued: 100, Expires: 3700}
	if !a.UpdatesAgentUnit() || a.Matches(prev, fresh) != nil {
		t.Fatal("legacy systemd upgrade not recognized")
	}
	if *priorKit != "" {
		raw, oldInfo := readInventory(t, *priorKit, up.Legacy)
		if !bytes.Equal(raw, prev) || !a.Advances(oldInfo) {
			t.Fatal("unexpected original archive")
		}
	}
	write := func(sums []byte) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), up.Manifest)
		if err := os.WriteFile(path, sums, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	src, dst := write(prev), write(fresh)
	out := filepath.Join(t.TempDir(), up.Document)
	start, stop := time.Unix(a.Issued, 0), time.Unix(a.Expires, 0)
	if e := prepare(t.Context(), src, dst, up.Legacy, 1, start, stop, out); e != nil {
		t.Fatal(e)
	}
	approval, e := os.ReadFile(out)
	want, err := a.Canonical()
	if e != nil || err != nil || !bytes.Equal(approval, want) {
		t.Fatal("wrong unsigned request")
	}
	if prepare(t.Context(), dst, src, up.Current, 2, start, stop, filepath.Join(t.TempDir(), up.Document)) == nil {
		t.Fatal("reverse upgrade accepted")
	}
}
