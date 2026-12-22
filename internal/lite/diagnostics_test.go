package lite

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestProbeEventsMixedBatchAndHistory(t *testing.T) {
	for _, lag := range []time.Duration{0, 5 * time.Millisecond, 50 * time.Millisecond} {
		t.Run(lag.String(), func(t *testing.T) { checkMixedBatchAndHistory(t, lag) })
	}
}

func checkMixedBatchAndHistory(t *testing.T, lag time.Duration) {
	t.Helper()
	ctx := t.Context()
	c, f, clk := probeFixture(t)
	d := openTestDiagnostics(t, c, clk)
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "monitor.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	s, q := newSampler(), testOutbox(t, c)
	s.probes = d
	s.start = s.start.Add(-time.Minute)
	sample := func() *protocol.TelemetryBatch {
		t.Helper()
		if err := s.sample(ctx, q, &c); err != nil {
			t.Fatal(err)
		}
		row, b, err := q.first(ctx, time.Now())
		if err != nil || b == nil || !ingest.ValidBatch(b) {
			t.Fatal("missing adaptive outbox batch", err)
		}
		if err := q.acknowledge(ctx, row); err != nil {
			t.Fatal(err)
		}
		b.SentAt = time.Now().UTC()
		return b
	}
	first := sample()
	if first.Node.ProbeMode != protocol.ProbeModeAdaptive || !first.Node.Capabilities.CanRunActiveRTTProbe {
		t.Fatal("mode not advertised")
	}
	if err := db.Register(ctx, c.AgentID, c.Namespace.InstanceID, first.Node.Binding); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Ingest(ctx, first); err != nil {
		t.Fatal(err)
	}
	// The adapter projected the change before the sampler built the batch.
	// Model a scheduling delay without sleeping or changing the event order.
	now := time.Now().Add(-lag)
	f.AgeMeasuredAt = now
	peer := f.Peers["other"]
	peer.Selected = protocol.PathTypeDERP
	f.Peers["other"] = peer
	f.Cursor = 1
	f.Events = []full.Change{{Peer: "other", Previous: protocol.PathTypePeerRelay, Current: protocol.PathTypeDERP, At: now.Add(-time.Millisecond).UTC(), AgeNS: int64(time.Millisecond), Sequence: 1}}
	target := probeTarget{id: "other", source: f.Source, reason: ingest.ProbeReasonDERP, generation: 1}
	d.results <- probeReading{probeTarget: target, at: now.Add(-2 * time.Millisecond), attempt: 1, used: 1, outcome: ingest.ProbeTimeout, path: protocol.PathTypeUnknown}
	d.results <- probeReading{probeTarget: target, at: now, attempt: 2, used: 1, outcome: ingest.ProbeReceived, path: protocol.PathTypeDERP, rtt: 12500 * time.Microsecond}
	b := sample()
	if len(b.Events) != 3 || b.Events[1].Event == protocol.EventProbeCompleted || b.Events[0].RTTMs != nil ||
		b.Events[2].RTTMs == nil || *b.Events[2].RTTMs != 12.5 || b.IdempotencyKey.Sequence != 4 {
		t.Fatal("unsafe event merge", len(b.Events), b.IdempotencyKey.Sequence)
	}
	for i := 1; i < len(b.Events); i++ {
		if delta := b.Events[i].MonotonicOffsetNS - b.Events[i-1].MonotonicOffsetNS; delta != int64(time.Millisecond) {
			t.Fatalf("monotonic gap before event %d = %d ns, want 1 ms", i, delta)
		}
	}
	for _, change := range []func(*protocol.Event){
		func(e *protocol.Event) { e.Attributes["remote"] = "synthetic" },
		func(e *protocol.Event) { e.Attributes["method"] = "http" },
		func(e *protocol.Event) { e.Attributes["path"] = "unchecked" },
		func(e *protocol.Event) { e.Attributes["attempt"] = "4" },
		func(e *protocol.Event) { e.Attributes["hourly_session"] = "13" },
		func(e *protocol.Event) { e.Attributes["outcome"] = ingest.ProbeTimeout },
		func(e *protocol.Event) { e.RTTMs = new(float64) },
		func(e *protocol.Event) { e.Path = b.Events[1].Path },
		func(e *protocol.Event) { e.Source = protocol.SourceObserved },
		func(e *protocol.Event) { e.Message = "synthetic" },
	} {
		bad := *b
		bad.Events = append([]protocol.Event(nil), b.Events...)
		bad.Events[2].Attributes = maps.Clone(b.Events[2].Attributes)
		change(&bad.Events[2])
		if ingest.ValidBatch(&bad) {
			t.Fatal("invalid probe accepted")
		}
	}
	passive := *b
	passive.Node.ProbeMode = protocol.ProbeModePassive
	if ingest.ValidBatch(&passive) {
		t.Fatal("passive report with probes")
	}
	ack, err := db.Ingest(ctx, b)
	if err != nil || ack.AcceptedCount != 3 {
		t.Fatal("ingest", err, ack.AcceptedCount)
	}
	ack, err = db.Ingest(ctx, b)
	if err != nil || ack.DuplicateCount != 3 {
		t.Fatal("duplicate", err)
	}
	end := time.Now().UTC().Add(time.Second)
	report, err := db.LinkHistory(ctx, c.Namespace, c.AgentID, "other", end)
	if err != nil || len(report.Probes) != 2 || report.Traffic == nil || len(report.Traffic.Events) != 1 || report.Traffic.EventGaps != 0 {
		t.Fatal("mixed history", err, len(report.Probes), report.Traffic)
	}
	if report.Probes[0].RTTMs != nil || report.Probes[1].RTTMs == nil || *report.Probes[1].RTTMs != 12.5 {
		t.Fatal("history guessed delay")
	}
	raw, err := json.Marshal(report.Probes)
	if err != nil || !json.Valid(raw) {
		t.Fatal(err)
	}
	if _, err := db.LinkHistory(ctx, c.Namespace, c.AgentID, "absent", end); !errors.Is(err, storage.ErrLinkUnavailable) {
		t.Fatal("invisible history")
	}
}

