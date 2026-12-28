package storage

import (
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// The hour query includes older frames and may include a later batch that
// reported a delayed event. Neither can be charged to the selected pair.
type probeWindow struct {
	ns         protocol.NamespaceBinding
	agent      string
	start, end history.Sample
	byPeer     map[string]*history.IntervalProbes
}

func (w *probeWindow) observe(e protocol.Event, p ingest.ProbeFields) {
	a, b := w.start, w.end
	if (p.Outcome != ingest.ProbeReceived && p.Outcome != ingest.ProbeTimeout) ||
		a.EventGap || b.EventGap || b.GapBefore || a.Session == "" || a.Session != b.Session || a.Boot == "" || a.Boot != b.Boot ||
		a.CoreSource == "" || a.CoreSource != b.CoreSource || b.EventCount < 1 || a.Sequence < 1 || b.Sequence-b.EventCount != a.Sequence ||
		e.AgentID != w.agent || e.InstanceID != w.ns.InstanceID || e.TailnetID != w.ns.TailnetID || e.SourceNodeID != w.ns.LocalNodeID ||
		p.Peer == "" || e.TargetNodeID != p.Peer || p.Peer == w.ns.LocalNodeID || p.Peer == w.ns.ServerNodeID ||
		e.SessionID != b.Session || e.CounterSourceID != b.CoreSource || e.Sequence <= uint64(a.Sequence) || e.Sequence > uint64(b.Sequence) ||
		!e.ObservedAt.After(a.At) || e.ObservedAt.After(b.At) || e.MonotonicOffsetNS <= a.OffsetNS || e.MonotonicOffsetNS > b.OffsetNS {
		return
	}
	before, err := protocol.SessionDuration(a.OffsetNS, e.MonotonicOffsetNS)
	if err != nil || (before-e.ObservedAt.Sub(a.At)).Abs() > time.Second ||
		(time.Duration(b.OffsetNS-e.MonotonicOffsetNS)-b.At.Sub(e.ObservedAt)).Abs() > time.Second {
		return
	}
	if w.byPeer == nil {
		w.byPeer = make(map[string]*history.IntervalProbes)
	}
	r := w.byPeer[p.Peer]
	if r == nil {
		r = &history.IntervalProbes{Method: p.Method, First: e.ObservedAt, Last: e.ObservedAt}
		w.byPeer[p.Peer] = r
	}
	if e.ObservedAt.Before(r.First) {
		r.First = e.ObservedAt
	}
	if e.ObservedAt.After(r.Last) {
		r.Last = e.ObservedAt
	}
	if p.Outcome == ingest.ProbeReceived {
		r.Received++
	} else {
		r.TimedOut++
	}
}

// LatestTraffic must first establish a continuous counter generation for
// this particular direction. A truncated hour cannot prove completeness.
func (w *probeWindow) results(peer string, q history.Quality) *history.IntervalProbes {
	r, t, p := w.byPeer[peer], q.Traffic, q.Probes
	if r == nil || t == nil || p == nil || p.Limited || r.Method != p.Method ||
		!t.Start.Equal(w.start.At) || !t.End.Equal(w.end.At) || r.First.Before(p.First) || r.Last.After(p.Last) ||
		r.Received > p.Received || r.TimedOut > p.TimedOut ||
		!(ingest.FullCollector(w.agent) && r.Method == "icmp" || ingest.EmbeddedCollector(w.agent) && r.Method == "disco") {
		return nil
	}
	return r
}
