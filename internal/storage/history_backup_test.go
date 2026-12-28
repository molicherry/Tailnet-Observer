package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func imageCapture(t *testing.T, s *Store) string {
	t.Helper()
	rows, err := s.Nodes(t.Context(), testNS.TailnetID)
	if err != nil || len(rows) != 1 || rows[0].Snapshot == nil || rows[0].Snapshot.LatestDiagnostic == nil {
		t.Fatal("snapshot state unavailable", err)
	}
	return rows[0].Snapshot.LatestDiagnostic.SnapshotID
}

func historyOwner() HistoryOwner {
	return HistoryOwner{Namespace: testNS, AgentID: "agent", ReaderNodeID: "private-test-reader", Mode: "host"}
}

func TestOnlineHistoryIncludesWALAndRestoresReceipts(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	src := filepath.Join(dir, "source with spaces #.sqlite")
	dest := filepath.Join(dir, "snapshot #1.sqlite")
	restored := filepath.Join(dir, "restored.sqlite")
	s := openFrames(t, src)
	start := time.Now().UTC().Add(-time.Hour)
	if _, err := s.db.ExecContext(ctx, "PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 8; i++ {
		saveFrame(t, s, frameBatch(start, i))
	}
	if st, err := os.Stat(src + "-wal"); err != nil || st.Size() <= 32 {
		t.Fatal("need committed WAL", err)
	}
	o := historyOwner()
	m, err := o.Backup(ctx, src, dest)
	if err != nil {
		t.Fatal(err)
	}
	if m.Format != 1 || m.Schema != serverSchema || len(m.SHA256) != 64 || len(m.Profile) != 64 || m.Bytes <= 0 || !noJournals(dest) {
		t.Fatal("manifest incomplete")
	}
	if st, err := os.Stat(dest); err != nil || st.Size() != m.Bytes || runtime.GOOS != "windows" && st.Mode().Perm() != 0600 {
		t.Fatal("unprotected backup", err)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"omit-this-name", o.Namespace.ServerURL, o.ReaderNodeID, src, dest, "registration", "token"} {
		if strings.Contains(string(raw), value) {
			t.Fatal("manifest includes raw state")
		}
	}
	if err := o.Verify(ctx, dest, m); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Backup(ctx, src, dest); err == nil {
		t.Fatal("overwrote an image")
	}
	if err := o.RestoreCopy(ctx, dest, src, m); err == nil {
		t.Fatal("replaced original store")
	}
	saveFrame(t, s, frameBatch(start, 9))
	if err := o.RestoreCopy(ctx, dest, restored, m); err != nil {
		t.Fatal(err)
	}
	if err := o.RestoreCopy(ctx, dest, restored, m); err == nil {
		t.Fatal("replaced previous recovery")
	}
	copy := mustOpen(t, restored)
	requireCounts(t, copy, 8, 0)
	frameCounts(t, copy, 8, 1)
	if ack, err := copy.Ingest(ctx, frameBatch(start, 8)); err != nil || ack.AckedThroughSeq != 8 {
		t.Fatal("could not replay", err)
	}
	requireCounts(t, copy, 8, 0)
	conflict := frameBatch(start, 8)
	conflict.Node.Hostname = "new-view"
	if _, err := copy.Ingest(ctx, conflict); !errors.Is(err, ErrConflict) {
		t.Fatal("lost digest")
	}
	saveFrame(t, copy, frameBatch(start, 10))
	frameCounts(t, copy, 9, 1)
	if imageCapture(t, s) != "capture-9" || imageCapture(t, copy) != "capture-10" {
		t.Fatal("restore changed source")
	}
	if err := o.Verify(ctx, dest, m); err != nil {
		t.Fatal("image changed", err)
	}
}

func TestOnlineHistoryFixedReadWhileWriterCommits(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	src, dest := filepath.Join(dir, "source"), filepath.Join(dir, "snapshot")
	s := openFrames(t, src)
	start := time.Now().UTC().Add(-time.Hour)
	saveFrame(t, s, frameBatch(start, 1))
	if _, err := s.db.ExecContext(ctx, "CREATE TABLE load(x BLOB); INSERT INTO load VALUES(zeroblob(2097152))"); err != nil {
		t.Fatal(err)
	}
	o := historyOwner()
	err := newHistoryFile(ctx, dest, func(_ *os.File) error {
		return o.read(ctx, src, false, func(c *sql.Conn, _ *sql.Tx) error {
			// The same source is still open for regular ingestion. A later
			// batch must be absent from every page of the pinned snapshot.
			if _, err := s.Ingest(ctx, frameBatch(start, 2)); err != nil {
				return err
			}
			return copyPages(ctx, c, dest)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := o.integrity(ctx, dest); err != nil {
		t.Fatal(err)
	}
	requireCounts(t, s, 2, 0)
	other := mustOpen(t, dest)
	requireCounts(t, other, 1, 0)
	frameCounts(t, other, 1, 1)
	if imageCapture(t, other) != "capture-1" {
		t.Fatal("mixed commits")
	}
}

func TestOnlineHistoryRejectsWrongProfileAndDamagedFiles(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	src, dest := filepath.Join(dir, "source"), filepath.Join(dir, "snapshot")
	s := openFrames(t, src)
	saveFrame(t, s, frameBatch(time.Now().UTC(), 1))
	o := historyOwner()
	out := filepath.Join(dir, "new")
	noOutput := func() {
		t.Helper()
		if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unsuccessful operation left a usable file", err)
		}
	}
	bad := o
	bad.Namespace.TailnetID = "other"
	if _, err := bad.Backup(ctx, src, out); err == nil {
		t.Fatal("foreign database")
	}
	noOutput()
	m, err := o.Backup(ctx, src, dest)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*HistoryOwner){
		func(x *HistoryOwner) { x.Mode = "standalone" }, func(x *HistoryOwner) { x.Namespace.ServerNodeID = "different" },
		func(x *HistoryOwner) { x.Namespace.InstanceID = "other" }, func(x *HistoryOwner) { x.ReaderNodeID = "other" },
		func(x *HistoryOwner) { x.AgentID = "other" }, func(x *HistoryOwner) { x.Namespace.LocalNodeID = "other" },
	} {
		x := o
		change(&x)
		if x.Verify(ctx, dest, m) == nil || x.RestoreCopy(ctx, dest, out, m) == nil {
			t.Fatal("wrong receiver or collector")
		}
		noOutput()
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := o.Backup(canceled, src, out); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := o.RestoreCopy(canceled, dest, out, m); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	noOutput()
	if err := os.WriteFile(dest+"-wal", []byte("unexpected"), 0600); err != nil {
		t.Fatal(err)
	}
	if o.Verify(ctx, dest, m) == nil {
		t.Fatal("accepted sidecar")
	}
	if err := os.Remove(dest + "-wal"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	raw[0] ^= 1
	if err := os.WriteFile(dest, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if o.RestoreCopy(ctx, dest, out, m) == nil {
		t.Fatal("restored modified snapshot")
	}
	noOutput()
	sum := sha256.Sum256(raw)
	m.SHA256 = hex.EncodeToString(sum[:])
	if o.Verify(ctx, dest, m) == nil {
		t.Fatal("accepted corrupt SQLite with recomputed digest")
	}
	if err := os.WriteFile(out+"-journal", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Backup(ctx, src, out); err == nil {
		t.Fatal("ignored pre-existing journal")
	}
	noOutput()
}
