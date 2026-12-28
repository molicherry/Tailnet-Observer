package server

import (
	"context"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/diagnostics"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func evidenceExpiry(link dashboardLink, c *dashboardCollector, now time.Time) (time.Time, bool) {
	if link.Target == "" || link.Target == c.NodeID || link.Purpose != "business" || link.ObserverServer || link.HostReceiver ||
		link.KeyExpired || (!link.KeyExpiry.IsZero() && !link.KeyExpiry.After(now)) ||
		!link.Core || link.Activity != protocol.ActivityActive || link.Source != protocol.SourceObserved || !link.Path.IsCorePath() ||
		link.PathUntil == nil || !link.PathUntil.After(now) || link.ObservedAt == nil || !link.ObservedAt.Equal(*c.SampledAt) {
		return time.Time{}, false
	}
	until := *link.PathUntil
	for _, t := range []time.Time{*c.FreshUntil, *c.ReportingUntil, link.KeyExpiry, c.KeyExpiry} {
		if !t.IsZero() && t.Before(until) {
			until = t
		}
	}
	return until, until.After(now)
}

func eligibleCollector(c *dashboardCollector, now time.Time) bool {
	return c != nil && c.Mode == protocol.AgentModeFull && ingest.FullCollector(c.AgentID) &&
		c.SampledAt != nil && !c.SampledAt.After(now) && now.Sub(*c.SampledAt) < history.Lifetime &&
		c.ReportingUntil != nil && c.ReportingUntil.After(now) && c.FreshUntil != nil && c.FreshUntil.After(now) &&
		c.ReceivedAt != nil && !c.ReceivedAt.After(now) && !c.KeyExpired && (c.KeyExpiry.IsZero() || c.KeyExpiry.After(now))
}

// Only current grants in the selected collector's roster count. No reader,
// observer, other instance of the same writer or unregistered peer can be
// substituted for a missing source.
func correlateSnapshot(v dashboardView, evidence map[string]history.Signals) *diagnostics.Correlations {
	now, c := v.ServerTime, v.Collector
	if !eligibleCollector(c, now) || v.Roster == nil {
		return nil
	}
	writers := make(map[string][]CollectorSummary)
	for _, w := range v.Roster.Sources {
		writers[w.NodeID] = append(writers[w.NodeID], w)
	}
	links := make(map[string]diagnostics.CorrelatedLink)
	for _, l := range v.Links {
		if t, ok := evidenceExpiry(l, c, now); ok {
			s := evidence[l.Target]
			if l.Path != protocol.PathTypeDERP {
				s.Fallback = nil
			}
			if s.Inbound == nil && s.Fallback == nil {
				continue
			}
			d := diagnostics.CorrelatedLink{Signals: s, Until: t}
			if group := writers[l.Target]; len(group) == 1 {
				w := group[0]
				if w.Registered && !w.Local && w.AgentID != "" && w.AgentID != c.AgentID && w.InstanceID != "" &&
					w.SampledAt != nil && !w.SampledAt.IsZero() && w.ReportingUntil != nil && w.SampledAt.Before(*w.ReportingUntil) {
					d.ReportingUntil = *w.ReportingUntil
					d.ClockWarning = w.clockWarning
				}
			}
			links[l.Target] = d
		}
	}
	return diagnostics.Correlate(c.NodeID, *c.SampledAt, now, c.clockWarning, links)
}

// Re-project after reading the bounded window. A new batch, revoked
// source or changed peer list must not inherit a previous window. An
// optional diagnostic read timeout must not discard the base snapshot.
func (a *dashboardAPI) addCorrelations(ctx context.Context, v *dashboardView, agent string, admin bool) error {
	c := v.Collector
	if a.public || a.cfg.Collectors == nil || !eligibleCollector(c, v.ServerTime) || agent != c.AgentID {
		return nil
	}
	peers := make([]string, 0, len(v.Links))
	for _, l := range v.Links {
		if _, ok := evidenceExpiry(l, c, v.ServerTime); ok {
			peers = append(peers, l.Target)
		}
	}
	if len(peers) == 0 || c.clockWarning {
		v.Correlations = correlateSnapshot(*v, nil)
		return nil
	}
	ns := a.cfg.Namespace
	ns.LocalNodeID, ns.InstanceID = c.NodeID, c.InstanceID
	bounded, done := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer done()
	result, err := a.db.DiagnosticSignals(bounded, ns, c.AgentID, peers, *c.SampledAt, v.ServerTime)
	if err != nil {
		if bounded.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	next, err := sourceSnapshotWithRelays(ctx, a.db, a.cfg, agent, a.now, admin, true)
	if err != nil {
		return err
	}
	n := next.Collector
	if n == nil || n.AgentID != c.AgentID || n.NodeID != c.NodeID || n.InstanceID != c.InstanceID {
		return storage.ErrLinkUnavailable
	}
	if eligibleCollector(n, next.ServerTime) && n.ReceivedAt.Equal(*c.ReceivedAt) && n.SampledAt.Equal(*c.SampledAt) {
		next.Correlations = correlateSnapshot(next, result)
	}
	*v = next
	return nil
}
