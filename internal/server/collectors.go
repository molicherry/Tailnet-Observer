package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// collectorDelivery is admin-only evidence for the displayed snapshot.
// It is deliberately absent from the topology and reader projections.
type collectorDelivery struct {
	Clock           *receiptEstimate            `json:"clock,omitempty"`
	DeliveryDelayMS *float64                    `json:"delivery_delay_ms,omitempty"`
	ReceivedAt      time.Time                   `json:"received_at"`
	Cache           protocol.OfflineCacheStatus `json:"cache,omitempty"`
	Queue           *protocol.QueueHealth       `json:"queue,omitempty"`
	ClockWarning    bool                        `json:"clock_warning,omitempty"`
	EventGap        bool                        `json:"event_gap,omitempty"`
}

// CollectorSummary describes one approved identity, including the time
// before registration and the interval before its first valid sample.
type CollectorSummary struct {
	Delivery       *collectorDelivery `json:"delivery,omitempty"`
	clockWarning   bool
	ClientVersion  string             `json:"client_version,omitempty"`
	SampleSeconds  int                `json:"sample_seconds,omitempty"`
	Mode           protocol.AgentMode `json:"mode,omitempty"`
	AgentID        string             `json:"agent_id"`
	InstanceID     string             `json:"instance_id"`
	NodeID         string             `json:"node_id"`
	MachineName    string             `json:"machine_name,omitempty"`
	Primary        bool               `json:"primary,omitempty"` // Legacy machine reader wire format only.
	Local          bool               `json:"local,omitempty"`
	Registered     bool               `json:"registered"`
	SampledAt      *time.Time         `json:"sampled_at"`
	FreshUntil     *time.Time         `json:"fresh_until"`
	ReportingUntil *time.Time         `json:"reporting_until"`
}

type collectorTarget struct {
	ServerNodeID string `json:"server_node_id"`
	ServerIP     string `json:"server_ip"`
	TailnetID    string `json:"tailnet_id"`
	ServerURL    string `json:"server_url"`
}

// CollectorRoster is shared by the web and reader projections. Only the
// authenticated administrator gets pending requests and the join parameters.
type CollectorRoster struct {
	CanReplace    bool                     `json:"can_replace,omitempty"`
	ServerVersion string                   `json:"server_version,omitempty"`
	ServerTime    time.Time                `json:"server_time"`
	Sources       []CollectorSummary       `json:"sources"`
	Pending       []storage.CollectorGrant `json:"pending,omitempty"`
	Target        *collectorTarget         `json:"target,omitempty"`
}

// A separate reader-only peer retains its existing enrollment boundary.
// A paired writer may apply again with a new, independently approved key.
func (cfg PrivateConfig) readerOnly(node string) bool {
	return node == cfg.ReaderNodeID && node != cfg.Namespace.LocalNodeID
}

func sources(ctx context.Context, cfg PrivateConfig, now time.Time) ([]PrivateConfig, []storage.CollectorGrant, error) {
	grants, err := cfg.Collectors.List(ctx, now, false)
	if err != nil {
		return nil, nil, err
	}
	active := make([]PrivateConfig, 0, len(grants))
	var pending []storage.CollectorGrant
	var local string
	for _, g := range grants {
		if cfg.liteOnly && ingest.CoreCollector(g.AgentID) {
			continue
		}
		if g.AgentID == cfg.AgentID {
			if g.NodeID != cfg.Namespace.LocalNodeID || g.InstanceID != cfg.Namespace.InstanceID || g.State != "active" {
				return nil, nil, storage.ErrConflict
			}
		} else if !ingest.ValidCollectorID(g.AgentID) || !ingest.ValidID(g.InstanceID) || !ingest.ValidID(g.NodeID) ||
			(!ingest.CoreCollector(g.AgentID) && cfg.readerOnly(g.NodeID)) {
			return nil, nil, storage.ErrConflict
		}
		if g.NodeID == cfg.Namespace.ServerNodeID {
			if !cfg.localEnabled() || local != "" || g.State != "active" || ingest.EmbeddedCollector(g.AgentID) {
				return nil, nil, storage.ErrConflict
			}
			writer, err := cfg.Collectors.Host(ctx, cfg.Namespace)
			if err != nil || writer.Agent != g.AgentID || writer.Namespace.InstanceID != g.InstanceID {
				return nil, nil, storage.ErrConflict
			}
			local = g.AgentID
		}
		if g.State == "pending" {
			pending = append(pending, g)
			continue
		}
		if g.State != "active" {
			return nil, nil, storage.ErrConflict
		}
		// These copies are read selectors only, never listener credentials.
		ns := cfg.Namespace
		ns.LocalNodeID, ns.InstanceID = g.NodeID, g.InstanceID
		active = append(active, PrivateConfig{AgentID: g.AgentID, Namespace: ns, periods: cfg.periods, clocks: cfg.clocks, HostServer: cfg.HostServer, liteOnly: cfg.liteOnly})
	}
	return active, pending, nil
}