// UTC can have coarser resolution than the process clock. Only a genuine
// tie may be resolved with monotonic time. Conflicting evidence must not
// affect either the journal or the local latency baseline.
func TestProbeProjectionOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		wallAge time.Duration
		keep    bool
	}{
		{"equal-utc", 2 * time.Millisecond, true},
		{"opposite-order", 3 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cfg, f, clk := probeFixture(t)
			var missed int
			cfg.Notify = func(string) { missed++ }
			d := openTestDiagnostics(t, cfg, clk)
			d.tracks = map[string]linkObservation{"other": {source: f.Source, generation: 1}}
			s, q := newSampler(), testOutbox(t, cfg)
			s.start = s.start.Add(-time.Minute)
			node, err := cfg.Collect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			captured := time.Now()
			batch := func() *protocol.TelemetryBatch {
				t.Helper()
				b := s.batch(q, node, captured)
				b.Node.LatestDiagnostic.OfflineCacheStatus = protocol.OfflineCacheEmpty
				if err := s.core.AttachAt(b, *f, captured); err != nil {
					t.Fatal(err)
				}
				return b
			}
			batch()
			f.Cursor, f.AgeMeasuredAt = 1, captured
			f.Events = []full.Change{{Peer: "other", Previous: protocol.PathTypeDERP, Current: protocol.PathTypePeerRelay,
				At: captured.Add(-tc.wallAge).UTC(), AgeNS: int64(2*time.Millisecond - time.Nanosecond), Sequence: 1}}
			b := batch()
			if len(b.Events) != 1 {
				t.Fatal("missing core change")
			}
			d.results <- probeReading{probeTarget: probeTarget{id: "other", source: f.Source, reason: ingest.ProbeReasonFocus, generation: 1},
				at: captured.Add(-2 * time.Millisecond), attempt: 1, used: 1, outcome: ingest.ProbeReceived, path: protocol.PathTypeDERP, rtt: time.Millisecond}
			d.attach(b, captured)
			if !ingest.ValidBatch(b) {
				t.Fatal("invalid merged batch")
			}
			h := d.tracks["other"].delay
			if tc.keep {
				if len(b.Events) != 2 || b.Events[0].Event != protocol.EventProbeCompleted || b.Events[1].Path == nil ||
					b.Events[1].MonotonicOffsetNS-b.Events[0].MonotonicOffsetNS != 1 || h == nil || len(h.samples) != 1 || missed != 0 {
					t.Fatal("lost an ordered probe at the same UTC timestamp")
				}
			} else if len(b.Events) != 1 || b.Events[0].Path == nil || b.IdempotencyKey.Sequence != 2 || h != nil || missed != 1 {
				t.Fatal("inconsistent probe affected the journal or baseline")
			}
		})
	}
}

