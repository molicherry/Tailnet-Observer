package server

import (
	"context"
	"errors"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/diagnostics"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// The Web projection is an allowlist. In particular, new protocol fields,
// diagnostic bodies and machine bindings are never serialized implicitly.
type dashboardView struct {
	Correlations *diagnostics.Correlations `json:"correlations,omitempty"`
	Overview     *networkTopology          `json:"overview,omitempty"`
	ServerTime   time.Time                 `json:"server_time"`
	Collector    *dashboardCollector       `json:"collector"`
	Links        []dashboardLink           `json:"links"`
	Roster       *CollectorRoster          `json:"roster,omitempty"`
	Diagnostics  diagnostics.Report        `json:"diagnostics"`
}

func (v dashboardView) diagnose() diagnostics.Report {
	var s diagnostics.Snapshot
	if c := v.Collector; c != nil {
		s.Source = diagnostics.Presence{Node: c.NodeID, Expired: c.KeyExpired}
		s.Captured, s.Received, s.FreshUntil, s.ReportingUntil = c.SampledAt, c.ReceivedAt, c.FreshUntil, c.ReportingUntil
		for _, l := range v.Links {
			s.Peers = append(s.Peers, diagnostics.Presence{Node: l.Target, Expired: l.KeyExpired, Monitor: l.ObserverServer || l.Purpose == "mixed"})
		}
	}
	return diagnostics.Evaluate(s, v.ServerTime)
}

type dashboardCollector struct {
	clock    *receiptEstimate
	queue    *protocol.QueueHealth
	eventGap bool
	dashboardPresence
	clockWarning   bool
	clientVersion  string                      // projected explicitly only for the administrator
	Underlay       *dialSummary                `json:"underlay,omitempty"`
	Mode           protocol.AgentMode          `json:"mode"`
	ProbeMode      protocol.ProbeMode          `json:"probe_mode,omitempty"`
	SampleSeconds  int                         `json:"sample_seconds,omitempty"`
	AgentID        string                      `json:"agent_id"`
	InstanceID     string                      `json:"instance_id"`
	NodeID         string                      `json:"node_id"`
	Hostname       string                      `json:"hostname"`
	OS             string                      `json:"os"`
	IPs            []string                    `json:"ips"`
	ReceivedAt     *time.Time                  `json:"received_at"`
	SampledAt      *time.Time                  `json:"sampled_at"`
	FreshUntil     *time.Time                  `json:"fresh_until"`
	ReportingUntil *time.Time                  `json:"reporting_until"`
	Cache          protocol.OfflineCacheStatus `json:"cache"`
	CanReadPath    bool                        `json:"can_read_path"`
	Lifecycle      protocol.LifecycleState     `json:"lifecycle"`
}

// Counts only. Never export raw dial targets, proxy names or error details.
type dialSummary struct {
	SampledAt time.Time `json:"sampled_at"`
	Total     uint64    `json:"total_dials"`
	Failed    uint64    `json:"failed_dials"`
}

type dashboardLink struct {
	dashboardPresence
	mode           protocol.AgentMode
	Selection      *SelectionView            `json:"selection,omitempty"`
	Core           bool                      `json:"core,omitempty"`
	Target         string                    `json:"target"`
	IPs            []string                  `json:"ips"`
	ObserverServer bool                      `json:"observer_server"`
	Purpose        string                    `json:"traffic_purpose"`
	HostReceiver   bool                      `json:"host_receiver,omitempty"`
	Activity       protocol.ActivityState    `json:"activity"`
	Path           protocol.PathType         `json:"path"`
	RelayName      string                    `json:"relay_name,omitempty"`
	Source         protocol.EvidenceSource   `json:"source"`
	Confidence     protocol.CausalConfidence `json:"confidence"`
	ObservedAt     *time.Time                `json:"observed_at"`
	PathUntil      *time.Time                `json:"path_until"`
	Reverse        *DirectedLink             `json:"reverse,omitempty"`
}

// Names remain useful after a missed report. Status is only current within
// the observation window, even when an old batch was delivered just now.
type dashboardPresence struct {
	MachineName string    `json:"machine_name,omitempty"`
	Online      *bool     `json:"online,omitempty"`
	KeyExpired  bool      `json:"key_expired,omitempty"`
	KeyExpiry   time.Time `json:"key_expiry,omitzero"`
}

func projectPresence(p protocol.NodePresence, fresh bool) dashboardPresence {
	d := dashboardPresence{MachineName: p.MachineName}
	if fresh {
		d.Online, d.KeyExpired, d.KeyExpiry = p.Online, p.KeyExpired, p.KeyExpiry
	}
	return d
}

const liteInterval = 30 * time.Second

func (a *dashboardAPI) snapshot(ctx context.Context) (dashboardView, error) {
	return sourceSnapshot(ctx, a.db, a.cfg, "", a.now, !a.public)
}

// Both readers use one evidence window and one trusted instance selection.
// Read the clock after SQLite so waiting for a read cannot extend freshness.
func currentSnapshot(ctx context.Context, db *storage.Store, cfg PrivateConfig, clock func() time.Time) (dashboardView, error) {
	nodes, err := db.AuthorizedNodes(ctx, cfg.Namespace.TailnetID, []string{cfg.AgentID})
	if err != nil {
		return dashboardView{}, err
	}
	return projectSnapshot(nodes, cfg, clock().UTC())
}

func projectSnapshot(nodes []storage.Node, cfg PrivateConfig, now time.Time) (dashboardView, error) {
	ns := cfg.Namespace
	v := dashboardView{ServerTime: now, Links: []dashboardLink{}}
	for _, n := range nodes {
		if n.AgentID != cfg.AgentID || n.InstanceID != ns.InstanceID || n.NodeID != ns.LocalNodeID {
			continue
		}
		c := &dashboardCollector{AgentID: n.AgentID, InstanceID: n.InstanceID, NodeID: n.NodeID, IPs: []string{}, Lifecycle: protocol.LifecycleUnknown}
		v.Collector = c
		c.Mode = ingest.WriterMode(n.AgentID)
		s := n.Snapshot
		if s == nil || n.ReceivedAt == nil {
			break
		}
		if s.AgentMode != c.Mode || ingest.CoreCollector(n.AgentID) != (s.Core != nil) || s.Binding.TailnetID != ns.TailnetID || s.Binding.NodeID != n.NodeID {
			return dashboardView{}, errors.New("unexpected dashboard source")
		}
		c.clientVersion = n.ClientVersion
		c.queue = n.Queue
		c.eventGap = s.Core != nil && s.Core.EventGap
		c.ProbeMode = s.ProbeMode
		c.Hostname, c.OS, c.ReceivedAt, c.CanReadPath = s.Hostname, s.OS, n.ReceivedAt, s.Capabilities.CanReadPathKind
		for _, ip := range []string{s.Binding.TailnetIPv4, s.Binding.TailnetIPv6} {
			if ip != "" {
				c.IPs = append(c.IPs, ip)
			}
		}
		// A recent delivery of an old offline sample only establishes contact.
		reportingUntil := n.ReceivedAt.Add(3 * liteInterval)
		c.ReportingUntil = &reportingUntil
		d := s.LatestDiagnostic
		if d != nil && d.NodeID == n.NodeID && d.TransportMode == ns.Channel && !d.CapturedAt.IsZero() {
			estimate, warning := cfg.clocks.read(n, now)
			c.clock = estimate
			c.clockWarning = d.TimeQualityWarning || warning
			c.SampledAt, c.Cache = &d.CapturedAt, d.OfflineCacheStatus
			// A future timestamp must never extend the observation window.
			if !cfg.liteOnly && s.AgentMode != protocol.AgentModeEmbedded {
				c.SampleSeconds = cfg.periods.applied(n.AgentID, n.InstanceID, d, *n.ReceivedAt)
			}
			until := sampleEnd(d.CapturedAt, *n.ReceivedAt, c.SampleSeconds)
			c.FreshUntil = &until
			if now.Before(until) {
				c.Lifecycle = s.Lifecycle
			}
		}
		fresh := c.FreshUntil != nil && now.Before(*c.FreshUntil)
		if u := s.Underlay; fresh && c.Mode == protocol.AgentModeEmbedded && u != nil &&
			u.SampledAt.Equal(*c.SampledAt) && u.FailedDials <= u.TotalDials {
			c.Underlay = &dialSummary{SampledAt: u.SampledAt, Total: u.TotalDials, Failed: u.FailedDials}
		}
		c.dashboardPresence = projectPresence(s.Presence, fresh)
		for _, p := range s.Peers {
			l := dashboardLink{Target: p.PeerNodeID, IPs: append([]string{}, p.PeerTailnetIPs...),
				mode:              s.AgentMode,
				Core:              s.Core != nil,
				dashboardPresence: projectPresence(p.Presence, fresh),
				ObserverServer:    p.PeerNodeID == ns.ServerNodeID, Activity: protocol.ActivityUnknown,
				HostReceiver: cfg.HostServer && p.PeerNodeID == ns.ServerNodeID,
				Purpose:      cfg.trafficPurpose(p.PeerNodeID),
				Path:         protocol.PathTypeUnknown, Source: protocol.SourceUnknown, Confidence: protocol.ConfidenceUnknown}
			if fresh {
				l.Activity = p.Activity
				sample := protocol.CollectorSample{AgentID: n.AgentID, Mode: s.AgentMode, Source: p.Source,
					PathType: p.PathType, ObservedAt: p.LastSeenAt, Freshness: protocol.FreshnessFresh,
					ValidWindow: p.Observed && p.Activity == protocol.ActivityActive, Confidence: p.Confidence, Comparable: true}
				if diagnostics.CurrentPath(sample) {
					end := sampleEnd(p.LastSeenAt, *n.ReceivedAt, c.SampleSeconds)
					if c.FreshUntil.Before(end) {
						end = *c.FreshUntil
					}
					if now.Before(end) {
						l.Path, l.Source, l.Confidence = p.PathType, p.Source, p.Confidence
						if s.Core != nil && s.AgentMode == protocol.AgentModeFull {
							if peer := s.Core.Peers[l.Target]; peer.Selected == l.Path && l.Path.ValidRelayName(peer.RelayName) {
								l.RelayName = peer.RelayName
							}
						}
						l.ObservedAt, l.PathUntil = &p.LastSeenAt, &end
					}
				}
			}
			v.Links = append(v.Links, l)
		}
		break
	}
	v.Diagnostics = v.diagnose()
	return v, nil
}

func windowEnd(observed, received time.Time) time.Time {
	if observed.After(received) {
		observed = received
	}
	return observed.Add(2 * liteInterval)
}