func recheckSources(ctx context.Context, cfg PrivateConfig, active []PrivateConfig, now time.Time) error {
	after, _, err := sources(ctx, cfg, now)
	if err != nil {
		return err
	}
	if len(after) != len(active) {
		return storage.ErrConflict
	}
	for i, c := range after {
		if active[i].AgentID != c.AgentID || active[i].Namespace != c.Namespace {
			return storage.ErrConflict
		}
	}
	return nil
}

func resolveSource(ctx context.Context, cfg PrivateConfig, agent string, now time.Time) (PrivateConfig, error) {
	if agent == "" {
		agent = cfg.AgentID
	}
	if cfg.Collectors == nil && agent == cfg.AgentID {
		return cfg, nil
	}
	if cfg.Collectors != nil && (agent == cfg.AgentID || ingest.ValidCollectorID(agent)) {
		active, _, err := sources(ctx, cfg, now)
		if err != nil {
			return PrivateConfig{}, err
		}
		for _, c := range active {
			if c.AgentID == agent {
				return c, nil
			}
		}
	}
	return PrivateConfig{}, storage.ErrLinkUnavailable
}

func summarizeCollector(c PrivateConfig, source *dashboardCollector) CollectorSummary {
	s := CollectorSummary{AgentID: c.AgentID, InstanceID: c.Namespace.InstanceID, NodeID: c.Namespace.LocalNodeID}
	s.Local = c.HostServer && c.Namespace.LocalNodeID == c.Namespace.ServerNodeID
	if ingest.CoreCollector(s.AgentID) {
		s.Mode = ingest.WriterMode(s.AgentID)
	}
	if source != nil {
		s.Registered = true
		s.clockWarning = source.clockWarning
		s.SampleSeconds = source.SampleSeconds
		s.MachineName = source.MachineName
		if s.MachineName == "" {
			s.MachineName = source.Hostname
		}
		s.SampledAt, s.FreshUntil, s.ReportingUntil = source.SampledAt, source.FreshUntil, source.ReportingUntil
	}
	return s
}

// Prefer a current sample to a stale or not-yet-registered source only
// when opening an unscoped view. Ties keep the roster's stable order.
func initialView(sources []CollectorSummary, now time.Time) string {
	var registered, sampled string
	for _, s := range sources {
		if s.Registered && registered == "" {
			registered = s.AgentID
		}
		if s.SampledAt == nil {
			continue
		}
		if s.FreshUntil != nil && now.Before(*s.FreshUntil) {
			return s.AgentID
		}
		if sampled == "" {
			sampled = s.AgentID
		}
	}
	if sampled != "" {
		return sampled
	}
	return registered
}

func sourceSnapshot(ctx context.Context, db *storage.Store, cfg PrivateConfig, agent string, clock func() time.Time, admin bool) (dashboardView, error) {
	return sourceSnapshotWithRelays(ctx, db, cfg, agent, clock, admin, admin)
}

// Withhold server labels before collecting reverse and cross-source
// evidence, so the public and legacy projections cannot recover them.
func (v *dashboardView) omitRelays() {
	for i := range v.Links {
		v.Links[i].RelayName = ""
	}
}

