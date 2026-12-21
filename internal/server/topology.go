package server

import (
	"context"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// This private projection never carries a grant, join target, session ID,
// counter or reverse annotation. Each direction has its own actual writer.
type networkTopology struct {
	ServerTime time.Time        `json:"server_time"`
	Managed    bool             `json:"managed"`
	Sources    []topologySource `json:"sources"`
}

type topologySource struct {
	CollectorSummary
	Links []topologyLink `json:"links"`
}

type topologyLink struct {
	Target         string                    `json:"target"`
	MachineName    string                    `json:"machine_name,omitempty"`
	ObserverServer bool                      `json:"observer_server,omitempty"`
	Activity       protocol.ActivityState    `json:"activity"`
	Path           protocol.PathType         `json:"path"`
	Confidence     protocol.CausalConfidence `json:"confidence"`
	ObservedAt     *time.Time                `json:"observed_at,omitempty"`
	PathUntil      *time.Time                `json:"path_until,omitempty"`
}

func (a *dashboardAPI) topology(ctx context.Context) (networkTopology, error) {
	if a.public {
		return networkTopology{}, storage.ErrLinkUnavailable
	}
	active := []PrivateConfig{a.cfg}
	if a.cfg.Collectors != nil {
		var err error
		active, _, err = sources(ctx, a.cfg, a.now())
		if err != nil {
			return networkTopology{}, err
		}
	}
	index := make(map[string]int, len(active))
	ids := make([]string, len(active))
	result := networkTopology{Managed: a.cfg.Collectors != nil, Sources: make([]topologySource, len(active))}
	for i, c := range active {
		index[c.AgentID], ids[i] = i, c.AgentID
		result.Sources[i] = topologySource{summarizeCollector(c, a.cfg.AgentID, nil), []topologyLink{}}
	}
	err := a.db.VisitAuthorizedNodes(ctx, a.cfg.Namespace.TailnetID, ids, func(n storage.Node) error {
		i, ok := index[n.AgentID]
		if !ok || n.NodeID != active[i].Namespace.LocalNodeID || n.InstanceID != active[i].Namespace.InstanceID {
			return storage.ErrConflict
		}
		v, err := projectSnapshot([]storage.Node{n}, active[i], a.now().UTC())
		if err != nil {
			return err
		}
		s := &result.Sources[i]
		s.CollectorSummary = summarizeCollector(active[i], a.cfg.AgentID, v.Collector)
		s.Links = make([]topologyLink, len(v.Links))
		for j, l := range v.Links {
			s.Links[j] = topologyLink{Target: l.Target, MachineName: l.MachineName, ObserverServer: l.ObserverServer,
				Activity: l.Activity, Path: l.Path, Confidence: l.Confidence, ObservedAt: l.ObservedAt, PathUntil: l.PathUntil}
		}
		return ctx.Err()
	})
	if err != nil {
		return networkTopology{}, err
	}
	// The grant store is separate from telemetry. Never return an old
	// writer if authorization rotated during the SQLite read.
	if a.cfg.Collectors != nil {
		after, _, err := sources(ctx, a.cfg, a.now())
		if err != nil {
			return networkTopology{}, err
		}
		if len(after) != len(active) {
			return networkTopology{}, storage.ErrConflict
		}
		for i, c := range after {
			if active[i].AgentID != c.AgentID || active[i].Namespace != c.Namespace {
				return networkTopology{}, storage.ErrConflict
			}
		}
	}
	result.ServerTime = a.now().UTC()
	// Re-age all rows at a common instant after the last read.
	for _, source := range result.Sources {
		fresh := source.FreshUntil != nil && result.ServerTime.Before(*source.FreshUntil)
		for i := range source.Links {
			l := &source.Links[i]
			if !fresh {
				l.Activity = protocol.ActivityUnknown
			}
			if !fresh || l.PathUntil == nil || !result.ServerTime.Before(*l.PathUntil) {
				l.Path, l.Confidence = protocol.PathTypeUnknown, protocol.ConfidenceUnknown
				l.ObservedAt, l.PathUntil = nil, nil
			}
		}
	}
	return result, ctx.Err()
}
