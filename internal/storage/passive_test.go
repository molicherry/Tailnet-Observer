package storage

import (
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestUpgradeFourRetainsHistoryAndBackup(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "server.db")
	db := oldServer(t, path)
	if _, err := db.ExecContext(ctx, serverV2+serverV3+serverV4); err != nil {
		t.Fatal(err)
	}
	old := &Store{db: db}
	start := time.Now().UTC().Add(-2 * time.Minute)
	b := frameBatch(start, 1)
	if err := old.Register(ctx, "agent", testNS.InstanceID, b.Node.Binding); err != nil {
		t.Fatal(err)
	}
	saveFrame(t, old, b)
	saveFrame(t, old, frameBatch(start, 2))
	s := mustOpen(t, path)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if i > 0 {
			s = mustOpen(t, path)
		}
		var n int
		if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM link_frames WHERE passive IS NULL").Scan(&n); err != nil || n != 2 {
			t.Fatal("invented passive samples during migration", n, err)
		}
		if r := readFrames(t, s, "peer.test"); r.Samples != 2 || r.Totals.KnownMS() != 30000 {
			t.Fatal("v4 history lost", r.Samples, r.Totals.KnownMS())
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	names, err := filepath.Glob(path + ".before-v5-*.sqlite")
	if err != nil || len(names) != 1 {
		t.Fatalf("backup count %d: %v", len(names), err)
	}
	uri := sqliteFile(names[0])
	uri.RawQuery = "mode=ro"
	backup, err := sql.Open("sqlite", uri.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if e := backup.Close(); e != nil {
			t.Error(e)
		}
	}()
	if err := verifyServerSchema(ctx, backup, 4); err != nil {
		t.Fatal(err)
	}
	var v, n, fields int
	if err := backup.QueryRowContext(ctx, `SELECT (SELECT user_version FROM pragma_user_version),
		(SELECT count(*) FROM link_frames),
		(SELECT count(*) FROM pragma_table_info('link_frames') WHERE name='passive')`).Scan(&v, &n, &fields); err != nil || v != 4 || n != 2 || fields != 0 {
		t.Fatalf("incorrect backup: version %d rows %d columns %d: %v", v, n, fields, err)
	}
}

func TestUpgradeFiveStopsOnConflict(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "conflict.db")
	db := oldServer(t, path)
	if _, err := db.ExecContext(ctx, serverV2+serverV3+serverV4+"ALTER TABLE link_frames ADD COLUMN passive INTEGER;"); err != nil {
		t.Fatal(err)
	}
	if err := initialize(ctx, db, path); err == nil {
		t.Fatal("ignored v4 conflict")
	}
	var v int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil || v != 4 {
		t.Fatal("lost existing schema", v, err)
	}
}

func TestPassiveStorageFitsFullBudget(t *testing.T) {
	core := &protocol.CoreSnapshot{Peers: map[string]protocol.CorePeer{}}
	p := &protocol.PassiveInterval{SinceNS: math.MaxInt64 - 100, Positions: math.MaxUint32, Missing: math.MaxUint32, Path: protocol.PathTypeDirectIPv6, Limited: true}
	for i := 0; i < protocol.MaxPassiveRTT; i++ {
		p.RTTUS = append(p.RTTUS, 10000000)
	}
	if !p.Valid() {
		t.Fatal("invalid worst-case interval")
	}
	for i := 0; i < ingest.MaxCorePeers; i++ {
		id := fmt.Sprintf("p%0127d", i)
		if !ingest.ValidID(id) {
			t.Fatal("invalid long ID")
		}
		core.Peers[id] = protocol.CorePeer{Passive: p}
	}
	raw, err := packPassive(core)
	if err != nil || raw == nil || len(*raw) > 256<<10 {
		t.Fatal("passive ceiling too small", err)
	}
	t.Logf("largest passive frame %d B", len(*raw))
}
