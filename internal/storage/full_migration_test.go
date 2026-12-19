package storage

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestCollectorV1BackupAndIndependentFullGrant(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "grants.sqlite")
	if cli, err := OpenExistingCollectorAccess(ctx, path, "one-scope"); err == nil || cli != nil {
		t.Fatal("missing store opened")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("CLI created an authorization store")
	}
	ns, now := collectorNS(), time.Now().UTC().Truncate(time.Second)
	prev, err := openSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := prev.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := prev.ExecContext(ctx, "PRAGMA journal_mode=WAL;"+collectorSchema+"INSERT INTO target VALUES(1,'one-scope')"); err != nil {
		t.Fatal(err)
	}
	original := sha256.Sum256([]byte("first synthetic writer"))
	liteID, liteNS := ingest.CollectorIdentity(ns, "second", original)
	if _, err := prev.ExecContext(ctx, `INSERT INTO grants(agent,instance,node,digest,state,requested,deadline,decided)
	VALUES(?,?,'second',?,'active',?,?,?)`, liteID, liteNS.InstanceID, original[:], now.Unix(), now.Add(CollectorRequestTTL).Unix(), now.Unix()); err != nil {
		t.Fatal(err)
	}
	check := func(expected int) {
		t.Helper()
		names, err := filepath.Glob(path + ".before-v2-*.sqlite")
		if err != nil || len(names) != expected {
			t.Fatalf("backup count %d, err %v", len(names), err)
		}
		if expected == 0 {
			return
		}
		db, err := openSQLite(ctx, names[0])
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}()
		var v, n int
		if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil || v != 1 {
			t.Fatal("backup version", err)
		}
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM grants WHERE agent=? AND digest=? AND state='active'", liteID, original[:]).Scan(&n); err != nil || n != 1 {
			t.Fatal("backup lost active grant", err)
		}
	}
	if other, err := OpenCollectorAccess(ctx, path, "another-binding"); !errors.Is(err, ErrConflict) || other != nil {
		t.Fatal("wrong pairing migrated")
	}
	check(0)
	if cli, err := OpenExistingCollectorAccess(ctx, path, "one-scope"); err == nil || cli != nil {
		t.Fatal("CLI silently upgraded the live grants")
	}
	check(0)
	a := collectorDB(t, path)
	cli, err := OpenExistingCollectorAccess(ctx, path, "one-scope")
	if err != nil {
		t.Fatal("management cannot reopen migrated store", err)
	}
	if err := cli.Close(); err != nil {
		t.Fatal(err)
	}
	check(1)
	if state, err := a.Request(ctx, ns, "second", original, now); err != nil || state != "active" {
		t.Fatal("existing Lite changed", err)
	}
	if _, err := a.RequestWriter(ctx, ns, "second", original, now, true); !errors.Is(err, ErrCollectorDenied) {
		t.Fatal("Lite secret re-used for Full")
	}
	newDigest := sha256.Sum256([]byte("second synthetic writer"))
	fullID, _ := ingest.WriterIdentity(ns, "second", newDigest, true)
	if state, err := a.RequestWriter(ctx, ns, "second", newDigest, now, true); err != nil || state != "pending" {
		t.Fatal("Full inherited approval", err)
	}
	if err := a.Decide(ctx, fullID, "approve", now); err != nil {
		t.Fatal(err)
	}
	if err := a.Decide(ctx, fullID, "revoke", now); err != nil {
		t.Fatal(err)
	}
	if state, err := a.Request(ctx, ns, "second", original, now); err != nil || state != "active" {
		t.Fatal("Full revocation affected Lite")
	}
	collectorDB(t, path)
	check(1)
}

