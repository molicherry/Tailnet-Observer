package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

var testNS = protocol.NamespaceBinding{ServerURL: "http://observer.test:8080", ServerNodeID: "server", LocalNodeID: "client", TailnetID: "lab", InstanceID: "lite", Channel: protocol.TransportModeSchemeATailnetHTTP}

func frameBatch(start time.Time, seq int) *protocol.TelemetryBatch {
	delta := time.Duration(seq-1) * 30 * time.Second
	at := start.Add(delta)
	caps := protocol.Capabilities{CanReadPathKind: true}
	id := fmt.Sprintf("capture-%d", seq)
	return &protocol.TelemetryBatch{
		SchemaVersion: 1, BatchID: id, BootID: "boot-a", SentAt: at, TargetNamespaceKey: testNS.Key(),
		IdempotencyKey: protocol.IdempotencyKey{AgentID: "agent", InstanceID: testNS.InstanceID, SessionID: "session", Sequence: uint64(seq)},
		Node: protocol.NodeSnapshot{
			Binding:  protocol.TailnetBinding{ControlURL: "https://controlplane.tailscale.com", TailnetID: testNS.TailnetID, NodeID: testNS.LocalNodeID, TailnetIPv4: "100.64.0.1"},
			Hostname: "omit-this-name", OS: "Windows", AgentMode: protocol.AgentModeLite, ProbeMode: protocol.ProbeModePassive,
			Reporting: protocol.ReportingUnknown, Lifecycle: protocol.LifecycleRunning, Capabilities: caps,
			LatestDiagnostic: &protocol.DiagnosticSnapshot{NodeID: testNS.LocalNodeID, BootID: "boot-a", SnapshotID: id, CapturedAt: at,
				MonotonicOffsetNS: int64(delta), TransportMode: testNS.Channel, OfflineCacheStatus: protocol.OfflineCacheEmpty,
				Reporting: protocol.ReportingUnknown, Lifecycle: protocol.LifecycleRunning, Capabilities: caps},
			Peers: []protocol.PeerLinkSample{
				{PeerNodeID: "peer.test", PeerTailnetIPs: []string{"100.64.0.2"}, PathType: protocol.PathTypeDirectIPv4, Observed: true, Activity: protocol.ActivityActive, Source: protocol.SourceObserved, Confidence: protocol.ConfidenceMedium, LastSeenAt: at.Add(-time.Second)},
				{PeerNodeID: testNS.ServerNodeID, PathType: protocol.PathTypeUnknown, Activity: protocol.ActivityIdle, Source: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown},
			},
		},
	}
}

func openFrames(t *testing.T, path string) *Store {
	t.Helper()
	s := mustOpen(t, path)
	if err := s.Register(t.Context(), "agent", testNS.InstanceID, frameBatch(time.Now(), 1).Node.Binding); err != nil {
		t.Fatal(err)
	}
	return s
}

func saveFrame(t *testing.T, s *Store, b *protocol.TelemetryBatch) {
	t.Helper()
	if !ingest.ValidBatchForChannel(b, testNS.Channel) {
		t.Fatal("invalid Lite fixture")
	}
	if _, err := s.Ingest(t.Context(), b); err != nil {
		t.Fatal(err)
	}
}

