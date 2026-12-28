package storage

import (
	"crypto/sha256"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Use the ingest path for both the interval counters and the independent
// ICMP attempts. A fresh selected direct path says nothing about a timeout.
func TestFullQualityAgreesAcrossLiveAndHistory(t *testing.T) {
	const peer = "peer.test"
	ctx := t.Context()
	s := mustOpen(t, filepath.Join(t.TempDir(), "traffic.sqlite"))
	id, ns := ingest.IdentityForMode(testNS, testNS.LocalNodeID, sha256.Sum256([]byte("full-echo")), protocol.AgentModeFull)
	start := time.Now().UTC().Truncate(time.Second).Add(-26 * time.Minute)
	if err := s.Register(ctx, id, ns.InstanceID, frameBatch(start, 1).Node.Binding); err != nil {
		t.Fatal(err)
	}
	cursor := full.Cursor{IncludePassive: true}
	var last time.Time
	for i, trial := range []struct {
		outcome string
		ms      float64
	}{
		{ingest.ProbeReceived, 10}, {ingest.ProbeTimeout, 0}, {ingest.ProbeUnavailable, 0},
		{ingest.ProbeReceived, 18}, {ingest.ProbeCanceled, 0}, {ingest.ProbeReceived, 14}, {"", 0},
	} {
		last = start.Add(time.Duration(min(i, 5)) * 5 * time.Minute)
		if trial.outcome == "" {
			last = last.Add(30 * time.Second)
		}
		b := frameBatch(last.Add(-time.Duration(i)*30*time.Second), i+1)
		b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID, b.TargetNamespaceKey = id, ns.InstanceID, ns.Key()
		b.Node.OS = "linux"
		d := b.Node.LatestDiagnostic
		d.MonotonicOffsetNS = int64(last.Sub(start) + time.Minute)
		paths := map[protocol.PathType]protocol.PathCounters{}
		for _, p := range protocol.CorePaths() {
			paths[p] = protocol.PathCounters{}
		}
		paths[protocol.PathTypeDirectIPv4] = protocol.PathCounters{TxBytes: uint64(i * 700), RxBytes: uint64(i * 42), TxPackets: uint64(i * 3), RxPackets: uint64(i)}
		f := full.Frame{Self: ns.LocalNodeID, Revision: ingest.FullRevision, Source: "mc-0123456789abcdef0123456789abcdef",
			Quality: map[string]full.Reading{peer: {Received: uint64(i * 99), Missing: uint64(i), Pongs: uint64((i + 1) * 3), Path: protocol.PathTypeDirectIPv4, RTTUS: []uint32{12000, 17000, 13000}}},
			Peers:   map[string]protocol.CorePeer{peer: {Generation: 1, Selected: protocol.PathTypeDirectIPv4, Paths: paths}}}
		if err := cursor.Attach(b, f); err != nil {
			t.Fatal(err)
		}
		b.Node.ProbeMode = protocol.ProbeModeAdaptive
		b.Node.Capabilities.CanRunActiveRTTProbe = true
		d.Capabilities = b.Node.Capabilities
		if trial.outcome != "" {
			k := b.IdempotencyKey
			e := protocol.Event{SchemaVersion: b.SchemaVersion, AgentID: id, InstanceID: ns.InstanceID, SessionID: k.SessionID,
				Sequence: k.Sequence, TailnetID: ns.TailnetID, SourceNodeID: ns.LocalNodeID, TargetNodeID: peer,
				CounterSourceID: f.Source, ObservedAt: last.Add(-time.Second), MonotonicOffsetNS: d.MonotonicOffsetNS - int64(time.Second),
				Event: protocol.EventProbeCompleted, Severity: protocol.SeverityInfo, Source: protocol.SourceProbed,
				Confidence: protocol.ConfidenceHigh, ReasonCode: ingest.ProbeReasonFocus,
				Attributes: map[string]string{"method": "icmp", "attempt": "1", "hourly_session": strconv.Itoa(i + 1), "outcome": trial.outcome, "path": string(protocol.PathTypeUnknown)}}
			if trial.ms != 0 {
				e.RTTMs = &trial.ms
			}
			b.Events = []protocol.Event{e}
		}
		saveFrame(t, s, b)
		if i == 1 {
			saveFrame(t, s, b) // replay cannot double the timeout
		}
	}
	now := last.Add(2 * time.Second)
	t.Run("private-timeouts", func(t *testing.T) {
		group, err := s.ActivityForVisiblePeers(t.Context(), ns, id, []string{peer}, last, now)
		if err != nil || group == nil || len(group.Items) != 1 || group.Limited {
			t.Fatal("replay or unsupported measurements in private events", err)
		}
		e := group.Items[0]
		if e.Target != peer || e.Event != protocol.EventProbeCompleted || e.Method != "icmp" || e.Outcome != ingest.ProbeTimeout ||
			!e.At.Equal(start.Add(5*time.Minute-time.Second)) || e.Current != "" || e.Previous != "" {
			t.Fatal("incorrect ICMP event")
		}
		for _, peers := range [][]string{nil, {"removed"}} {
			if r, err := s.ActivityForVisiblePeers(t.Context(), ns, id, peers, last, now); err != nil || r == nil || len(r.Items) != 0 || r.Limited {
				t.Fatal("invisible evidence returned")
			}
		}
		for _, peers := range [][]string{{peer, peer}, {ns.ServerNodeID}, {ns.LocalNodeID}, {"bad/peer"}} {
			if r, err := s.ActivityForVisiblePeers(t.Context(), ns, id, peers, last, now); err == nil || r != nil {
				t.Fatal("ineligible audience")
			}
		}
		other := ns
		other.InstanceID = "new-instance"
		if r, err := s.ActivityForVisiblePeers(t.Context(), other, id, []string{peer}, last, now); err != nil || r == nil || len(r.Items) > 0 {
			t.Fatal("wrong namespace")
		}
	})
	latest, err := s.RecentQuality(ctx, ns, id, last, now)
	if err != nil {
		t.Fatal(err)
	}
	q := latest[peer]
	if p := q.Passive; p == nil || p.Positions != 100 || p.Missing != 1 || p.LossPercent == nil || *p.LossPercent != 1 ||
		len(p.Paths) != 1 || p.Paths[0].P50 != 13 || p.Paths[0].P95 != 17 || p.Paths[0].Jitter == nil || *p.Paths[0].Jitter != 4.5 {
		t.Fatalf("passive sample lost or mixed with ICMP: %+v", p)
	}
	if q.Traffic == nil || q.Traffic.TxBytes != 700 || q.Traffic.RxBytes != 42 || q.Traffic.TxPackets != 3 || q.Traffic.RxPackets != 1 {
		t.Fatalf("unexpected last delta %+v", q.Traffic)
	}
	if q.IntervalProbes != nil {
		t.Fatal("hour-old probes attributed to a later traffic window")
	}
	stats := q.Probes
	if stats == nil || stats.Method != "icmp" || stats.Sent != 4 || stats.Received != 3 || stats.TimedOut != 1 || stats.Excluded != 2 || stats.LossPercent == nil || *stats.LossPercent != 25 || len(stats.Paths) != 1 {
		t.Fatalf("unexpected totals %+v", stats)
	}
	if p := stats.Paths[0]; p.Path != protocol.PathTypeUnknown || p.P50 != 14 || p.P95 != 18 || p.P99 != 18 || p.Jitter == nil || *p.Jitter != 6 {
		t.Fatalf("mixed latency, path or jitter %+v", p)
	}
	r, err := s.HistoryRange(ctx, ns, id, peer, now.Add(-time.Hour), now, now)
	if err != nil || r.Traffic == nil || !reflect.DeepEqual(r.Traffic.Passive, q.Passive) {
		t.Fatal("history and live passive metrics disagree", err)
	}
	if err != nil || len(r.Probes) != 6 || !reflect.DeepEqual(r.ProbeStats, stats) {
		t.Fatalf("inconsistent detail summary %+v, %v", r.ProbeStats, err)
	}
	// With the timeout out of the selected window, no-loss is measured.
	later := start.Add(66 * time.Minute)
	r, err = s.HistoryRange(ctx, ns, id, peer, later.Add(-time.Hour), later, later)
	if err != nil || r.ProbeStats == nil || r.ProbeStats.Sent != 2 || r.ProbeStats.LossPercent == nil || *r.ProbeStats.LossPercent != 0 {
		t.Fatalf("wrong window %+v, %v", r.ProbeStats, err)
	}
}