func sourceSnapshotWithRelays(ctx context.Context, db *storage.Store, cfg PrivateConfig, agent string, clock func() time.Time, admin, relays bool) (dashboardView, error) {
	if cfg.Collectors == nil {
		if agent != "" {
			return dashboardView{}, storage.ErrLinkUnavailable
		}
		v, err := currentSnapshot(ctx, db, cfg, clock)
		if !relays {
			v.omitRelays()
		}
		return v, err
	}
	active, pending, err := sources(ctx, cfg, clock())
	if err != nil {
		return dashboardView{}, err
	}
	automatic := agent == ""
	if automatic && len(active) > 0 {
		agent = active[0].AgentID
	}
	ids := make([]string, 0, len(active))
	var selected string
	for _, c := range active {
		ids = append(ids, c.AgentID)
		if c.AgentID == agent {
			selected = c.Namespace.LocalNodeID
		}
	}
	if selected == "" && agent != "" {
		return dashboardView{}, storage.ErrLinkUnavailable
	}
	var nodes []storage.Node
	if len(active) > 0 {
		nodes, err = db.ProjectionNodes(ctx, cfg.Namespace.TailnetID, ids, agent, selected)
		if err != nil {
			return dashboardView{}, err
		}
	}
	now := clock().UTC()
	roster := &CollectorRoster{ServerTime: now, Sources: make([]CollectorSummary, 0, len(active))}
	if admin {
		roster.CanReplace = true
		roster.ServerVersion = buildversion.Current
		roster.Pending = pending
		ns := cfg.Namespace
		roster.Target = &collectorTarget{ServerNodeID: ns.ServerNodeID, ServerIP: cfg.ServerIP, TailnetID: ns.TailnetID, ServerURL: ns.ServerURL}
	}
	view := dashboardView{ServerTime: now, Links: []dashboardLink{}}
	if len(active) == 0 {
		view.Diagnostics = view.diagnose()
	}
	evidence := make(map[edge][]pathEvidence)
	for _, c := range active {
		v, err := projectSnapshot(nodes, c, now)
		if err != nil {
			return dashboardView{}, err
		}
		summary := summarizeCollector(c, v.Collector)
		if admin && v.Collector != nil {
			summary.ClientVersion = v.Collector.clientVersion
			if d := v.Collector; d.ReceivedAt != nil {
				summary.Delivery = &collectorDelivery{ReceivedAt: *d.ReceivedAt, Cache: d.Cache, Queue: d.queue, Clock: d.clock, ClockWarning: d.clockWarning, EventGap: d.eventGap}
				if d.SampledAt != nil {
					delay := float64(d.ReceivedAt.Sub(*d.SampledAt)) / float64(time.Millisecond)
					summary.Delivery.DeliveryDelayMS = &delay
				}
			}
		}
		roster.Sources = append(roster.Sources, summary)
		if !relays {
			v.omitRelays()
		}
		recordEvidence(evidence, nodes, v, c)
		if c.AgentID == agent {
			view = v
		}
	}
	if err := recheckSources(ctx, cfg, active, clock()); err != nil {
		return dashboardView{}, err
	}
	if automatic {
		// ProjectionNodes intentionally retains only the chosen adjacency
		// list. Read again at most once, pinned to the better source.
		if id := initialView(roster.Sources, now); id != "" && id != agent {
			return sourceSnapshotWithRelays(ctx, db, cfg, id, clock, admin, relays)
		}
	}
	view.Roster = roster
	for i := range view.Links {
		link := &view.Links[i]
		link.Selection = selectEvidence(evidence[edge{selected, link.Target}], now)
		// Only an independent observation of this exact reverse direction.
		if candidates := evidence[edge{link.Target, selected}]; len(candidates) != 0 {
			other := reverseLink(candidates, now)
			d := directed(other)
			link.Reverse = &d
		}
	}
	return view, nil
}

func (a *privateAPI) collectors(w http.ResponseWriter, r *http.Request) {
	if !a.reader(w, r) {
		return
	}
	if r.Method != http.MethodGet || r.URL.RawPath != "" || r.URL.ForceQuery {
		http.NotFound(w, r)
		return
	}
	v, err := sourceSnapshot(r.Context(), a.db, a.cfg, "", time.Now, false)
	if err != nil {
		writeError(w, err)
		return
	}
	// Pre-host readers reject an entire roster containing the receiver ID.
	// They still see every network writer. This header only negotiates the
	// read projection and is never consulted by registration or upload.
	if !singleHeader(r, "X-Observer-Host-Sources", "1") {
		visible := v.Roster.Sources[:0]
		for _, s := range v.Roster.Sources {
			if !s.Local {
				visible = append(visible, s)
			}
		}
		v.Roster.Sources = visible
	}
	// Older CLI builds use this bit to validate their own pairing. Never
	// transfer it to another writer or return it to the dashboard.
	for i := range v.Roster.Sources {
		s := &v.Roster.Sources[i]
		s.Primary = s.AgentID == a.cfg.AgentID
	}
	respond(w, v.Roster)
}

func (a *dashboardAPI) decideCollector(w http.ResponseWriter, r *http.Request, now time.Time) {
	if a.public || a.cfg.Collectors == nil {
		http.NotFound(w, r)
		return
	}
	s, ok := a.current(r, now)
	if !ok || s.username == "" {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	if s.viewer || !csrfOK(r, s) {
		http.Error(w, "csrf rejected", http.StatusForbidden)
		return
	}
	decision := strings.TrimPrefix(r.URL.Path, webPrefix+"collectors/")
	keys := []string{"agent_id"}
	if decision == "replace" {
		keys = append(keys, "previous_agent_id", "node_id")
	}
	ids, ok := stringFields(w, r, keys...)
	if !ok {
		return
	}
	agent, previous, node := ids["agent_id"], ids["previous_agent_id"], ids["node_id"]
	if !ingest.ValidCollectorID(agent) && (decision != "revoke" || agent != a.cfg.AgentID) || a.cfg.liteOnly && ingest.CoreCollector(agent) {
		http.Error(w, "invalid collector", http.StatusBadRequest)
		return
	}
	now = a.now()
	if !a.sessions.valid(s, now) {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	var err error
	if decision == "replace" {
		if !ingest.ValidCollectorID(previous) && previous != a.cfg.AgentID || node == a.cfg.Namespace.ServerNodeID ||
			!ingest.CoreCollector(agent) && a.cfg.readerOnly(node) {
			http.Error(w, "invalid replacement", http.StatusBadRequest)
			return
		}
		err = a.cfg.Collectors.Replace(r.Context(), node, previous, agent, now)
	} else {
		err = a.cfg.Collectors.Decide(r.Context(), agent, decision, now)
	}
	if err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