func readFrames(t *testing.T, s *Store, peer string) history.Report {
	t.Helper()
	r, err := s.LinkHistory(t.Context(), testNS, "agent", peer, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func frameCounts(t *testing.T, s *Store, wantFrames, wantStates int) {
	t.Helper()
	var frames, states int
	if err := s.db.QueryRowContext(t.Context(), "SELECT (SELECT count(*) FROM link_frames),(SELECT count(*) FROM link_states)").Scan(&frames, &states); err != nil || frames != wantFrames || states != wantStates {
		t.Fatalf("frames/states = %d/%d want %d/%d: %v", frames, states, wantFrames, wantStates, err)
	}
}

func TestHistoryLateDeliveryAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private #1.sqlite")
	s := openFrames(t, path)
	start := time.Now().UTC().Truncate(time.Second).Add(-3 * time.Hour)
	b := frameBatch(start, 2)
	b.Node.LatestDiagnostic.OfflineCacheStatus = protocol.OfflineCacheBuffering
	saveFrame(t, s, frameBatch(start, 1))
	saveFrame(t, s, frameBatch(start, 3))
	if r := readFrames(t, s, "peer.test"); r.Samples != 2 || r.Totals.KnownMS() != 0 {
		t.Fatal("filled missing frame")
	}
	saveFrame(t, s, b)
	saveFrame(t, s, b)
	requireCounts(t, s, 3, 0)
	frameCounts(t, s, 3, 1)
	if r := readFrames(t, s, "peer.test"); r.Samples != 3 || r.Totals[history.Direct4] != 60000 || r.ClockLead != 0 || r.Excluded != 0 {
		t.Fatal("failed to repair historical interval")
	}
	if r := readFrames(t, s, testNS.ServerNodeID); r.Totals[history.Idle] != 60000 || r.Totals.KnownMS() != 0 {
		t.Fatal("mixed monitor and peer history")
	}
	nodes, err := s.Nodes(t.Context(), testNS.TailnetID)
	if err != nil || len(nodes) != 1 || nodes[0].Snapshot.LatestDiagnostic.SnapshotID != "capture-3" {
		t.Fatal("replaced current snapshot with late delivery")
	}
	var jsonText string
	if err := s.reader.QueryRowContext(t.Context(), `SELECT states||observed FROM link_frames JOIN link_states ON state_digest=digest WHERE sequence=2`).Scan(&jsonText); err != nil || strings.Contains(jsonText, "100.64.") || strings.Contains(jsonText, "omit-this-name") || !strings.Contains(jsonText, fmt.Sprint(b.Node.Peers[0].LastSeenAt.UnixNano())) {
		t.Fatalf("unexpected persisted evidence: %v", err)
	}
	if _, err := s.reader.ExecContext(t.Context(), "DELETE FROM link_frames"); err == nil {
		t.Fatal("reader can write")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openFrames(t, path)
	saveFrame(t, s, b)
	frameCounts(t, s, 3, 1)
	if r := readFrames(t, s, "peer.test"); r.Samples != 3 || r.Totals.KnownMS() != 60000 {
		t.Fatal("history changed on restart")
	}
}

func TestHistoryVisibility(t *testing.T) {
	s := openFrames(t, filepath.Join(t.TempDir(), "private.sqlite"))
	start := time.Now().UTC().Add(-time.Hour)
	reject := func(ns protocol.NamespaceBinding, agent, peer string) {
		t.Helper()
		if _, err := s.LinkHistory(t.Context(), ns, agent, peer, time.Now()); !errors.Is(err, ErrLinkUnavailable) {
			t.Fatalf("unexpected visibility: %v", err)
		}
	}
	reject(testNS, "agent", "peer.test")
	saveFrame(t, s, frameBatch(start, 1))
	for _, peer := range []string{"client", "absent", "peer", "peer.test[0]", "../peer", `peer."test"`} {
		reject(testNS, "agent", peer)
	}
	reject(testNS, "other", "peer.test")
	ns := testNS
	ns.TailnetID = "other"
	reject(ns, "agent", "peer.test")
	ns = testNS
	ns.ServerURL = "http://another.test:8080"
	if r, err := s.LinkHistory(t.Context(), ns, "agent", "peer.test", time.Now()); err != nil || r.Samples != 0 {
		t.Fatalf("crossed a namespace: %v", err)
	}
	missing := frameBatch(start, 2)
	missing.Node.Peers = missing.Node.Peers[1:]
	saveFrame(t, s, missing)
	reject(testNS, "agent", "peer.test")
	saveFrame(t, s, frameBatch(start, 3))
	if r := readFrames(t, s, "peer.test"); r.Samples != 2 || r.Totals.KnownMS() != 0 {
		t.Fatal("bridged an absent peer")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.LinkHistory(ctx, testNS, "agent", "peer.test", time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}

func TestHistoryAtomicFailureAndLimits(t *testing.T) {
	s := openFrames(t, filepath.Join(t.TempDir(), "private.sqlite"))
	now := time.Now().UTC()
	start := now.Add(-time.Hour)
	ctx := t.Context()
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fail_publish BEFORE UPDATE ON agents BEGIN SELECT RAISE(ABORT,'simulated failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(ctx, frameBatch(start, 1)); err == nil {
		t.Fatal("missing rollback")
	}
	requireCounts(t, s, 0, 0)
	frameCounts(t, s, 0, 0)
	if _, err := s.db.ExecContext(ctx, "DROP TRIGGER fail_publish"); err != nil {
		t.Fatal(err)
	}
	saveFrame(t, s, frameBatch(start, 1))
	big := frameBatch(start, 2)
	for i := range 300 {
		p := big.Node.Peers[1]
		p.PeerNodeID = fmt.Sprintf("%s%d", strings.Repeat("n", 110), i)
		big.Node.Peers = append(big.Node.Peers, p)
	}
	saveFrame(t, s, big)
	saveFrame(t, s, frameBatch(start, 3))
	frameCounts(t, s, 3, 1)
	if r := readFrames(t, s, "peer.test"); r.Excluded != 1 || r.Samples != 2 || r.Totals.KnownMS() != 0 {
		t.Fatal("oversized frame must break continuity")
	}
	b := frameBatch(now.Add(45*time.Second), 4)
	b.Node.Peers[0].PathType = protocol.PathTypeDirectIPv6
	saveFrame(t, s, b)
	nodes, err := s.Nodes(ctx, testNS.TailnetID)
	if err != nil || nodes[0].Snapshot.LatestDiagnostic.SnapshotID != "capture-3" {
		t.Fatal("published far future capture")
	}
	r, err := s.LinkHistory(ctx, testNS, "agent", "peer.test", now.Add(5*time.Minute))
	if err != nil || r.Samples != 2 || r.Excluded != 2 || r.ClockLead != 1 {
		t.Fatalf("future time not isolated: %v", err)
	}
	frameCounts(t, s, 4, 2)
	prune := func(id int64, cut time.Time) {
		t.Helper()
		if err := transact(ctx, s.db, func(tx *sql.Tx) error { return pruneFrames(ctx, tx, id, cut.UnixNano()) }); err != nil {
			t.Fatal(err)
		}
	}
	prune(1, start.Add(time.Second))
	frameCounts(t, s, 3, 2)
	prune(0, now)
	frameCounts(t, s, 1, 1)
	prune(4, now)
	frameCounts(t, s, 0, 0)
	requireCounts(t, s, 4, 0)
	old := frameBatch(now.Add(-8*24*time.Hour), 5)
	saveFrame(t, s, old)
	frameCounts(t, s, 0, 0)
}

func TestHistoryConcurrentReadWrite(t *testing.T) {
	s := openFrames(t, filepath.Join(t.TempDir(), "private.sqlite"))
	start := time.Now().UTC().Add(-time.Hour)
	saveFrame(t, s, frameBatch(start, 1))
	ctx := t.Context()
	var group sync.WaitGroup
	for range 3 {
		group.Go(func() {
			for range 8 {
				r, err := s.LinkHistory(ctx, testNS, "agent", "peer.test", time.Now())
				if err != nil || r.Samples < 1 || r.Totals.KnownMS() != int64(r.Samples-1)*30000 {
					t.Errorf("inconsistent WAL snapshot: %v", err)
					return
				}
			}
		})
	}
	for i := 2; i <= 20; i++ {
		saveFrame(t, s, frameBatch(start, i))
	}
	group.Wait()
}
