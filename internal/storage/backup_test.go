package storage

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
)

func oldServer(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := openSQLite(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(t.Context(), "PRAGMA auto_vacuum=INCREMENTAL;PRAGMA journal_mode=WAL;"+serverV1); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestBackupAndMigrateServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state #1.sqlite")
	ctx := t.Context()
	db := oldServer(t, path)
	old := &Store{db: db}
	if err := old.Register(ctx, "agent", "instance", binding); err != nil {
		t.Fatal(err)
	}
	b := sample(1, time.Now().UTC())
	if _, err := old.Ingest(ctx, &b); err != nil {
		t.Fatal(err)
	}
	// Keep the v1 connection open so the backup must see committed WAL pages.
	s := mustOpen(t, path)
	count := func(db *sql.DB, query string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRowContext(ctx, query).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d, want %d: %v", query, n, want, err)
		}
	}
	count(s.db, "PRAGMA user_version", 5)
	count(s.db, "SELECT count(*) FROM link_frames WHERE passive IS NOT NULL", 0)
	count(s.db, "SELECT count(*) FROM link_frames WHERE core_source IS NOT NULL", 0)
	count(s.db, "SELECT count(*) FROM link_frames", 0)
	requireCounts(t, s, 1, 1)
	if node(t, s).Snapshot == nil {
		t.Fatal("upgrade lost snapshot")
	}
	if ack, err := s.Ingest(ctx, &b); err != nil || ack.DuplicateCount != 1 {
		t.Fatal("upgrade lost receipt")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s = mustOpen(t, path)
	requireCounts(t, s, 1, 1)
	names, err := filepath.Glob(path + ".before-v2-*.sqlite")
	if err != nil || len(names) != 1 {
		t.Fatalf("backup count %d: %v", len(names), err)
	}
	st, err := os.Stat(names[0])
	if err != nil || st.Size() == 0 || runtime.GOOS != "windows" && st.Mode().Perm() != 0600 {
		t.Fatal("bad backup permissions or size")
	}
	uri := sqliteFile(names[0])
	uri.RawQuery = "mode=ro"
	v1, err := sql.Open("sqlite", uri.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := v1.Close(); err != nil {
			t.Error(err)
		}
	}()
	count(v1, "PRAGMA user_version", 1)
	count(v1, "SELECT count(*) FROM events", 1)
	count(v1, "SELECT count(*) FROM agents WHERE snapshot IS NOT NULL", 1)
	count(v1, "SELECT count(*) FROM sqlite_schema WHERE name='link_frames'", 0)
}

func TestMigrationFailureKeepsVersionOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "original.db")
	db := oldServer(t, path)
	ctx := t.Context()
	if err := initialize(ctx, db, filepath.Join(path, "impossible")); err == nil {
		t.Fatal("continued after failed backup")
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE link_frames(occupied INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if err := initialize(ctx, db, path); err == nil {
		t.Fatal("continued after schema conflict")
	}
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("schema advanced: %v", err)
	}
	var name string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_schema WHERE name='link_states'").Scan(&name); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("partial history migration")
	}
}

func TestContinuousUpgradeHasNoSyntheticBackfill(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "private.sqlite")
	db := oldServer(t, path)
	start := time.Now().UTC().Truncate(time.Second).Add(-5 * time.Minute)
	b := frameBatch(start, 1)
	old := &Store{db: db}
	if err := old.Register(ctx, "agent", testNS.InstanceID, b.Node.Binding); err != nil {
		t.Fatal(err)
	}
	digest, err := checkBatch(b)
	if err != nil {
		t.Fatal(err)
	}
	// Reproduce the old publication transaction: the existing database only
	// has a receipt and the latest continuous snapshot, never a history row.
	if err := transact(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO batches(agent_id,session_id,sequence,digest,sent_at,received_ns)
			VALUES('agent','session',1,?,?,?)`, digest, start.Format(time.RFC3339Nano), start.UnixNano()); err != nil {
			return err
		}
		_, err := publishSnapshot(ctx, tx, b, start, start, "", "")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s := mustOpen(t, path)
	saveFrame(t, s, b)
	frameCounts(t, s, 0, 0)
	if r := readFrames(t, s, "peer.test"); r.Samples != 0 || r.Totals[history.Gap] != history.Window.Milliseconds() {
		t.Fatal("backfilled v1 snapshot")
	}
	saveFrame(t, s, frameBatch(start, 2))
	if r := readFrames(t, s, "peer.test"); r.Samples != 1 || r.Totals.KnownMS() != 0 {
		t.Fatal("crossed schema boundary")
	}
	saveFrame(t, s, frameBatch(start, 3))
	if r := readFrames(t, s, "peer.test"); r.Samples != 2 || r.Totals.KnownMS() != 30000 {
		t.Fatal("missing first observed v2 interval")
	}
	requireCounts(t, s, 3, 0)
}
