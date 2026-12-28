package manager

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/unix"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func localHistoryFixture(t *testing.T) (string, uint32, []byte) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	state, _ := historyData(t)
	data := recordBytes(t, state)
	if err := os.WriteFile(filepath.Join(dir, controlFile), data, 0600); err != nil {
		t.Fatal(err)
	}
	return dir, uint32(os.Geteuid()), data
}

func TestHistoryLocalNoClobberAndManagerReopen(t *testing.T) {
	ctx := t.Context()
	dir, uid, source := localHistoryFixture(t)
	var wins atomic.Int32
	var group sync.WaitGroup
	results := make(chan HistoryReceipt, 8)
	for range cap(results) {
		group.Go(func() {
			got, err := useHistory(ctx, dir, uid, []string{"create"})
			if err == nil {
				wins.Add(1)
				results <- got
			} else if !errors.Is(err, os.ErrExist) {
				t.Errorf("race: %v", err)
			}
		})
	}
	group.Wait()
	close(results)
	if wins.Load() != 1 {
		t.Fatalf("expected a single publisher, got %d", wins.Load())
	}
	got := <-results
	archive := "history-" + got.ID + ".json"
	out := "control-" + got.ID + ".restore"
	if _, err := useHistory(ctx, dir, uid, []string{"verify", got.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := useHistory(ctx, dir, uid, []string{"restore-copy", got.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := useHistory(ctx, dir, uid, []string{"restore-copy", got.ID}); !errors.Is(err, os.ErrExist) {
		t.Fatal("unexpected replacement", err)
	}
	all, err := os.ReadDir(dir)
	if err != nil || len(all) != 3 {
		t.Fatal("residue after publish or conflict", err)
	}
	for _, n := range []string{controlFile, archive, out} {
		i, err := os.Lstat(filepath.Join(dir, n))
		if err != nil || i.Mode() != 0600 || i.Size() == 0 {
			t.Fatal("unexpected restored member", err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, controlFile))
	if err != nil || !bytes.Equal(source, b) {
		t.Fatal("live state changed", err)
	}
	m, err := Open(filepath.Join(dir, out))
	if err != nil {
		t.Fatal(err)
	}
	s := m.View()
	if len(s.Data.Plans) != 2 || len(s.Audit) != 5 || s.active("primary") != nil || s.Data.Nodes[0].State != "unavailable" {
		t.Fatal("incorrect offline state")
	}
	if err := os.Remove(filepath.Join(dir, controlFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := useHistory(ctx, dir, uid, []string{"verify", got.ID}); err != nil {
		t.Fatal("independent verification", err)
	}
	if err := os.Chmod(filepath.Join(dir, archive), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := useHistory(ctx, dir, uid, []string{"verify", got.ID}); err == nil {
		t.Fatal("permissive backup was accepted")
	}
}

func TestHistoryLocalRejectsUnsafeFiles(t *testing.T) {
	for _, fault := range []string{"public dir", "wrong owner", "linked dir", "group readable", "symlink", "hardlink", "fifo", "oversized", "empty", "device directory", "sticky", "bad content"} {
		t.Run(fault, func(t *testing.T) {
			dir, uid, _ := localHistoryFixture(t)
			src := filepath.Join(dir, controlFile)
			dst := filepath.Join(t.TempDir(), "other")
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			switch fault {
			case "public dir":
				must(os.Chmod(dir, 0755))
			case "wrong owner":
				uid++
			case "linked dir":
				must(os.Symlink(dir, dst))
				dir = dst
			case "group readable":
				must(os.Chmod(src, 0640))
			case "symlink":
				must(os.Rename(src, dst))
				must(os.Symlink(dst, src))
			case "hardlink":
				must(os.Link(src, dst))
			case "fifo":
				must(os.Remove(src))
				must(unix.Mkfifo(src, 0600))
			case "oversized":
				must(os.Truncate(src, d.MaxWire+1))
			case "empty":
				must(os.Truncate(src, 0))
			case "device directory":
				must(os.Remove(src))
				must(os.Mkdir(src, 0700))
			case "sticky":
				must(os.Chmod(dir, 0700|os.ModeSticky))
			case "bad content":
				must(os.WriteFile(src, []byte("{}"), 0600))
			}
			if got, err := useHistory(t.Context(), dir, uid, []string{"create"}); err == nil || got != (HistoryReceipt{}) {
				t.Fatal("unsafe input accepted")
			}
			items, err := os.ReadDir(dir)
			if err != nil || len(items) != 1 {
				t.Fatal("invalid inputs caused writes", err)
			}
		})
	}
}

func TestHistoryLocalRejectsLinkAndCancellationAtPublish(t *testing.T) {
	dir, uid, source := localHistoryFixture(t)
	dh, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dh.Close(); err != nil {
			t.Error(err)
		}
	})
	h := localHistory{dir: dh, uid: uid}
	link := filepath.Join(dir, "output")
	if err = os.Symlink(filepath.Join(dir, controlFile), link); err != nil {
		t.Fatal(err)
	}
	if err = h.publish(t.Context(), "output", []byte("new")); !errors.Is(err, os.ErrExist) {
		t.Fatal("existing output accepted", err)
	}
	if _, err = h.read(t.Context(), "output"); err == nil {
		t.Fatal("symlink read")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err = h.publish(cancelled, "other", []byte("new")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = h.read(cancelled, controlFile); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = h.publish(t.Context(), "other", bytes.Repeat([]byte("x"), d.MaxWire+1)); err == nil {
		t.Fatal("oversized output")
	}
	got, err := os.ReadFile(link)
	if err != nil || !bytes.Equal(source, got) {
		t.Fatal("symlink target changed", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("residue", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".new-") {
			t.Fatal("temporary output survived")
		}
	}
}
