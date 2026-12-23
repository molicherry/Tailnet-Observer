package lite

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

// ErrEchoTimeout means a locally authorized Echo was sent on the verified
// interface and no matching reply arrived. A plain API deadline is insufficient.
var ErrEchoTimeout = errors.New("sent echo timed out")

// EchoSample is a local preview of an accepted Full measurement, not a
// delivery acknowledgement. It never carries the target or the probe error.
type EchoSample struct {
	Second  bool // only meaningful inside the current explicitly paired session
	At      time.Time
	Outcome string
	RTT     time.Duration
}

// EmbeddedDiagnostics can only name a peer. It cannot specify a URL, IP,
// probe payload, route, transport implementation or remote command.
type EmbeddedDiagnostics struct {
	// Optional, Full only. The caller owns the bounded sink
	// for the entire run and must not close it while sampling.
	EchoSamples chan<- EchoSample
	FullEcho    bool
	PairedEcho  bool
	Ledger      string
	Focus       []string
	DERPAfter   time.Duration
	Ping        func(context.Context, string) (protocol.PathType, time.Duration, error)
}

func (p *EmbeddedDiagnostics) valid(ns protocol.NamespaceBinding, agent string) bool {
	if p == nil {
		return true
	}
	if p.PairedEcho {
		if !p.FullEcho || len(p.Focus) != 2 || p.EchoSamples == nil {
			return false
		}
	} else if p.FullEcho && len(p.Focus) != 1 {
		return false
	}
	return (p.EchoSamples == nil || p.FullEcho) &&
		p.FullEcho == ingest.FullCollector(agent) &&
		p.Ping != nil && p.Ledger != "" && ValidDiagnosticTargets(ns.LocalNodeID, ns.ServerNodeID, p.Focus, p.DERPAfter)
}

// ValidDiagnosticTargets also runs before an invitation can be consumed.
func ValidDiagnosticTargets(self, server string, focus []string, after time.Duration) bool {
	if after < 30*time.Second || after > time.Hour || len(focus) > ingest.ProbeHourlyLimit {
		return false
	}
	for i, id := range focus {
		if !ingest.ValidID(id) || id == server || id == self || slices.Contains(focus[:i], id) {
			return false
		}
	}
	return true
}

type probeTarget struct {
	id, source, reason string
	generation         uint64
}

type probeReading struct {
	probeTarget
	at            time.Time
	attempt, used int
	outcome       string
	path          protocol.PathType
	rtt           time.Duration
}

type diagnostics struct {
	config  EmbeddedDiagnostics
	budget  *sdk.ProbeGovernance
	db      *sql.DB
	scope   [32]byte
	server  string
	clock   protocol.Clock
	acked   time.Time
	tracks  map[string]linkObservation
	workers sync.WaitGroup
	cancel  context.CancelFunc
	session context.Context
	busy    chan struct{}
	results chan probeReading
	notify  func(string)
	next    int
}

func newDiagnostics(ctx context.Context, c *ContinuousConfig, clk protocol.Clock) (*diagnostics, error) {
	if !ingest.CoreCollector(c.AgentID) || c.Diagnostics == nil || !c.Diagnostics.valid(c.Namespace, c.AgentID) || clk == nil {
		return nil, errTarget
	}
	scope := ProbeScope(c.Namespace)
	db, err := openProbeLedger(ctx, c.Diagnostics.Ledger, scope)
	if err != nil {
		return nil, err
	}
	cfg := *c.Diagnostics
	cfg.Focus = slices.Clone(cfg.Focus)
	return &diagnostics{config: cfg, scope: scope, db: db, clock: clk, server: c.Namespace.ServerNodeID, notify: c.Notify,
		busy: make(chan struct{}, probeSlots), results: make(chan probeReading, ingest.ProbeHourlyLimit*ingest.ProbeAttempts),
		budget: sdk.NewProbeGovernance(sdk.ProbeGovernancePolicy{InitialMode: protocol.ProbeModeAdaptive, Clock: clk,
			AdaptiveWindow: time.Hour, AdaptiveMaxProbesPerWindow: ingest.ProbeHourlyLimit, PeerCooldown: probeCooldown})}, nil
}

func (d *diagnostics) close() error {
	d.stopProbes()
	d.workers.Wait()
	if d.db.Close() != nil {
		return errors.New("cannot close diagnostic budget")
	}
	return nil
}

