package server

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/alerts"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// AlertCenter exists only on a persistent private dashboard. Binding occurs
// before workers start. In particular no origin receives a notification client.
type AlertCenter struct {
	log          *storage.AlertLog
	hook         *alerts.Endpoint
	db           *storage.Store
	cfg          PrivateConfig
	scope        string
	mu           sync.Mutex
	last         int64
	limited      bool
	relay        relayChecks
	delivery     string
	deliveredAt  int64
	deliveredFor string
}

type relayChecks struct {
	at     time.Time
	names  map[string]alertName
	checks []alerts.Check
}

type alertName struct {
	Subject string `json:"subject"`
	Source  string `json:"source"`
	Peer    string `json:"peer,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Target  string `json:"target,omitempty"`
}

func NewAlertCenter(log *storage.AlertLog, hook *alerts.Endpoint) *AlertCenter {
	return &AlertCenter{log: log, hook: hook}
}

func (c *AlertCenter) bind(db *storage.Store, cfg PrivateConfig) error {
	scope := WebScope(cfg)
	if db == nil || !c.log.BoundTo(scope) || c.db != nil {
		return errors.New("unbound private alert log")
	}
	// Keep only the selector and freshness inputs. No browser/manager,
	// installation or transport authority enters this worker.
	c.cfg = PrivateConfig{Namespace: cfg.Namespace, Collectors: cfg.Collectors, AgentID: cfg.AgentID,
		ReaderNodeID: cfg.ReaderNodeID, ServerIP: cfg.ServerIP, HostServer: cfg.HostServer,
		periods: cfg.periods, clocks: cfg.clocks}
	if cfg.localEnabled() {
		c.cfg.HostCollector = cfg.HostCollector
	}
	c.db, c.scope = db, scope
	return nil
}

func (c *AlertCenter) active(ctx context.Context, now time.Time) ([]PrivateConfig, error) {
	if c.cfg.Collectors == nil {
		return []PrivateConfig{c.cfg}, nil
	}
	rows, _, err := sources(ctx, c.cfg, now)
	return rows, err
}

func (c *AlertCenter) subject(cfg PrivateConfig) string {
	return alerts.Subject(c.scope, cfg.AgentID, cfg.Namespace.InstanceID, cfg.Namespace.LocalNodeID)
}

// Re-read the allowlist after potentially slow work. Never attach a sample
// to an unrelated new grant or notify about a just revoked collector.
func (c *AlertCenter) unchanged(ctx context.Context, now time.Time, writers []PrivateConfig) bool {
	current, err := c.active(ctx, now)
	return err == nil && slices.EqualFunc(current, writers, func(a, b PrivateConfig) bool { return c.subject(a) == c.subject(b) })
}

type alertDirection struct {
	at     time.Time
	cfg    PrivateConfig
	peers  []string
	expiry map[string]time.Time
}

type alertScan struct {
	names      map[string]alertName
	sources    []alertName
	checks     []alerts.Check
	directions []alertDirection
	writers    []PrivateConfig
	limited    bool
}

func (c *AlertCenter) scan(ctx context.Context, s *alerts.State, now time.Time, evaluate bool) (alertScan, error) {
	var result alertScan
	writers, err := c.active(ctx, now)
	if err != nil {
		return result, err
	}
	result.writers = writers
	result.names = make(map[string]alertName)
	active := s.Active()
	wanted := map[string]bool{}
	for _, list := range [][]alerts.Event{s.Open, s.Archive} {
		for _, e := range list {
			wanted[e.Subject] = true
		}
	}
	byAgent := make(map[string]PrivateConfig, len(writers))
	ids := make([]string, 0, len(writers))
	for _, cfg := range writers {
		byAgent[cfg.AgentID] = cfg
		ids = append(ids, cfg.AgentID)
	}
	check := func(item *alerts.Check) {
		if item == nil || !evaluate {
			return
		}
		_, present := active[item.Key]
		if !item.Trigger && !present {
			return
		}
		if !present && len(result.checks) >= 2*alerts.Capacity {
			result.limited = true
			return
		}
		result.checks = append(result.checks, *item)
	}
	visit := func(n storage.Node) error {
		cfg, ok := byAgent[n.AgentID]
		if !ok {
			return storage.ErrInvalid
		}
		view, e := projectSnapshot([]storage.Node{n}, cfg, now)
		if e != nil {
			return e
		}
		src := view.Collector
		if src == nil {
			return nil
		}
		id := c.subject(cfg)
		name := summarizeCollector(cfg, src).MachineName
		if name == "" {
			name = src.NodeID
		}
		item := alertName{Subject: id, Source: name, Agent: src.AgentID}
		result.names[id] = item
		result.sources = append(result.sources, item)
		if src.ReceivedAt != nil && evaluate {
			check(s.Policy.Reporting(id, *src.ReceivedAt, now, src.SampleSeconds))
		}
		fresh := evaluate && src.SampledAt != nil && src.FreshUntil != nil && src.FreshUntil.After(now) &&
			src.ReceivedAt != nil && !src.ReceivedAt.After(now) && !src.SampledAt.After(now) && !src.clockWarning
		if fresh {
			check(s.Policy.KeyHealth(id, *src.SampledAt, *src.FreshUntil, src.KeyExpiry, src.KeyExpired))
		}
		jobs := alertDirection{cfg: cfg, expiry: map[string]time.Time{}}
		usable := fresh && eligibleCollector(src, now) && !src.eventGap
		for _, link := range view.Links {
			if !ingest.ValidID(link.Target) || link.Target == src.NodeID {
				continue
			}
			key := alerts.Subject(id, link.Target)
			if wanted[key] {
				peer := link.MachineName
				if peer == "" {
					peer = link.Target
				}
				result.names[key] = alertName{Subject: key, Source: name, Peer: peer, Agent: src.AgentID, Target: link.Target}
			}
			if fresh {
				check(s.Policy.KeyHealth(key, *src.SampledAt, *src.FreshUntil, link.KeyExpiry, link.KeyExpired))
			}
			if usable {
				if until, ok := evidenceExpiry(link, src, now); ok {
					jobs.at = *src.SampledAt
					jobs.peers = append(jobs.peers, link.Target)
					jobs.expiry[link.Target] = until
				}
			}
		}
		if len(jobs.peers) > 0 {
			result.directions = append(result.directions, jobs)
		}
		return nil
	}
	if len(ids) > 0 {
		if err := c.db.VisitAuthorizedNodes(ctx, c.cfg.Namespace.TailnetID, ids, visit); err != nil {
			return alertScan{}, err
		}
	}
	// Never hold the one telemetry read view while looking up history.
	for _, row := range result.directions {
		if err := ctx.Err(); err != nil {
			return alertScan{}, err
		}
		limited, stop := context.WithTimeout(ctx, 1200*time.Millisecond)
		m, e := c.db.AlertSignals(limited, row.cfg.Namespace, row.cfg.AgentID, row.peers, row.at, now)
		stop()
		if e != nil {
			result.limited = true
			continue
		}
		id := c.subject(row.cfg)
		for _, target := range row.peers {
			for _, v := range s.Policy.Direction(alerts.Subject(id, target), m[target], row.expiry[target], active) {
				check(&v)
			}
		}
	}
	c.mu.Lock()
	relay := c.relay
	c.mu.Unlock()
	if !relay.at.After(now) && now.Sub(relay.at) < time.Minute {
		for id, name := range relay.names {
			result.names[id] = name
		}
		for _, v := range relay.checks {
			check(&v)
		}
	}
	return result, nil
}

func (c *AlertCenter) sample(ctx context.Context, clock func() time.Time) error {
	s, err := c.log.Read(ctx)
	if err != nil {
		return err
	}
	batch, err := c.scan(ctx, &s, clock().UTC(), true)
	if err != nil {
		return err
	}
	now := clock().UTC()
	if !c.unchanged(ctx, now, batch.writers) {
		return alerts.ErrConflict
	}
	var result alerts.Result
	checks := slices.DeleteFunc(batch.checks, func(v alerts.Check) bool { return v.Expires <= now.UnixMilli() })
	err = c.log.Change(ctx, func(state *alerts.State) error {
		var e error
		result, e = state.Apply(now, s.Revision, checks)
		return e
	})
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.last, c.limited = now.UnixMilli(), result.Limited || batch.limited
	c.mu.Unlock()
	if s.EnabledFor == "" || s.EnabledFor != c.hook.Fingerprint() || len(result.Notices) == 0 {
		return nil
	}
	// One bounded batch per observation cycle. No replay and no external
	// requests at all for an unconsented or replaced target.
	updated, e := c.log.Read(ctx)
	if e != nil || updated.EnabledFor != s.EnabledFor || s.Revision != updated.Revision || !c.unchanged(ctx, clock(), batch.writers) {
		return e
	}
	status := "sent"
	if e := c.hook.Send(ctx, result.Notices); e != nil {
		status = "failed"
	}
	c.mu.Lock()
	c.delivery, c.deliveredAt, c.deliveredFor = status, clock().UnixMilli(), s.EnabledFor
	c.mu.Unlock()
	return nil
}

// Run has one owner, starts only once the private transport is ready, and
// drains before any store is closed. A failed read never closes incidents.
func (c *AlertCenter) Run(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		bounded, stop := context.WithTimeout(ctx, 12*time.Second)
		if err := c.sample(bounded, time.Now); err != nil {
			c.mu.Lock()
			c.limited = true
			c.mu.Unlock()
		}
		stop()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Reuse the meter's read-only local sample. A missing Manager or a deliberately
// stopped relay does not establish failure. Unknown coverage never clears quota.
func (c *AlertCenter) observeRelays(o d.Overview, months []storage.RelayMonth, now time.Time) {
	if c == nil || !o.Valid() || o.Now > now.Unix()+5 || o.Now < now.Unix()-30 {
		return
	}
	out := relayChecks{at: now, names: map[string]alertName{}}
	for _, n := range o.Nodes {
		id := alerts.Subject(c.scope, "manager", n.Node, n.Revision)
		out.names[id] = alertName{Subject: id, Source: n.Node}
		if n.Seen > o.Now || n.State == "stopped" {
			continue
		}
		age := o.Now - n.Seen
		// Values are closed reason codes, never process details or addresses.
		v := map[string]int64{"running": 0, "unavailable": 1, "unverified": 2, "conflict": 3, "login": 4}[n.State]
		if !n.Current(o.Now) {
			if age < 90 {
				continue
			}
			v = 5
		}
		p := alerts.Proof{From: n.Seen * 1000, Through: now.UnixMilli(), Expires: now.Add(time.Minute).UnixMilli(), Value: v, Total: age}
		if p.From > p.Through {
			continue
		}
		out.checks = append(out.checks, alerts.Check{Key: alerts.Key{Rule: alerts.Relay, Subject: id}, Proof: p, Trigger: v > 0})
		for _, m := range months {
			if m.Node != n.Node || m.Revision != n.Revision || !m.Current || m.Budget.LimitGiB == 0 || m.Covered == 0 || m.Start <= 0 || m.Start > now.Unix() {
				continue
			}
			if m.Level != "warning" && m.Level != "critical" && m.Level != "exceeded" && m.Level != "tracking" {
				continue
			}
			q := alerts.Proof{From: m.Start * 1000, Through: p.Through, Expires: p.Expires, Value: m.Percent, Total: m.Covered, Threshold: 70}
			out.checks = append(out.checks, alerts.Check{Key: alerts.Key{Rule: alerts.Quota, Subject: id}, Proof: q, Trigger: m.Percent >= 70})
		}
	}
	c.mu.Lock()
	c.relay = out
	c.mu.Unlock()
}
