package storage

import (
	"crypto/sha256"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestDiagnosticSignalsProjectOnlyFreshVisibleTraffic(t *testing.T) {
	const peer = "peer.test"
	s := mustOpen(t, filepath.Join(t.TempDir(), "diagnostic.sqlite"))
	id, ns := ingest.IdentityForMode(testNS, testNS.LocalNodeID, sha256.Sum256([]byte("full-diag")), protocol.AgentModeFull)
	start := time.Now().UTC().Truncate(time.Second).Add(-100 * time.Second)
	if err := s.Register(t.Context(), id, ns.InstanceID, frameBatch(start, 1).Node.Binding); err != nil {
		t.Fatal(err)
	}
	cur := full.Cursor{IncludePassive: true}
	var last time.Time
	for i := 0; i < 4; i++ {
		b := frameBatch(start, i+1)
		b.Node.OS = "linux"
		b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID, b.TargetNamespaceKey = id, ns.InstanceID, ns.Key()
		last = b.Node.LatestDiagnostic.CapturedAt
		paths := make(map[protocol.PathType]protocol.PathCounters)
		for _, path := range protocol.CorePaths() {
			paths[path] = protocol.PathCounters{}
		}
		k := protocol.PathTypeDirectIPv4
		f := full.Frame{Self: ns.LocalNodeID, Revision: ingest.FullRevision, Source: "mc-0123456789abcdef0123456789abcdef"}
		if i >= 2 {
			k = protocol.PathTypeDERP
			f.Cursor = 1
		}
		if i == 2 {
			f.Events = []full.Change{{Peer: peer, Sequence: 1, At: last.Add(-time.Second), AgeNS: int64(time.Second), Previous: protocol.PathTypeDirectIPv4, Current: k}}
		}
		n, m := uint64(min(i, 1)), uint64(max(i-1, 0))
		paths[protocol.PathTypeDirectIPv4] = protocol.PathCounters{TxBytes: n * 100, TxPackets: n}
		paths[protocol.PathTypeDERP] = protocol.PathCounters{RxBytes: m * 64, RxPackets: m}
		f.Peers = map[string]protocol.CorePeer{peer: {Generation: 1, Selected: k, Paths: paths}}
		f.Quality = map[string]full.Reading{peer: {Received: m, Path: protocol.PathTypeUnknown}}
		if err := cur.Attach(b, f); err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		saveFrame(t, s, b)
	}
	now := last.Add(2 * time.Second)
	// All records were uploaded at once. Reject backlog before replaying
	// the same fixture with its own simulated server receipt clock.
	if v, e := s.DiagnosticSignals(t.Context(), ns, id, []string{peer}, last, time.Now().UTC()); e != nil || len(v) != 0 {
		t.Fatalf("stale upload %v %v", e, v)
	}
	if _, err := s.db.ExecContext(t.Context(), `UPDATE batches SET received_ns=(SELECT captured_ns FROM link_frames f
 WHERE f.agent_id=batches.agent_id AND f.session_id=batches.session_id AND f.sequence=batches.sequence)`); err != nil {
		t.Fatal(err)
	}
	t.Run("alert-journal", func(t *testing.T) {
		signals, e := s.AlertSignals(t.Context(), ns, id, []string{peer, "unseen"}, last, now)
		a := signals[peer].Alert
		if e != nil || len(signals) != 1 || a == nil || signals[peer].Fallback == nil || a.Switches != 1 || !a.StableFrom.Equal(last.Add(-30*time.Second)) {
			t.Fatalf("no correlated switch %v %+v", e, a)
		}
	})
	t.Run("private-diagnostic-signals", func(t *testing.T) {
		signals, e := s.DiagnosticSignals(t.Context(), ns, id, []string{peer, "unseen"}, last, now)
		if e != nil || len(signals) != 1 || signals[peer].Inbound == nil || signals[peer].Inbound.Heartbeat || signals[peer].Fallback == nil || !signals[peer].Fallback.FirstRelay.Equal(last.Add(-30*time.Second)) {
			t.Fatal("missing recent authenticated traffic", e, signals)
		}
		for _, hidden := range [][]string{nil, {"unseen"}} {
			if v, e := s.DiagnosticSignals(t.Context(), ns, id, hidden, last, now); e != nil || len(v) != 0 {
				t.Fatal("hidden diagnostic", v, e)
			}
		}
		for _, invalid := range [][]string{{peer, peer}, {ns.ServerNodeID}, {ns.LocalNodeID}, {"bad peer"}} {
			if _, e := s.DiagnosticSignals(t.Context(), ns, id, invalid, last, now); e == nil {
				t.Fatal("unvalidated peer")
			}
		}
		other := ns
		other.InstanceID = "new-writer"
		if v, e := s.DiagnosticSignals(t.Context(), other, id, []string{peer}, last, now); e != nil || len(v) != 0 {
			t.Fatal("other writer", e)
		}
		if v, e := s.DiagnosticSignals(t.Context(), ns, id, []string{peer}, last.Add(-time.Second), now); e != nil || len(v) != 0 {
			t.Fatal("stale snapshot", e)
		}
	})

	if _, e := s.db.ExecContext(t.Context(), "UPDATE events SET quarantined=1"); e != nil {
		t.Fatal(e)
	}
	if v, e := s.DiagnosticSignals(t.Context(), ns, id, []string{peer}, last, now); e != nil || v[peer].Fallback != nil || v[peer].Inbound == nil {
		t.Fatal("quarantined or missing journal", e, v)
	}
	if v, e := s.AlertSignals(t.Context(), ns, id, []string{peer}, last, now); e != nil || v[peer].Fallback != nil || v[peer].Alert == nil || v[peer].Alert.Switches != 0 {
		t.Fatalf("unattested transition used %v %+v", e, v)
	}
	if _, e := s.db.ExecContext(t.Context(), `UPDATE link_frames SET captured_ns=? WHERE sequence=3`, last.UnixNano()); e != nil {
		t.Fatal(e)
	}
	if v, e := s.DiagnosticSignals(t.Context(), ns, id, []string{peer}, last, now); e != nil || len(v) != 0 {
		t.Fatalf("tied frames %v %v", e, v)
	}
}
