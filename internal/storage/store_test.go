package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

var binding = protocol.TailnetBinding{ControlURL: "https://control.example.invalid", TailnetID: "test-tailnet", NodeID: "test-node"}

// go:embed includes the original bytes in the build inputs. A Windows
// checkout and a source archive must agree even with core.autocrlf=true.
func TestEmbeddedMigrationsUseLF(t *testing.T) {
	for name, script := range map[string]string{
		"server_v1.sql": serverV1, "server_v2.sql": serverV2,
		"server_v3.sql": serverV3, "server_v4.sql": serverV4,
		"server_v5.sql":     serverV5,
		"collectors_v2.sql": collectorsV2, "collectors_v3.sql": collectorsV3,
	} {
		if strings.ContainsRune(script, '\r') {
			t.Errorf("%s must use LF to keep builds reproducible", name)
		}
	}
}

func mustOpen(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return s
}

func registered(t *testing.T) *Store {
	t.Helper()
	s := mustOpen(t, filepath.Join(t.TempDir(), "state.db"))
	if err := s.Register(t.Context(), "agent", "instance", binding); err != nil {
		t.Fatal(err)
	}
	return s
}

func sample(seq uint64, at time.Time) protocol.TelemetryBatch {
	return protocol.TelemetryBatch{
		SchemaVersion: 1, BatchID: "test-batch", SentAt: at,
		IdempotencyKey: protocol.IdempotencyKey{AgentID: "agent", InstanceID: "instance", SessionID: "session", Sequence: seq},
		Node:           protocol.NodeSnapshot{Binding: binding, Hostname: "test-device", AgentMode: protocol.AgentModeLite},
		Events: []protocol.Event{{
			SchemaVersion: 1, TailnetID: binding.TailnetID, AgentID: "agent", InstanceID: "instance", SessionID: "session", Sequence: seq,
			ObservedAt: at, SourceNodeID: binding.NodeID, Event: protocol.EventNetworkChanged,
		}},
	}
}

func requireCounts(t *testing.T, s *Store, batches, events int) {
	t.Helper()
	var gotB, gotE int
	err := s.db.QueryRowContext(t.Context(), "SELECT (SELECT COUNT(*) FROM batches),(SELECT COUNT(*) FROM events)").Scan(&gotB, &gotE)
	if err != nil || gotB != batches || gotE != events {
		t.Fatalf("batches/events=%d/%d, want %d/%d, err=%v", gotB, gotE, batches, events, err)
	}
}

func node(t *testing.T, s *Store) Node {
	t.Helper()
	nodes, err := s.Nodes(t.Context(), binding.TailnetID)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("nodes=%v err=%v", nodes, err)
	}
	return nodes[0]
}

func TestBindingAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private #1", "observer.db")
	ctx := t.Context()
	s := mustOpen(t, path)
	var mode string
	var vacuum int
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("WAL: %q %v", mode, err)
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&vacuum); err != nil || vacuum != 2 {
		t.Fatalf("auto_vacuum: %d %v", vacuum, err)
	}
	b := sample(1, time.Now().UTC())
	if _, err := s.Ingest(ctx, &b); !errors.Is(err, ErrUnregistered) {
		t.Fatalf("unregistered: %v", err)
	}
	if err := s.Register(ctx, "agent", "instance", binding); err != nil {
		t.Fatal(err)
	}
	if got := node(t, s); got.Snapshot != nil || got.ReceivedAt != nil {
		t.Fatalf("invented sample: %+v", got)
	}

	other := binding
	other.TailnetID = "somewhere-else"
	if err := s.Register(ctx, "other", "instance", other); !errors.Is(err, ErrConflict) {
		t.Fatalf("cross-tailnet: %v", err)
	}
	if nodes, err := s.Nodes(ctx, other.TailnetID); err != nil || len(nodes) != 0 {
		t.Fatalf("isolation: %v %v", nodes, err)
	}
	if err := s.Register(ctx, "agent", "other-instance", binding); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed instance: %v", err)
	}
	other = binding
	other.NodeID = "someone-else"
	if err := s.Register(ctx, "agent", "instance", other); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed node: %v", err)
	}
	b.ClockExchange = &protocol.ClockExchangeWire{T1: b.SentAt}
	ack, err := s.Ingest(ctx, &b)
	if err != nil || ack.AcceptedCount != 1 || ack.AckedThroughSeq != 1 || ack.ClockExchange == nil ||
		ack.ClockExchange.T1 != b.SentAt || ack.ClockExchange.T3.Before(ack.ClockExchange.T2) {
		t.Fatalf("ack=%+v err=%v", ack, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = mustOpen(t, path)
	if err := s.Register(ctx, "agent", "instance", binding); err != nil {
		t.Fatal(err)
	}
	before := node(t, s)
	if before.Snapshot == nil || before.Snapshot.Hostname != b.Node.Hostname || before.ReceivedAt == nil {
		t.Fatalf("reopen: %+v", before)
	}
	b.SentAt = b.SentAt.Add(time.Second)
	ack, err = s.Ingest(ctx, &b)
	if err != nil || ack.DuplicateCount != 1 || ack.AcceptedCount != 0 || ack.AckedThroughSeq != 1 {
		t.Fatalf("retry: %+v %v", ack, err)
	}
	b.Node.Hostname = "conflict"
	if ack, err := s.Ingest(ctx, &b); !errors.Is(err, ErrConflict) || ack.AckedThroughSeq != 0 {
		t.Fatalf("conflict: %+v %v", ack, err)
	}
	if got := node(t, s); got.Snapshot.Hostname != before.Snapshot.Hostname || !got.ReceivedAt.Equal(*before.ReceivedAt) {
		t.Fatal("replay changed state")
	}
	requireCounts(t, s, 1, 1)
}

func TestIngestOverlapAndRollback(t *testing.T) {
	s := registered(t)
	ctx := t.Context()
	at := time.Now().UTC().Add(-time.Minute)
	b := sample(2, at)
	if _, err := s.Ingest(ctx, &b); err != nil {
		t.Fatal(err)
	}
	combined := sample(3, at.Add(time.Second))
	combined.Events = []protocol.Event{sample(1, at.Add(-time.Second)).Events[0], b.Events[0], combined.Events[0]}
	combined.Events[1].Event = protocol.EventPathChanged
	if ack, err := s.Ingest(ctx, &combined); !errors.Is(err, ErrConflict) || ack.AckedThroughSeq != 0 {
		t.Fatalf("conflicting event: %+v %v", ack, err)
	}
	requireCounts(t, s, 1, 1)
	combined.Events[1] = b.Events[0]
	ack, err := s.Ingest(ctx, &combined)
	if err != nil || ack.AcceptedCount != 2 || ack.DuplicateCount != 1 || ack.AckedThroughSeq != 3 {
		t.Fatalf("overlap: %+v %v", ack, err)
	}
	requireCounts(t, s, 2, 3)
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fail_snapshot BEFORE UPDATE ON agents BEGIN SELECT RAISE(ABORT, 'injected'); END`); err != nil {
		t.Fatal(err)
	}
	pending := sample(4, at.Add(2*time.Second))
	if ack, err := s.Ingest(ctx, &pending); err == nil || ack.AckedThroughSeq != 0 {
		t.Fatalf("partial write: %+v %v", ack, err)
	}
	requireCounts(t, s, 2, 3)
}

func TestStaleReplayAndTimeIsolation(t *testing.T) {
	s := registered(t)
	ctx := t.Context()
	now := time.Now().UTC()
	first := sample(2, now)
	if _, err := s.Ingest(ctx, &first); err != nil {
		t.Fatal(err)
	}
	old := sample(1, now.Add(-2*time.Hour))
	old.SentAt = now.Add(time.Second)
	old.Node.Hostname = "old"
	if ack, err := s.Ingest(ctx, &old); err != nil || ack.AcceptedCount != 1 {
		t.Fatalf("late: %+v %v", ack, err)
	}
	old.IdempotencyKey.SessionID = "another"
	old.Events[0].SessionID = "another"
	if _, err := s.Ingest(ctx, &old); err != nil {
		t.Fatal(err)
	}
	future := sample(3, now.Add(24*time.Hour))
	future.Node.Hostname = "future"
	if ack, err := s.Ingest(ctx, &future); err != nil || ack.QuarantinedCount != 1 {
		t.Fatalf("future: %+v %v", ack, err)
	}
	if got := node(t, s); got.Snapshot.Hostname != first.Node.Hostname {
		t.Fatalf("live view polluted: %+v", got)
	}
	requireCounts(t, s, 4, 4)
	heartbeat := sample(4, now.Add(time.Second))
	heartbeat.Events = nil
	heartbeat.Node.Hostname = "latest"
	if ack, err := s.Ingest(ctx, &heartbeat); err != nil || ack.AckedThroughSeq != 4 {
		t.Fatalf("snapshot: %+v %v", ack, err)
	}
	if got := node(t, s); got.Snapshot.Hostname != "latest" {
		t.Fatal("snapshot-only heartbeat did not update node")
	}
}

func TestSnapshotSessionOrdering(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "observer.db")
	s := mustOpen(t, path)
	if err := s.Register(ctx, "agent", "instance", binding); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Minute)
	send := func(session string, seq uint64, when time.Time, host string) {
		t.Helper()
		b := sample(seq, when)
		b.Events = nil
		b.Node.Hostname = host
		b.IdempotencyKey.SessionID = session
		ack, err := s.Ingest(ctx, &b)
		if err != nil || ack.AckedThroughSeq != seq || ack.IdempotencyKey != b.IdempotencyKey {
			t.Fatalf("snapshot ack=%+v err=%v", ack, err)
		}
	}
	send("first", 3, at, "previous")
	send("first", 2, at.Add(time.Second), "lower-sequence")
	send("first", 4, at.Add(-time.Minute), "stale")
	if got := node(t, s); got.Snapshot.Hostname != "previous" {
		t.Fatalf("regressing snapshot published: %+v", got)
	}
	send("second", 1, at.Add(2*time.Second), "live")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = mustOpen(t, path)
	live := node(t, s)
	if live.Snapshot.Hostname != "live" {
		t.Fatalf("new session not published: %+v", live)
	}
	// The retry changes only sent_at. Another late batch from the retired
	// session must not be able to win even with a higher sequence.
	send("first", 3, at.Add(3*time.Second), "previous")
	send("first", 5, at.Add(4*time.Second), "retired")
	invalid := sample(6, at.Add(24*time.Hour))
	invalid.Events = nil
	invalid.IdempotencyKey.SessionID = "second"
	if ack, err := s.Ingest(ctx, &invalid); !errors.Is(err, ErrInvalid) || ack.AckedThroughSeq != 0 {
		t.Fatalf("future snapshot: %+v %v", ack, err)
	}
	if got := node(t, s); got.Snapshot.Hostname != "live" || !live.ReceivedAt.Equal(*got.ReceivedAt) {
		t.Fatalf("late replay updated live state: %+v", got)
	}
	requireCounts(t, s, 5, 0)
}

func TestInvalidInputAndCancellation(t *testing.T) {
	s := registered(t)
	at := time.Now().UTC()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	b := sample(1, at)
	if _, err := s.Ingest(ctx, &b); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*protocol.TelemetryBatch)
		want error
	}{
		{"bad payload hash", func(b *protocol.TelemetryBatch) { b.PayloadSHA256 = "incorrect" }, ErrInvalid},
		{"wrong source", func(b *protocol.TelemetryBatch) { b.Events[0].SourceNodeID = "wrong" }, ErrConflict},
		{"wrong instance", func(b *protocol.TelemetryBatch) { b.IdempotencyKey.InstanceID = "wrong"; b.Events = nil }, ErrConflict},
		{"wrong tailnet", func(b *protocol.TelemetryBatch) { b.Node.Binding.TailnetID = "wrong"; b.Events = nil }, ErrConflict},
		{"wrong control", func(b *protocol.TelemetryBatch) { b.Node.Binding.ControlURL = "https://other.example.invalid" }, ErrConflict},
		{"wrong session", func(b *protocol.TelemetryBatch) { b.Events[0].SessionID = "wrong" }, ErrConflict},
		{"invalid cursor", func(b *protocol.TelemetryBatch) { b.IdempotencyKey.Sequence = 99 }, ErrInvalid},
		{"repeated sequence", func(b *protocol.TelemetryBatch) { b.Events = append(b.Events, b.Events[0]) }, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			batch := sample(1, at)
			tc.edit(&batch)
			if ack, err := s.Ingest(t.Context(), &batch); !errors.Is(err, tc.want) || ack.AckedThroughSeq != 0 {
				t.Fatalf("ack=%+v err=%v", ack, err)
			}
		})
	}
	requireCounts(t, s, 0, 0)
}

func TestLiteReplayUsesCaptureTime(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "lite.db")
	s := mustOpen(t, path)
	if err := s.Register(ctx, "agent", "instance", binding); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	snapshot := func(session string, seq uint64, captured time.Time, host string) protocol.TelemetryBatch {
		b := sample(seq, now)
		b.Events = nil
		b.IdempotencyKey.SessionID = session
		b.Node.Hostname, b.BootID = host, "boot"
		b.Node.LatestDiagnostic = &protocol.DiagnosticSnapshot{
			BootID: b.BootID, SnapshotID: b.BatchID, NodeID: binding.NodeID,
			CapturedAt: captured, TransportMode: protocol.TransportModeSchemeATailnetHTTP,
			OfflineCacheStatus: protocol.OfflineCacheBuffering,
		}
		return b
	}
	send := func(b protocol.TelemetryBatch, want error) {
		t.Helper()
		ack, err := s.Ingest(ctx, &b)
		if !errors.Is(err, want) || (want == nil && ack.AckedThroughSeq != b.IdempotencyKey.Sequence) ||
			(want != nil && ack.AckedThroughSeq != 0) {
			t.Fatalf("ingest %s: ack %d, err %v, want %v", b.Node.Hostname, ack.AckedThroughSeq, err, want)
		}
	}
	fresh := snapshot("current", 1, now.Add(-time.Minute), "current")
	send(fresh, nil)
	live := node(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = mustOpen(t, path)
	// A later sent_at or a new session cannot make a two-hour-old sample fresh.
	for _, session := range []string{"current", "unknown"} {
		late := snapshot(session, 2, now.Add(-2*time.Hour), "delayed")
		late.SentAt = now.Add(time.Second)
		send(late, nil)
		late.SentAt = now.Add(2 * time.Second)
		send(late, nil)
		late.Node.LatestDiagnostic.CapturedAt = now
		send(late, ErrConflict)
	}
	for _, invalid := range []time.Time{time.Time{}, now.Add(24 * time.Hour), now.Add(-400 * 24 * time.Hour)} {
		send(snapshot("current", 3, invalid, "bad-capture"), ErrInvalid)
	}
	badSend := snapshot("current", 3, now, "bad-send")
	badSend.SentAt = now.Add(24 * time.Hour)
	send(badSend, ErrInvalid)
	got := node(t, s)
	if got.Snapshot == nil || got.Snapshot.Hostname != "current" || got.Snapshot.LatestDiagnostic == nil ||
		!got.Snapshot.LatestDiagnostic.CapturedAt.Equal(fresh.Node.LatestDiagnostic.CapturedAt) ||
		live.ReceivedAt == nil || got.ReceivedAt == nil || !got.ReceivedAt.Equal(*live.ReceivedAt) {
		t.Fatal("late replay or invalid capture changed the current snapshot")
	}
	requireCounts(t, s, 3, 0)
	send(snapshot("current", 3, now, "recovered"), nil)
	if got := node(t, s); got.Snapshot.Hostname != "recovered" {
		t.Fatal("failed to publish the next fresh capture after a replay")
	}
	requireCounts(t, s, 4, 0)
}

func TestConcurrentRetry(t *testing.T) {
	s := registered(t)
	at := time.Now().UTC()
	const n = 12
	var wg sync.WaitGroup
	accepted := make(chan int, n)
	for range n {
		wg.Go(func() {
			b := sample(1, at)
			ack, err := s.Ingest(t.Context(), &b)
			if err != nil || ack.DuplicateCount+ack.AcceptedCount != 1 {
				t.Errorf("retry: %+v %v", ack, err)
				return
			}
			accepted <- ack.AcceptedCount
		})
	}
	wg.Wait()
	close(accepted)
	total := 0
	for n := range accepted {
		total += n
	}
	if total != 1 {
		t.Fatalf("accepted %d times", total)
	}
	requireCounts(t, s, 1, 1)
}

func TestRefuseUnknownDatabase(t *testing.T) {
	for name, sqlText := range map[string]string{
		"newer":                 "PRAGMA application_id=0x544F5356; PRAGMA user_version=6",
		"missing passive":       serverV1 + serverV2 + serverV3 + serverV4 + "PRAGMA user_version=5",
		"missing counters":      serverV1 + serverV2 + serverV3 + "PRAGMA user_version=4",
		"missing event release": serverV1 + serverV2 + serverV3 + serverV4 + "DROP TRIGGER release_full_events",
		"missing rollups":       serverV1 + serverV2 + "PRAGMA user_version=3",
		"foreign v2":            "PRAGMA user_version=2",
		"invalid v2":            "PRAGMA application_id=0x544F5356; PRAGMA user_version=2",
		"missing history":       serverV1 + "PRAGMA user_version=2",
		"missing trigger":       serverV1 + serverV2 + "DROP TRIGGER release_link_states",
		"invalid v1":            "PRAGMA application_id=0x544F5356; PRAGMA user_version=1",
		"manager":               "PRAGMA application_id=123; PRAGMA user_version=1",
		"unversioned":           "CREATE TABLE unrelated (value TEXT)",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "other.db")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(t.Context(), sqlText); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if s, err := Open(t.Context(), path); err == nil {
				t.Cleanup(func() {
					if err := s.Close(); err != nil {
						t.Error(err)
					}
				})
				t.Fatal("accepted unrelated database")
			}
		})
	}
}