func (d *diagnostics) stopProbes() {
	if d.cancel != nil {
		d.cancel()
		d.cancel, d.session = nil, nil
	}
	d.tracks = nil
}

// Called only on the sampling loop. Never run disk or network work on an
// upstream hook. A request remains subject to both budgets after a reload.
func (d *diagnostics) start(ctx, reservation context.Context, item probeTarget) (bool, error) {
	if ctx.Err() != nil || reservation.Err() != nil || len(d.busy) >= probeSlots || len(d.results) > cap(d.results)-probeSlots*ingest.ProbeAttempts {
		return false, nil
	}
	if !d.budget.CheckProbe(item.id, false).Allowed {
		return false, nil
	}
	begin := d.clock.Now()
	used, err := reserveProbe(reservation, d.db, d.scope, item.id, item.reason, begin)
	if err != nil {
		return false, err
	}
	if elapsed := d.clock.Now().Sub(begin); used == 0 || ctx.Err() != nil || reservation.Err() != nil || elapsed < 0 || elapsed >= time.Second || !d.budget.AllowProbe(item.id, false).Allowed {
		return false, nil
	}
	if d.session == nil {
		d.session, d.cancel = context.WithCancel(ctx)
	}
	session := d.session
	d.busy <- struct{}{}
	d.workers.Go(func() {
		defer func() { <-d.busy }()
		for i := 1; i <= ingest.ProbeAttempts && session.Err() == nil; i++ {
			call, cancel := context.WithTimeout(session, probeTimeout)
			path, rtt, err := d.config.Ping(call, item.id)
			callErr := call.Err()
			cancel()
			ans := probeReading{probeTarget: item, at: d.clock.Now(), attempt: i, used: used, path: protocol.PathTypeUnknown}
			switch {
			case errors.Is(callErr, context.Canceled) || errors.Is(err, context.Canceled):
				ans.outcome = ingest.ProbeCanceled
			case d.config.FullEcho && errors.Is(err, ErrEchoTimeout) && callErr == nil:
				ans.outcome = ingest.ProbeTimeout
			case d.config.FullEcho && (err != nil || callErr != nil || path != protocol.PathTypeUnknown):
				ans.outcome = ingest.ProbeUnavailable
			case errors.Is(callErr, context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
				ans.outcome = ingest.ProbeTimeout
			case err != nil || rtt <= 0 || rtt > probeTimeout || !path.IsCorePath() && path != protocol.PathTypeUnknown:
				ans.outcome = ingest.ProbeUnavailable
			default:
				ans.outcome, ans.path, ans.rtt = ingest.ProbeReceived, path, rtt
			}
			select {
			case d.results <- ans:
			case <-ctx.Done():
				return
			}
			if ans.outcome != ingest.ProbeTimeout || item.reason == ingest.ProbeReasonFocus {
				return
			}
		}
	})
	return true, nil
}

type linkObservation struct {
	at, derpSince time.Time
	generation    uint64
	source        string
	active        bool
	path          protocol.PathType
	delay         *delayHistory
}

// Consistent Disco RTT samples only. Unknown paths, path changes and a
// missing measurement cannot be turned into a latency spike.
type delayHistory struct {
	path        protocol.PathType
	samples     []time.Duration
	consecutive int
}

func (h *delayHistory) add(ans probeReading) {
	if ans.outcome != ingest.ProbeReceived || !ans.path.IsCorePath() {
		h.consecutive = 0
		return
	}
	if h.path != ans.path {
		*h = delayHistory{path: ans.path}
	}
	const baseline = 20
	if len(h.samples) == baseline {
		sorted := slices.Clone(h.samples)
		slices.Sort(sorted)
		p95 := sorted[18]
		if ans.rtt >= 100*time.Millisecond && ans.rtt > 2*p95 {
			h.consecutive++
			return
		}
		h.samples = h.samples[1:]
	}
	h.samples = append(h.samples, ans.rtt)
	h.consecutive = 0
}

func direct(p protocol.PathType) bool {
	return p == protocol.PathTypeDirectIPv4 || p == protocol.PathTypeDirectIPv6
}

// Track only a stable, active generation with a complete path journal.
// A pair of unrelated snapshots or a home relay update is insufficient.
func (d *diagnostics) observe(ctx context.Context, b *protocol.TelemetryBatch, now time.Time) {
	n := &b.Node
	if ctx.Err() != nil || n.Core == nil || n.Core.EventGap || d.acked.IsZero() || now.Before(d.acked) || now.Sub(d.acked) > 90*time.Second {
		d.stopProbes()
		return
	}
	last := d.tracks
	d.tracks = make(map[string]linkObservation, len(n.Core.Peers))
	changes := make(map[string][]protocol.Event)
	for _, e := range b.Events {
		if e.Path != nil {
			changes[e.TargetNodeID] = append(changes[e.TargetNodeID], e)
		}
	}
	var urgent, focus []probeTarget
	for _, peer := range n.Peers {
		id := peer.PeerNodeID
		core, ok := n.Core.Peers[id]
		if !ok || id == d.server || id == n.Binding.NodeID || !ingest.ValidID(id) || peer.Presence.KeyExpired ||
			!peer.Presence.KeyExpiry.IsZero() && !peer.Presence.KeyExpiry.After(now) ||
			peer.Presence.Online != nil && !*peer.Presence.Online {
			continue
		}
		cur := linkObservation{source: n.Core.SourceID, generation: core.Generation, at: now, path: core.Selected, active: peer.Observed && peer.Activity == protocol.ActivityActive}
		old, seen := last[id]
		if seen && old.source == cur.source && old.generation == cur.generation && now.After(old.at) && now.Sub(old.at) <= 2*sampleInterval {
			if cur.active && old.active && cur.path == old.path && len(changes[id]) == 0 {
				cur.delay = old.delay
			}
			if cur.active && old.active && cur.path == protocol.PathTypeDERP {
				ev := changes[id]
				switch {
				case direct(old.path) && len(ev) == 1 && ev[0].Event == protocol.EventPathDegraded && ev[0].Path.Previous == old.path &&
					ev[0].Path.Current == cur.path && !ev[0].ObservedAt.Before(old.at) && !ev[0].ObservedAt.After(now):
					cur.derpSince = ev[0].ObservedAt
				case old.path == cur.path && len(ev) == 0:
					cur.derpSince = old.derpSince
				}
			}
		}
		item := probeTarget{id: id, source: cur.source, generation: cur.generation}
		switch {
		case d.config.FullEcho:
			// A Full focus grant never authorizes anomaly probes, other
			// peers, retries, or a path assertion based on previous data.
			if slices.Contains(d.config.Focus, id) && peer.Presence.Online != nil && *peer.Presence.Online {
				item.reason = ingest.ProbeReasonFocus
				focus = append(focus, item)
			}
		case !cur.derpSince.IsZero() && now.Sub(cur.derpSince) >= d.config.DERPAfter:
			item.reason = ingest.ProbeReasonDERP
			urgent = append(urgent, item)
		case cur.active && cur.delay != nil && cur.delay.path == cur.path && cur.delay.consecutive >= 3:
			item.reason = ingest.ProbeReasonRTT
			urgent = append(urgent, item)
		case slices.Contains(d.config.Focus, id) && peer.Presence.Online != nil && *peer.Presence.Online:
			item.reason = ingest.ProbeReasonFocus
			focus = append(focus, item)
		}
		d.tracks[id] = cur
	}
	if d.config.PairedEcho {
		// Full accepts at most one result per batch, including on older
		// servers. A worker publishes its result before releasing its slot.
		// Do not schedule another until that result has been drained.
		if len(d.busy) != 0 || len(d.results) != 0 {
			return
		}
		if len(focus) == 2 && focus[0].id != d.config.Focus[d.next] {
			focus[0], focus[1] = focus[1], focus[0]
		}
	} else if len(focus) > 0 {
		i := d.next % len(focus)
		focus = append(focus[i:], focus[:i]...)
		d.next = (i + probeSlots) % len(focus)
	}
	if len(urgent)+len(focus) == 0 {
		return
	}
	// Share a single time bound across all reservations, never across the
	// resulting workers. SQLite contention skips this round, not the sample.
	reservation, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	for _, item := range append(urgent, focus...) {
		if len(d.busy) >= probeSlots || reservation.Err() != nil {
			break
		}
		started, err := d.start(ctx, reservation, item)
		if err != nil {
			d.notify("Lite diagnostic budget unavailable. Probes skipped")
			break
		}
		if started {
			cur := d.tracks[item.id]
			cur.derpSince = time.Time{}
			if cur.delay != nil {
				cur.delay.consecutive = 0
			}
			d.tracks[item.id] = cur
			if d.config.PairedEcho {
				d.next = 0
				if item.id == d.config.Focus[0] {
					d.next = 1
				}
				break
			}
		}
	}
}
