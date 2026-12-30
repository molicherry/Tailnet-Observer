package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// DiagnosticSignals reads a single bounded suffix for the selected grant.
// SQL work does not grow with the number of links. A hidden target never
// contributes to the size of a cluster or even to the returned key set.
func (s *Store) DiagnosticSignals(ctx context.Context, ns protocol.NamespaceBinding, agent string, peers []string, at, now time.Time) (map[string]history.Signals, error) {
	return s.directionWindow(ctx, ns, agent, peers, at, now, false)
}

// AlertSignals uses the same authorized, bounded snapshot and independent
// event journal, with interval evidence for an administrator's local rules.
func (s *Store) AlertSignals(ctx context.Context, ns protocol.NamespaceBinding, agent string, peers []string, at, now time.Time) (map[string]history.Signals, error) {
	return s.directionWindow(ctx, ns, agent, peers, at, now, true)
}

func (s *Store) directionWindow(ctx context.Context, ns protocol.NamespaceBinding, agent string, peers []string, at, now time.Time, alert bool) (map[string]history.Signals, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !ingest.CoreCollector(agent) || len(peers) == 0 || at.IsZero() || at.After(now) || now.Sub(at) >= history.Lifetime {
		return nil, nil
	}
	frames := make(map[string][]history.Sample, len(peers))
	for _, id := range peers {
		if _, exists := frames[id]; exists || len(peers) > ingest.MaxCorePeers || !ingest.ValidID(id) || id == ns.LocalNodeID || id == ns.ServerNodeID {
			return nil, ErrInvalid
		}
		frames[id] = make([]history.Sample, 0, history.DiagnosticFrames)
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT f.captured_ns,b.received_ns,f.monotonic_ns,f.session_id,f.sequence,
	f.boot_id,f.gap_before,f.state_digest IS NULL,s.states,f.observed,f.event_count,
	coalesce(f.core_source,''),f.event_gap,f.core_counters,f.passive,
    (SELECT json_group_array(json(CAST(e.payload AS TEXT))) FROM events e
      WHERE f.event_count>0 AND e.agent_id=f.agent_id AND e.session_id=f.session_id
        AND e.sequence BETWEEN f.sequence-f.event_count+1 AND f.sequence
        AND e.quarantined=0 AND e.core_observed_ns IS NOT NULL)
	FROM link_frames f JOIN batches b USING(agent_id,session_id,sequence)
	LEFT JOIN link_states s ON f.state_digest=s.digest
	WHERE f.agent_id=? AND f.namespace=? AND f.captured_ns>=?
	ORDER BY f.captured_ns DESC,f.id DESC LIMIT ?`, agent, ns.Key(), now.Add(-history.DiagnosticLookback).UnixNano(), history.DiagnosticFrames+1)
	if err != nil {
		return nil, fmt.Errorf("query diagnostic frames: %w", err)
	}
	defer rows.Close()
	type transition struct {
		at     int64
		target string
	}
	switches := make(map[transition]protocol.Event)
	var prev int64
	count := 0
	for rows.Next() {
		var stamp, received int64
		var state, observed, data, passive, events []byte
		var f history.Sample
		if err := rows.Scan(&stamp, &received, &f.OffsetNS, &f.Session, &f.Sequence, &f.Boot, &f.GapBefore, &f.Omitted,
			&state, &observed, &f.EventCount, &f.CoreSource, &f.EventGap, &data, &passive, &events); err != nil {
			return nil, fmt.Errorf("read diagnostic frames: %w", err)
		}
		// Refuse ambiguous timestamps (including a tie at the lower bound),
		// and do not silently join a newer frame to an older device list.
		if count == 0 && stamp != at.UnixNano() || count > 0 && stamp >= prev {
			return nil, nil
		}
		if count == history.DiagnosticFrames || f.Omitted || f.CoreSource == "" || f.GapBefore || f.EventGap || len(data) == 0 {
			break
		}
		prev = stamp
		count++
		f.At, f.Received = time.Unix(0, stamp).UTC(), time.Unix(0, received).UTC()
		var kinds map[string]history.Kind
		var seen map[string]int64
		var counters map[string]json.RawMessage
		var proofs map[string]protocol.PassiveInterval
		if json.Unmarshal(state, &kinds) != nil || json.Unmarshal(observed, &seen) != nil || json.Unmarshal(data, &counters) != nil ||
			(alert || count == 1) && len(passive) > 0 && json.Unmarshal(passive, &proofs) != nil {
			return nil, ErrInvalid
		}
		// A counter for one change alone doesn't prove which transition
		// occurred. Match the independently retained journal entry below.
		var selection []protocol.Event
		if json.Unmarshal(events, &selection) != nil || len(selection) > ingest.MaxCoreChanges {
			return nil, ErrInvalid
		}
		for _, e := range selection {
			if _, ok := frames[e.TargetNodeID]; !ok || e.Event == protocol.EventProbeCompleted {
				continue
			}
			if e.AgentID != agent || e.SessionID != f.Session || e.SourceNodeID != ns.LocalNodeID || e.TailnetID != ns.TailnetID ||
				e.CounterSourceID != f.CoreSource || e.Sequence > uint64(f.Sequence) || int64(e.Sequence) <= f.Sequence-f.EventCount || !ingest.ValidSelectionEvent(e) {
				return nil, ErrInvalid
			}
			key := transition{stamp, e.TargetNodeID}
			if _, seen := switches[key]; seen {
				switches[key] = protocol.Event{}
			} else {
				switches[key] = e
			}
		}
		for _, id := range peers {
			item := f
			item.Kind = kinds[id]
			if t, ok := seen[id]; ok {
				item.Observed = time.Unix(0, t).UTC()
			}
			if raw, ok := counters[id]; ok {
				core, e := unpackCounters(raw)
				if e != nil {
					return nil, e
				}
				if v, ok := proofs[id]; ok && v.EndsAt(f.OffsetNS) {
					core.Passive = &v
				}
				item.Counters = &core
			}
			// Keep a placeholder even for an invisible peer. It breaks
			// continuity and cannot be mistaken for an idle observation.
			frames[id] = append(frames[id], item)
		}
	}
	if e := rows.Err(); e != nil {
		return nil, fmt.Errorf("scan diagnostic window: %w", e)
	}
	if e := rows.Close(); e != nil {
		return nil, fmt.Errorf("finish diagnostic window: %w", e)
	}
	out := make(map[string]history.Signals)
	for id, samples := range frames {
		slices.Reverse(samples)
		d, e := history.DirectionSignals(ctx, samples, at, now)
		if e != nil {
			return nil, e
		}
		if q := d.Fallback; q != nil {
			e := switches[transition{q.FirstRelay.UnixNano(), id}]
			if !matchesFallback(e, samples, *q) {
				d.Fallback = nil
			}
		}
		if alert {
			d.Alert, e = history.AlertWindow(ctx, samples, at, now, func(a, b history.Sample) bool {
				event := switches[transition{b.At.UnixNano(), id}]
				return event.Path != nil && history.Kind(event.Path.Previous) == a.Kind && history.Kind(event.Path.Current) == b.Kind &&
					event.ObservedAt.After(a.At) && !event.ObservedAt.After(b.At) &&
					event.MonotonicOffsetNS > a.OffsetNS && event.MonotonicOffsetNS <= b.OffsetNS
			})
			if e != nil {
				return nil, e
			}
		}
		if d.Fallback != nil || d.Inbound != nil || d.Alert != nil {
			out[id] = d
		}
	}
	return out, ctx.Err()
}

func matchesFallback(e protocol.Event, samples []history.Sample, q history.SustainedFallback) bool {
	if e.Path == nil || e.Path.Current != protocol.PathTypeDERP || !e.ObservedAt.After(q.Direct) || e.ObservedAt.After(q.FirstRelay) {
		return false
	}
	for i := 1; i < len(samples); i++ {
		a, b := samples[i-1], samples[i]
		if b.At.Equal(q.FirstRelay) {
			return a.At.Equal(q.Direct) && history.Kind(e.Path.Previous) == a.Kind && e.MonotonicOffsetNS > a.OffsetNS && e.MonotonicOffsetNS <= b.OffsetNS
		}
	}
	return false
}
