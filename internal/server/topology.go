package server

import (
	"context"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// This private projection never carries a grant, join target, session ID,
// raw counter or reverse annotation. Each direction has its own actual writer.
type networkTopology struct {
	ReceiverMode string           `json:"receiver_mode"`
	ServerTime   time.Time        `json:"server_time"`
	Managed      bool             `json:"managed"`
	Sources      []topologySource `json:"sources"`
}

type topologySource struct {
	CollectorSummary
	Presence *dashboardPresence      `json:"presence,omitempty"`
	Links    []topologyLink          `json:"links"`
	Events   *storage.RecentActivity `json:"events,omitempty"`
	Usage    []trafficGroup          `json:"usage,omitempty"`
	Reports  *reportVolume           `json:"reports,omitempty"`
}

type topologyLink struct {
	Presence       *dashboardPresence        `json:"presence,omitempty"`
	Target         string                    `json:"target"`
	MachineName    string                    `json:"machine_name,omitempty"`
	ObserverServer bool                      `json:"observer_server,omitempty"`
	Purpose        string                    `json:"traffic_purpose"`
	Activity       protocol.ActivityState    `json:"activity"`
	Path           protocol.PathType         `json:"path"`
	RelayName      string                    `json:"relay_name,omitempty"`
	Confidence     protocol.CausalConfidence `json:"confidence"`
	ObservedAt     *time.Time                `json:"observed_at,omitempty"`
	PathUntil      *time.Time                `json:"path_until,omitempty"`
	Quality        *history.Quality          `json:"quality,omitempty"`
}

func topologyPresence(p dashboardPresence) *dashboardPresence {
	p.MachineName = ""
	if p.Online == nil && !p.KeyExpired && p.KeyExpiry.IsZero() {
		return nil
	}
	return &p
}

func (a *dashboardAPI) topology(ctx context.Context) (networkTopology, error) {
	return a.networkView(ctx, false)
}

func (a *dashboardAPI) networkView(ctx context.Context, events bool) (networkTopology, error) {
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
	result := networkTopology{ReceiverMode: a.cfg.receiverMode(), Managed: a.cfg.Collectors != nil, Sources: make([]topologySource, len(active))}
	for i, c := range active {
		index[c.AgentID], ids[i] = i, c.AgentID
		result.Sources[i] = topologySource{CollectorSummary: summarizeCollector(c, a.cfg.AgentID, nil), Links: []topologyLink{}}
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
		if v.Collector != nil {
			s.Presence = topologyPresence(v.Collector.dashboardPresence)
		}
		s.Links = make([]topologyLink, len(v.Links))
		for j, l := range v.Links {
			s.Links[j] = topologyLink{Target: l.Target, MachineName: l.MachineName, ObserverServer: l.ObserverServer,
				Presence: topologyPresence(l.dashboardPresence), Purpose: l.Purpose,
				Activity: l.Activity, Path: l.Path, RelayName: l.RelayName, Confidence: l.Confidence, ObservedAt: l.ObservedAt, PathUntil: l.PathUntil}
		}
		return ctx.Err()
	})
	if err != nil {
		return networkTopology{}, err
	}
	now := a.now().UTC()
	for i := range result.Sources {
		source := &result.Sources[i]
		if events {
			if source.Registered && source.SampledAt != nil {
				ns := active[i].Namespace
				peers := make([]string, 0, len(source.Links))
				for _, l := range source.Links {
					if l.Purpose == "business" && l.Target != ns.ServerNodeID && l.Target != ns.LocalNodeID {
						peers = append(peers, l.Target)
					}
				}
				source.Events, err = a.db.ActivityForVisiblePeers(ctx, ns, source.AgentID, peers, *source.SampledAt, now)
				if err != nil {
					return networkTopology{}, err
				}
			}
			// This view does not need the extra counters and percentile queries.
			continue
		}
		if source.SampledAt == nil || source.FreshUntil == nil || !now.Before(*source.FreshUntil) || len(source.Links) == 0 {
			continue
		}
		quality, err := a.db.RecentQuality(ctx, active[i].Namespace, source.AgentID, *source.SampledAt, now)
		if err != nil {
			return networkTopology{}, err
		}
		for j := range source.Links {
			l := &source.Links[j]
			if q, ok := quality[l.Target]; ok {
				l.Quality = &q
			}
		}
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
	for j := range result.Sources {
		source := &result.Sources[j]
		fresh := source.FreshUntil != nil && result.ServerTime.Before(*source.FreshUntil)
		if !fresh {
			source.Presence = nil
		}
		for i := range source.Links {
			l := &source.Links[i]
			if !fresh {
				l.Presence = nil
				l.Activity = protocol.ActivityUnknown
				l.Quality = nil
			}
			if !fresh || l.PathUntil == nil || !result.ServerTime.Before(*l.PathUntil) {
				l.Path, l.Confidence = protocol.PathTypeUnknown, protocol.ConfidenceUnknown
				l.RelayName = ""
				l.ObservedAt, l.PathUntil = nil, nil
			}
		}
		if !events {
			if !source.Local {
				source.Reports = a.cfg.reports.volume(source.AgentID, result.ServerTime)
			}
			source.Usage = groupTraffic(source.Links)
		}
	}
	return result, ctx.Err()
}
