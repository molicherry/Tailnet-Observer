package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// RecentQuality reads exactly two frames and a bounded hour of diagnostics
// per writer, independent of peer count. Callers recheck the grant and project
// only targets still visible in the same private snapshot before responding.
func (s *Store) RecentQuality(ctx context.Context, ns protocol.NamespaceBinding, agent string, at, now time.Time) (map[string]history.Quality, error) {
	if !ingest.CoreCollector(agent) || at.IsZero() || at.After(now.Add(history.MaxLead)) {
		return nil, nil
	}
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin quality read: %w", err)
	}
	window := probeWindow{ns: ns, agent: agent}
	out, err := recentTraffic(ctx, tx, ns.Key(), agent, at, &window)
	if err == nil {
		samples, limited, readErr := loadProbeSamples(ctx, tx, ns.Key(), agent, "", now.Add(-time.Hour), now, window.observe)
		err = readErr
		groups := make(map[string][]ingest.ProbeFields)
		for _, p := range samples {
			if !p.At.After(at) {
				groups[p.Peer] = append(groups[p.Peer], p)
			}
		}
		for peer, probes := range groups {
			q := out[peer]
			q.Probes = history.SummarizeProbes(probes, limited)
			q.IntervalProbes = window.results(peer, q)
			out[peer] = q
		}
	}
	if closeErr := tx.Rollback(); closeErr != nil && !errors.Is(closeErr, sql.ErrTxDone) {
		err = errors.Join(err, fmt.Errorf("close quality read: %w", closeErr))
	}
	if err != nil {
		return nil, err
	}
	return out, ctx.Err()
}

func recentTraffic(ctx context.Context, tx *sql.Tx, ns, agent string, at time.Time, window *probeWindow) (map[string]history.Quality, error) {
	rows, err := tx.QueryContext(ctx, `SELECT f.captured_ns,b.received_ns,f.monotonic_ns,f.session_id,f.sequence,
 f.boot_id,f.gap_before,f.state_digest IS NULL,f.event_count,coalesce(f.core_source,''),f.event_gap,f.core_counters,f.passive
 FROM link_frames f JOIN batches b USING(agent_id,session_id,sequence)
 WHERE f.agent_id=? AND f.namespace=? AND f.captured_ns BETWEEN ? AND ?
 ORDER BY f.captured_ns DESC,f.id DESC LIMIT 3`, agent, ns, at.Add(-history.Lifetime).UnixNano(), at.UnixNano())
	if err != nil {
		return nil, fmt.Errorf("query latest counters: %w", err)
	}
	defer rows.Close()
	out := map[string]history.Quality{}
	var samples [2]history.Sample
	var raw [2]map[string]json.RawMessage
	var passive map[string]protocol.PassiveInterval
	count := 0
	for rows.Next() {
		var atNS, received int64
		var data, evidence []byte
		var p history.Sample
		if err := rows.Scan(&atNS, &received, &p.OffsetNS, &p.Session, &p.Sequence, &p.Boot, &p.GapBefore, &p.Omitted,
			&p.EventCount, &p.CoreSource, &p.EventGap, &data, &evidence); err != nil {
			return nil, fmt.Errorf("read latest counters: %w", err)
		}
		// Equal timestamps are ambiguous, including a tie on the earlier frame.
		if count == 2 {
			if samples[0].At.UnixNano() == atNS {
				return out, nil
			}
			break
		}
		if count == 0 && atNS != at.UnixNano() || p.Omitted || p.CoreSource == "" || len(data) == 0 {
			return out, nil
		}
		p.At = time.Unix(0, atNS).UTC()
		p.Received = time.Unix(0, received).UTC()
		// A counter exists only for a visible non-expired peer. No path attribution
		// is needed for the sum over all encrypted transport families.
		p.Kind = history.Unknown
		samples[1-count] = p
		if count == 0 && len(evidence) != 0 && json.Unmarshal(evidence, &passive) != nil {
			return nil, ErrInvalid
		}
		if json.Unmarshal(data, &raw[1-count]) != nil {
			return nil, ErrInvalid
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate latest counters: %w", err)
	}
	if count != 2 {
		return out, nil
	}
	window.start, window.end = samples[0], samples[1]
	for peer, newer := range raw[1] {
		older, ok := raw[0][peer]
		if !ok {
			continue
		}
		a, err := unpackCounters(older)
		if err != nil {
			return nil, err
		}
		b, err := unpackCounters(newer)
		if err != nil {
			return nil, err
		}
		samples[0].Counters, samples[1].Counters = &a, &b
		delta, err := history.LatestTraffic(ctx, samples[0], samples[1])
		if err != nil {
			return nil, err
		}
		if delta != nil {
			q := history.Quality{Traffic: delta}
			if p, ok := passive[peer]; ok && p.EndsAt(samples[1].OffsetNS) {
				q.Passive = history.LatestPassive(&p, samples[0].OffsetNS)
			}
			out[peer] = q
		}
	}
	return out, nil
}