func probeFixture(t *testing.T) (ContinuousConfig, *full.Frame, *protocol.FakeClock) {
	t.Helper()
	c, f := coreFixture(t, true)
	c.AgentID, c.Namespace = ingest.IdentityForMode(c.Namespace, "sender", sha256.Sum256([]byte(c.Token.Value())), protocol.AgentModeEmbedded)
	f.Revision, f.Dials = ingest.EmbeddedRevision, &full.DialCounts{Total: 4}
	c.Diagnostics = &EmbeddedDiagnostics{Ledger: filepath.Join(t.TempDir(), "probe.sqlite"), DERPAfter: 30 * time.Second,
		Ping: func(context.Context, string) (protocol.PathType, time.Duration, error) {
			return protocol.PathTypeDERP, 80 * time.Millisecond, nil
		}}
	return c, f, protocol.NewFakeClock(time.Now().UTC().Add(-time.Minute))
}

func openTestDiagnostics(t *testing.T, c ContinuousConfig, clk protocol.Clock) *diagnostics {
	t.Helper()
	d, err := newDiagnostics(t.Context(), &c, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.close(); err != nil {
			t.Error(err)
		}
	})
	return d
}

func TestProbeBudgetOnConcurrentReload(t *testing.T) {
	ctx := t.Context()
	cfg, _, clk := probeFixture(t)
	a, b := openTestDiagnostics(t, cfg, clk), openTestDiagnostics(t, cfg, clk)
	owner := []*diagnostics{a, b}
	var wg sync.WaitGroup
	var wins atomic.Int32
	for i := range 18 {
		wg.Go(func() {
			n, err := reserveProbe(ctx, owner[i%2].db, a.scope, fmt.Sprintf("peer-%d", i), ingest.ProbeReasonFocus, clk.Now())
			if err != nil {
				t.Error(err)
			}
			if n > 0 {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 2 {
		t.Fatal("exceeded slots", wins.Load())
	}
	clk.Advance(probeLease)
	reserve := func(d *diagnostics, peer string, want int) {
		t.Helper()
		n, err := reserveProbe(ctx, d.db, d.scope, peer, ingest.ProbeReasonDERP, clk.Now())
		if err != nil || n != want {
			t.Fatalf("reservation %d want %d err %v", n, want, err)
		}
	}
	reserve(a, "new-peer", 3)
	clk.Advance(probeCooldown - time.Nanosecond)
	reserve(b, "new-peer", 0)
	clk.Advance(time.Nanosecond)
	reserve(b, "new-peer", 4)
	for i := 5; i <= ingest.ProbeHourlyLimit; i++ {
		clk.Advance(probeLease)
		reserve(a, fmt.Sprintf("other-%d", i), i)
	}
	clk.Advance(time.Minute)
	cfg.Namespace.InstanceID = "changed"
	reload := openTestDiagnostics(t, cfg, clk)
	reserve(reload, "new-target", 0)
	clk.Advance(time.Hour)
	reserve(reload, "new-target", 1)
	clk.Advance(-time.Minute)
	reserve(a, "clock-regressed", 0)
	wrong := cfg
	wrong.Namespace.TailnetID = "changed"
	if handle, err := newDiagnostics(ctx, &wrong, clk); handle != nil || err == nil {
		t.Fatal("mismatched scope accepted")
	}
}

func TestProbeDeniedReservationDoesNotDelayReload(t *testing.T) {
	c, _, clk := probeFixture(t)
	d := openTestDiagnostics(t, c, clk)
	ctx := t.Context()
	item := probeTarget{id: "other", source: "same", generation: 1, reason: ingest.ProbeReasonFocus}
	if ok, err := d.start(ctx, ctx, item); !ok || err != nil {
		t.Fatal("initial session")
	}
	d.workers.Wait()
	clk.Advance(probeCooldown - time.Second)
	reload := openTestDiagnostics(t, c, clk)
	if ok, err := reload.start(ctx, ctx, item); ok || err != nil {
		t.Fatal("reload bypassed existing cooldown")
	}
	clk.Advance(time.Second)
	if ok, err := reload.start(ctx, ctx, item); !ok || err != nil {
		t.Fatal("a denied reservation started another cooldown")
	}
	reload.workers.Wait()
	if len(reload.results) != 1 || (<-reload.results).used != 2 {
		t.Fatal("wrong durable budget")
	}
}

func probeSnapshot(path protocol.PathType) protocol.TelemetryBatch {
	up := true
	return protocol.TelemetryBatch{Node: protocol.NodeSnapshot{Binding: protocol.TailnetBinding{NodeID: "sender"},
		Core:  &protocol.CoreSnapshot{SourceID: "same", Peers: map[string]protocol.CorePeer{"other": {Selected: path, Generation: 1}}},
		Peers: []protocol.PeerLinkSample{{PeerNodeID: "other", Activity: protocol.ActivityActive, Observed: true, PathType: path, Presence: protocol.NodePresence{Online: &up}}}}}
}

func TestProbeBusyLedgerSkipsRound(t *testing.T) {
	c, _, clk := probeFixture(t)
	ctx := t.Context()
	b := probeSnapshot(protocol.PathTypeDERP)
	peer := b.Node.Peers[0]
	for i := 0; i < ingest.ProbeHourlyLimit; i++ {
		peer.PeerNodeID = fmt.Sprintf("peer-%d", i)
		b.Node.Peers = append(b.Node.Peers, peer)
		b.Node.Core.Peers[peer.PeerNodeID] = b.Node.Core.Peers["other"]
		c.Diagnostics.Focus = append(c.Diagnostics.Focus, peer.PeerNodeID)
	}
	var notices int
	c.Notify = func(string) { notices++ }
	d := openTestDiagnostics(t, c, clk)
	owner := openTestDiagnostics(t, c, clk)
	tx, err := owner.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.delivered(deliveryResult{private: true})
	d.observe(ctx, &b, clk.Now())
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	d.workers.Wait()
	if notices != 1 || len(d.results) != 0 {
		t.Fatal("ledger contention must abort the entire round", notices)
	}
	clk.Advance(sampleInterval)
	d.observe(ctx, &b, clk.Now())
	d.workers.Wait()
	if notices != 1 || len(d.results) != probeSlots {
		t.Fatal("healthy ledger did not resume within its budget")
	}
}

func TestProbeAuthorizationLossStopsRetries(t *testing.T) {
	c, _, clk := probeFixture(t)
	c.Diagnostics.Focus = []string{"other"}
	started := make(chan struct{})
	c.Diagnostics.Ping = func(ctx context.Context, _ string) (protocol.PathType, time.Duration, error) {
		close(started)
		<-ctx.Done()
		return "", 0, ctx.Err()
	}
	d := openTestDiagnostics(t, c, clk)
	b := probeSnapshot(protocol.PathTypeDERP)
	d.delivered(deliveryResult{private: true})
	d.observe(t.Context(), &b, clk.Now())
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("focus measurement never reached adapter")
	}
	d.delivered(deliveryResult{err: errors.New("denied")})
	d.workers.Wait()
	if len(d.results) != 1 || (<-d.results).outcome != ingest.ProbeCanceled || d.session != nil || d.tracks != nil {
		t.Fatal("in-flight probe outlived private authorization")
	}
}

func TestProbeIdleBreaksRTTEvidence(t *testing.T) {
	c, _, clk := probeFixture(t)
	d := openTestDiagnostics(t, c, clk)
	b := probeSnapshot(protocol.PathTypeDirectIPv4)
	d.delivered(deliveryResult{private: true})
	d.observe(t.Context(), &b, clk.Now())
	prev := d.tracks["other"]
	prev.delay = &delayHistory{path: prev.path, consecutive: 3}
	d.tracks["other"] = prev
	for _, state := range []protocol.ActivityState{protocol.ActivityIdle, protocol.ActivityActive} {
		b.Node.Peers[0].Activity = state
		clk.Advance(sampleInterval)
		d.observe(t.Context(), &b, clk.Now())
	}
	d.workers.Wait()
	if d.tracks["other"].delay != nil || len(d.results) > 0 {
		t.Fatal("RTT anomaly persisted across idle samples")
	}
}

func TestAdaptiveOnlyAfterObservedDegradation(t *testing.T) {
	for _, scenario := range []string{"degraded", "no-private-ack", "first-derp", "idle", "no-event", "changed-generation", "clock-gap", "event-gap", "expired", "denied"} {
		t.Run(scenario, func(t *testing.T) {
			cfg, _, clk := probeFixture(t)
			var calls atomic.Int32
			cfg.Diagnostics.Ping = func(ctx context.Context, peer string) (protocol.PathType, time.Duration, error) {
				if end, ok := ctx.Deadline(); peer != "other" || !ok || time.Until(end) > probeTimeout {
					t.Error("wrong probe")
				}
				if calls.Add(1) == 1 {
					return "", 0, context.DeadlineExceeded
				}
				return protocol.PathTypeDERP, 99 * time.Millisecond, nil
			}
			d := openTestDiagnostics(t, cfg, clk)
			ctx := t.Context()
			if scenario != "no-private-ack" {
				d.delivered(deliveryResult{private: true})
			}
			first := probeSnapshot(protocol.PathTypeDirectIPv4)
			if scenario != "first-derp" {
				d.observe(ctx, &first, clk.Now())
			}
			clk.Advance(15 * time.Second)
			b := probeSnapshot(protocol.PathTypeDERP)
			if scenario != "no-event" {
				b.Events = []protocol.Event{{Event: protocol.EventPathDegraded, TargetNodeID: "other", ObservedAt: clk.Now(), Path: &protocol.PathTransition{Previous: protocol.PathTypeDirectIPv4, Current: protocol.PathTypeDERP}}}
			}
			d.observe(ctx, &b, clk.Now())
			b.Events = nil
			clk.Advance(29 * time.Second)
			d.observe(ctx, &b, clk.Now())
			d.workers.Wait()
			if calls.Load() != 0 {
				t.Fatal("early or periodic ping")
			}
			clk.Advance(time.Second)
			switch scenario {
			case "idle":
				b.Node.Peers[0].Activity = protocol.ActivityIdle
			case "event-gap":
				b.Node.Core.EventGap = true
			case "changed-generation":
				b.Node.Core.Peers["other"] = protocol.CorePeer{Generation: 2, Selected: protocol.PathTypeDERP}
			case "expired":
				b.Node.Peers[0].Presence.KeyExpired = true
			case "denied":
				d.delivered(deliveryResult{err: errors.New("denied")})
			case "clock-gap":
				clk.Advance(2 * sampleInterval)
				d.delivered(deliveryResult{private: true})
			}
			d.observe(ctx, &b, clk.Now())
			d.workers.Wait()
			if scenario != "degraded" {
				if calls.Load() != 0 {
					t.Fatal("should not trigger")
				}
				return
			}
			if calls.Load() != 2 || len(d.results) != 2 {
				t.Fatal("expected timeout and recovery", calls.Load())
			}
			firstResult, secondResult := <-d.results, <-d.results
			if firstResult.rtt != 0 || firstResult.outcome != ingest.ProbeTimeout || firstResult.path != protocol.PathTypeUnknown || secondResult.rtt != 99*time.Millisecond || secondResult.reason != ingest.ProbeReasonDERP {
				t.Fatal("bad active results")
			}
			for range 15 {
				clk.Advance(sampleInterval)
				d.delivered(deliveryResult{private: true})
				d.observe(ctx, &b, clk.Now())
			}
			d.workers.Wait()
			if calls.Load() != 2 {
				t.Fatal("converted a single transition to periodic ping")
			}
		})
	}
}

func TestProbeFocusCancellationAndRTTThreshold(t *testing.T) {
	cfg, _, clk := probeFixture(t)
	cfg.Diagnostics.Focus = []string{"other"}
	started := make(chan struct{})
	var calls atomic.Int32
	cfg.Diagnostics.Ping = func(ctx context.Context, _ string) (protocol.PathType, time.Duration, error) {
		calls.Add(1)
		close(started)
		<-ctx.Done()
		return "", 0, ctx.Err()
	}
	d := openTestDiagnostics(t, cfg, clk)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := probeSnapshot(protocol.PathTypeDERP)
	d.observe(ctx, &b, clk.Now())
	if len(d.busy) != 0 {
		t.Fatal("pre-approval probe")
	}
	d.delivered(deliveryResult{private: true})
	d.observe(ctx, &b, clk.Now())
	select {
	case <-started:
	case <-time.After(time.Second * 2):
		t.Fatal("no explicit focus probe")
	}
	cancel()
	d.workers.Wait()
	if len(d.busy) != 0 || calls.Load() != 1 {
		t.Fatal("probe cancellation")
	}
	h := new(delayHistory)
	ans := probeReading{outcome: ingest.ProbeReceived, path: protocol.PathTypeDERP, rtt: 50 * time.Millisecond}
	for range 20 {
		h.add(ans)
	}
	ans.rtt = 100 * time.Millisecond
	h.add(ans)
	if h.consecutive != 0 {
		t.Fatal("threshold must exceed twice the baseline")
	}
	ans.rtt = 150 * time.Millisecond
	for range 3 {
		h.add(ans)
	}
	if h.consecutive != 3 {
		t.Fatal("three comparable spikes not recognized")
	}
	h.add(probeReading{outcome: ingest.ProbeTimeout})
	if h.consecutive != 0 {
		t.Fatal("timeout filled missing RTT")
	}
	ans.path = protocol.PathTypeDirectIPv6
	h.add(ans)
	if h.consecutive != 0 || len(h.samples) != 1 {
		t.Fatal("different path reused RTT")
	}
}
