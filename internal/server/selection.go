package server

import (
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/diagnostics"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// SelectionView is a cross-source annotation, not a replacement for the
// explicitly requested collector, its visibility, or its private history.
type SelectionView struct {
	Comparable   bool                        `json:"comparable"`
	Outcome      protocol.ArbitrationOutcome `json:"outcome,omitempty"`
	Preferred    string                      `json:"preferred,omitempty"`
	Observations []PathObservation           `json:"observations"`
}

type PathObservation struct {
	Agent      string             `json:"agent"`
	Mode       protocol.AgentMode `json:"mode"`
	Path       protocol.PathType  `json:"path"`
	RelayName  string             `json:"relay_name,omitempty"`
	ObservedAt *time.Time         `json:"observed_at"`
	PathUntil  *time.Time         `json:"path_until"`
}

type edge struct{ source, peer string }
type pathEvidence struct {
	link    dashboardLink
	binding diagnostics.Binding
}

func recordEvidence(out map[edge][]pathEvidence, nodes []storage.Node, v dashboardView, c PrivateConfig) {
	for _, n := range nodes {
		if n.AgentID != c.AgentID || n.InstanceID != c.Namespace.InstanceID || n.NodeID != c.Namespace.LocalNodeID ||
			n.SessionID == "" || n.Snapshot == nil || n.Snapshot.Binding.TailnetID != c.Namespace.TailnetID {
			continue
		}
		core := n.Snapshot.CoreRef
		if n.Snapshot.Core != nil {
			core = n.Snapshot.Core.SourceID
		}
		for _, l := range v.Links {
			key := edge{n.NodeID, l.Target}
			b := diagnostics.Binding{Direction: diagnostics.Direction{Tailnet: c.Namespace.TailnetID, Node: n.NodeID, Core: core, Peer: l.Target},
				Session: diagnostics.Session{Agent: n.AgentID, Instance: n.InstanceID, ID: n.SessionID}, Mode: n.Snapshot.AgentMode}
			out[key] = append(out[key], pathEvidence{link: l, binding: b})
		}
	}
}

// Prefer the selected writer only for comparable observations. Otherwise
// show the freshest independent view, with a stable tie break by writer ID.
func reverseLink(candidates []pathEvidence, now time.Time) dashboardLink {
	s := selectEvidence(candidates, now)
	best := candidates[0]
	for _, candidate := range candidates {
		if s != nil && s.Preferred == candidate.binding.Agent {
			best = candidate
			break
		}
		if preferReverse(candidate, best) {
			best = candidate
		}
	}
	best.link.Selection = s
	return best.link
}

func preferReverse(a, b pathEvidence) bool {
	next, current := a.link, b.link
	if (next.ObservedAt != nil) != (current.ObservedAt != nil) {
		return next.ObservedAt != nil
	}
	if next.ObservedAt != nil && !next.ObservedAt.Equal(*current.ObservedAt) {
		return next.ObservedAt.After(*current.ObservedAt)
	}
	if (next.Activity == protocol.ActivityUnknown) != (current.Activity == protocol.ActivityUnknown) {
		return next.Activity != protocol.ActivityUnknown
	}
	return a.binding.Agent < b.binding.Agent
}

func selectEvidence(e []pathEvidence, now time.Time) *SelectionView {
	if len(e) < 2 {
		return nil
	}
	w := diagnostics.Window{Direction: e[0].binding.Direction, Start: now.Add(-2 * liteInterval), End: now, Authorized: make(map[diagnostics.Session]protocol.AgentMode)}
	s := &SelectionView{Comparable: ingest.ValidCoreID(w.Core)}
	var readings []diagnostics.Reading
	for _, entry := range e {
		b, l := entry.binding, entry.link
		if b.Direction != w.Direction {
			s.Comparable = false
		}
		s.Observations = append(s.Observations, PathObservation{Agent: b.Agent, Mode: b.Mode, Path: l.Path, RelayName: l.RelayName, ObservedAt: l.ObservedAt, PathUntil: l.PathUntil})
		if l.ObservedAt == nil || l.PathUntil == nil || !now.Before(*l.PathUntil) {
			continue
		}
		w.Authorized[b.Session] = b.Mode
		readings = append(readings, diagnostics.Reading{Binding: b, Sample: protocol.CollectorSample{
			AgentID: b.Agent, Mode: b.Mode, Source: l.Source, PathType: l.Path, ObservedAt: *l.ObservedAt,
			Freshness: protocol.FreshnessFresh, Confidence: l.Confidence, Comparable: true, ValidWindow: true}})
	}
	if s.Comparable {
		result := w.SelectPath(readings)
		if result.Primary != nil {
			s.Outcome = result.Outcome
			s.Preferred = result.Primary.AgentID
		}
	}
	return s
}