func TestReopenV3WithExistingLiteWindow(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "monitor.sqlite")
	db := oldServer(t, path)
	if _, err := db.ExecContext(ctx, serverV2+serverV3); err != nil {
		t.Fatal(err)
	}
	old := &Store{db: db}
	start := time.Now().UTC().Add(-5 * time.Minute)
	first := frameBatch(start, 1)
	if err := old.Register(ctx, "agent", testNS.InstanceID, first.Node.Binding); err != nil {
		t.Fatal(err)
	}
	saveFrame(t, old, first)
	saveFrame(t, old, frameBatch(start, 2))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s := mustOpen(t, path)
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	saveFrame(t, s, first)
	frameCounts(t, s, 2, 1)
	if r := readFrames(t, s, "peer.test"); r.Samples != 2 || r.Totals[history.Direct4] != 30000 || r.Traffic != nil {
		t.Fatal("incorrect migrated Lite history")
	}
	if got, err := s.Nodes(ctx, testNS.TailnetID); err != nil || len(got) != 1 || got[0].Snapshot == nil || got[0].Snapshot.Core != nil {
		t.Fatal("invented counters")
	}
	saveFrame(t, s, frameBatch(start, 3))
	if r := readFrames(t, s, "peer.test"); r.Samples != 3 || r.Totals[history.Direct4] != 60000 || r.Traffic != nil {
		t.Fatal("new Lite frames disconnected after migration")
	}
	names, err := filepath.Glob(path + ".before-v4-*.sqlite")
	if err != nil || len(names) != 1 {
		t.Fatal("v3 recovery point", err)
	}
	verify, err := openSQLite(ctx, names[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := verify.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := verifyServerSchema(ctx, verify, 3); err != nil {
		t.Fatal(err)
	}
	frameCounts(t, &Store{db: verify}, 2, 1)
	var v int
	if err := verify.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil || v != 3 {
		t.Fatal("backup not v3", err)
	}
}

func TestFullFrameExpiryPreservesReceipts(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "full.sqlite")
	s := mustOpen(t, path)
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	start := time.Now().UTC().Add(-2 * time.Minute)
	agent, ns := ingest.WriterIdentity(testNS, testNS.LocalNodeID, sha256.Sum256([]byte("test writer")), true)
	if err := s.Register(ctx, agent, ns.InstanceID, frameBatch(start, 1).Node.Binding); err != nil {
		t.Fatal(err)
	}
	paths := map[protocol.PathType]protocol.PathCounters{}
	for _, k := range protocol.CorePaths() {
		paths[k] = protocol.PathCounters{}
	}
	const peer = "peer.test"
	frame := full.Frame{Self: ns.LocalNodeID, Revision: ingest.FullRevision, Source: "mc-0123456789abcdef0123456789abcdef",
		Peers: map[string]protocol.CorePeer{peer: {Generation: 1, Selected: protocol.PathTypeDirectIPv4, Paths: paths}}}
	var cursor full.Cursor
	capture := func(i int) *protocol.TelemetryBatch {
		t.Helper()
		b := frameBatch(start, i)
		b.Node.OS = "linux"
		b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID, b.TargetNamespaceKey = agent, ns.InstanceID, ns.Key()
		if err := cursor.Attach(b, frame); err != nil {
			t.Fatal(err)
		}
		return b
	}
	first := capture(1)
	saveFrame(t, s, first)
	frame.Cursor = 2
	frame.Events = []full.Change{
		{Peer: peer, Sequence: 1, At: start.Add(10 * time.Second), AgeNS: int64(20 * time.Second), Previous: protocol.PathTypeDirectIPv4, Current: protocol.PathTypeDERP},
		{Peer: peer, Sequence: 2, At: start.Add(25 * time.Second), AgeNS: int64(5 * time.Second), Previous: protocol.PathTypeDERP, Current: protocol.PathTypeDirectIPv4},
	}
	second := capture(2)
	saveFrame(t, s, second)
	requireCounts(t, s, 2, 2)
	now := time.Now().UTC()
	r, err := s.LinkHistory(ctx, ns, agent, peer, now)
	if err != nil || r.Traffic == nil || len(r.Traffic.Events) != 2 || r.Totals[history.ActiveUnknown] != 30000 || r.Totals.KnownMS() != 0 {
		t.Fatal("round trip between equal samples cannot imply a continuous direct path", err)
	}
	if err := transact(ctx, s.db, func(tx *sql.Tx) error { return pruneFrames(ctx, tx, 0, now.UnixNano()) }); err != nil {
		t.Fatal(err)
	}
	requireCounts(t, s, 2, 0)
	frameCounts(t, s, 0, 0)
	if ack, err := s.Ingest(ctx, second); err != nil || ack.DuplicateCount != 2 {
		t.Fatal("receipt lost after expiry", err)
	}
	overlap := *first
	overlap.IdempotencyKey.Sequence = 2
	if _, err := s.Ingest(ctx, &overlap); !errors.Is(err, ErrConflict) {
		t.Fatal("expired range reused", err)
	}
	requireCounts(t, s, 2, 0)
	frameCounts(t, s, 0, 0)
}
