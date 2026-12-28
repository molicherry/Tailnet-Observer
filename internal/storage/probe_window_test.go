package storage

import (
	"crypto/sha256"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestIntervalProbesSameFrameOnly(t *testing.T) {
	for _, mode := range []protocol.AgentMode{protocol.AgentModeFull, protocol.AgentModeEmbedded} {
		t.Run(string(mode), func(t *testing.T) {
			const peer = "peer.test"
			ctx := t.Context()
			s := mustOpen(t, filepath.Join(t.TempDir(), "interval.sqlite"))
			id, ns := ingest.IdentityForMode(testNS, testNS.LocalNodeID, sha256.Sum256([]byte(mode)), mode)
			start := time.Now().UTC().Truncate(time.Second).Add(-4 * time.Minute)
			if err := s.Register(ctx, id, ns.InstanceID, frameBatch(start, 1).Node.Binding); err != nil {
				t.Fatal(err)
			}
			var cursor full.Cursor
			for i, trial := range []struct {
				outcome string
				age     time.Duration
				present bool
			}{
				{"", 0, false},
				{ingest.ProbeTimeout, 0, true},
				{ingest.ProbeReceived, 30 * time.Second, false},
				{ingest.ProbeReceived, 30*time.Second - time.Nanosecond, true},
				{ingest.ProbeCanceled, time.Second, false},
				{ingest.ProbeUnavailable, time.Second, false},
				{"", 0, false},
			} {
				b := frameBatch(start, i+1)
				b.IdempotencyKey.AgentID, b.IdempotencyKey.InstanceID, b.TargetNamespaceKey = id, ns.InstanceID, ns.Key()
				b.Node.OS = "linux"
				d := b.Node.LatestDiagnostic
				paths := map[protocol.PathType]protocol.PathCounters{}
				for _, k := range protocol.CorePaths() {
					paths[k] = protocol.PathCounters{}
				}
				kind := protocol.PathTypeDirectIPv4
				paths[kind] = protocol.PathCounters{TxBytes: 700 * uint64(i), RxBytes: 120 * uint64(i), TxPackets: 7 * uint64(i), RxPackets: 2 * uint64(i)}
				f := full.Frame{Self: ns.LocalNodeID, Revision: ingest.FullRevision, Source: "mc-0123456789abcdef0123456789abcdef",
					Peers: map[string]protocol.CorePeer{peer: {Generation: 1, Selected: kind, Paths: paths}}}
				method := "icmp"
				if mode == protocol.AgentModeEmbedded {
					method = "disco"
					f.Revision = ingest.EmbeddedRevision
					f.Dials = &full.DialCounts{}
				}
				if err := cursor.Attach(b, f); err != nil {
					t.Fatal(err)
				}
				b.Node.ProbeMode = protocol.ProbeModeAdaptive
				b.Node.Capabilities.CanRunActiveRTTProbe = true
				d.Capabilities = b.Node.Capabilities
				at := d.CapturedAt.Add(-trial.age)
				if trial.outcome != "" {
					k := b.IdempotencyKey
					e := protocol.Event{SchemaVersion: b.SchemaVersion, AgentID: id, InstanceID: ns.InstanceID, SessionID: k.SessionID,
						Sequence: k.Sequence, TailnetID: ns.TailnetID, SourceNodeID: ns.LocalNodeID, TargetNodeID: peer, CounterSourceID: f.Source,
						ObservedAt: at, MonotonicOffsetNS: d.MonotonicOffsetNS - int64(trial.age),
						Event: protocol.EventProbeCompleted, Severity: protocol.SeverityInfo, Source: protocol.SourceProbed, Confidence: protocol.ConfidenceHigh,
						ReasonCode: ingest.ProbeReasonFocus, Attributes: map[string]string{"method": method, "attempt": "1", "hourly_session": "1", "outcome": trial.outcome, "path": "unknown"}}
					if trial.outcome == ingest.ProbeReceived {
						ms := 15.0
						e.RTTMs = &ms
					}
					b.Events = []protocol.Event{e}
				}
				saveFrame(t, s, b)
				if i == 0 {
					continue
				}
				saveFrame(t, s, b)
				quality, err := s.RecentQuality(ctx, ns, id, d.CapturedAt, d.CapturedAt.Add(time.Second))
				if err != nil {
					t.Fatal(err)
				}
				q := quality[peer]
				if v := q.Traffic; v == nil || v.TxBytes != 700 || v.RxBytes != 120 || v.TxPackets != 7 || v.RxPackets != 2 || v.CoveredMS != 30000 {
					t.Fatalf("frame %d: traffic changed %+v", i, v)
				}
				if q.Probes == nil || q.Probes.TimedOut != 1 {
					t.Fatalf("frame %d: hourly evidence lost or duplicated", i)
				}
				v := q.IntervalProbes
				if (v != nil) != trial.present {
					t.Fatalf("frame %d: wrong window %+v", i, v)
				}
				if v != nil && (v.Method != method || !v.First.Equal(at) || !v.Last.Equal(at) || v.Received+v.TimedOut != 1 || (v.Received == 1) != (trial.outcome == ingest.ProbeReceived)) {
					t.Fatalf("frame %d: bad completion %+v", i, v)
				}
				other := ns
				other.InstanceID = "another"
				if hidden, err := s.RecentQuality(ctx, other, id, d.CapturedAt, d.CapturedAt.Add(time.Second)); err != nil || len(hidden) != 0 {
					t.Fatal("crossed namespace", err)
				}
			}
		})
	}
}

func TestIntervalProbeGuards(t *testing.T) {
	id, ns := ingest.IdentityForMode(testNS, testNS.LocalNodeID, sha256.Sum256([]byte("scope")), protocol.AgentModeEmbedded)
	start := time.Date(2026, 1, 1, 1, 1, 1, 0, time.UTC)
	a := history.Sample{At: start, Session: "first", Boot: "a", Sequence: 9, CoreSource: "one"}
	b := a
	b.At, b.OffsetNS, b.Sequence, b.EventCount = start.Add(30*time.Second), int64(30*time.Second), 11, 2
	w := probeWindow{ns: ns, agent: id, start: a, end: b}
	e := protocol.Event{AgentID: id, InstanceID: ns.InstanceID, SessionID: a.Session, Sequence: 11, TailnetID: ns.TailnetID, SourceNodeID: ns.LocalNodeID, TargetNodeID: "test.peer", CounterSourceID: a.CoreSource, ObservedAt: start.Add(20 * time.Second), MonotonicOffsetNS: int64(20 * time.Second)}
	p := ingest.ProbeFields{Peer: e.TargetNodeID, At: e.ObservedAt, Method: "disco", Outcome: ingest.ProbeTimeout}
	for name, change := range map[string]func(*probeWindow, *protocol.Event){
		"session":  func(_ *probeWindow, event *protocol.Event) { event.SessionID = "other" },
		"boot":     func(window *probeWindow, _ *protocol.Event) { window.end.Boot = "other" },
		"instance": func(_ *probeWindow, event *protocol.Event) { event.InstanceID = "other" },
		"source":   func(_ *probeWindow, event *protocol.Event) { event.CounterSourceID = "two" },
		"writer":   func(_ *probeWindow, event *protocol.Event) { event.AgentID = "different" },
		"node":     func(_ *probeWindow, event *protocol.Event) { event.SourceNodeID = e.TargetNodeID },
		"target":   func(_ *probeWindow, event *protocol.Event) { event.TargetNodeID = ns.ServerNodeID },
		"monitor":  func(window *probeWindow, _ *protocol.Event) { window.ns.ServerNodeID = e.TargetNodeID },
		"lag":      func(_ *probeWindow, event *protocol.Event) { event.MonotonicOffsetNS -= int64(2 * time.Second) },
		"monobound": func(_ *probeWindow, event *protocol.Event) {
			event.MonotonicOffsetNS = 0
			event.ObservedAt = start.Add(time.Nanosecond)
		},
		"wallbound": func(_ *probeWindow, event *protocol.Event) {
			event.ObservedAt = b.At.Add(time.Nanosecond)
			event.MonotonicOffsetNS = b.OffsetNS
		},
		"previous":   func(_ *probeWindow, event *protocol.Event) { event.Sequence = 9 },
		"late":       func(_ *probeWindow, event *protocol.Event) { event.Sequence = 12 },
		"countergap": func(window *probeWindow, _ *protocol.Event) { window.end.EventCount = 1 },
		"eventgap":   func(window *probeWindow, _ *protocol.Event) { window.end.EventGap = true },
		"gap":        func(window *probeWindow, _ *protocol.Event) { window.end.GapBefore = true },
	} {
		check, x := w, e
		change(&check, &x)
		check.observe(x, p)
		if len(check.byPeer) != 0 {
			t.Errorf("%s escaped attribution guards", name)
		}
	}
	w.observe(e, p)
	e.ObservedAt = start.Add(time.Second)
	e.MonotonicOffsetNS, e.Sequence = int64(time.Second), 10
	p.Outcome, p.At = ingest.ProbeReceived, e.ObservedAt
	w.observe(e, p)
	q := history.Quality{Traffic: &history.IntervalTraffic{Start: a.At, End: b.At}, Probes: &history.ProbeStats{First: a.At, Last: b.At, Method: "disco", Received: 1, TimedOut: 1}}
	if r := w.results(p.Peer, q); r == nil || r.Received != 1 || r.TimedOut != 1 || !r.First.Equal(e.ObservedAt) || !r.Last.Equal(start.Add(20*time.Second)) {
		t.Fatalf("wrong order or counts %+v", r)
	}
	q.Probes.Limited = true
	if w.results(p.Peer, q) != nil {
		t.Fatal("partial hour")
	}
	q.Probes.Limited = false
	q.Traffic = nil
	if w.results(p.Peer, q) != nil {
		t.Fatal("no matching counters")
	}
}
