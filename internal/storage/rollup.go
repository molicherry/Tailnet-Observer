package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
)

// A timestamp can only change its own hour and the two adjacent intervals
// shorter than a sampling lifetime. Replacing a pending row issues a new
// generation, so an in-flight read can never publish a stale calculation.
func markHours(ctx context.Context, tx *sql.Tx, agent, ns string, at time.Time) error {
	first := at.Add(-history.Lifetime).Truncate(time.Hour)
	last := at.Add(history.Lifetime).Truncate(time.Hour)
	for h := first; !h.After(last); h = h.Add(time.Hour) {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO link_pending(agent_id,namespace,hour_s) VALUES(?,?,?)`, agent, ns, h.Unix()); err != nil {
			return fmt.Errorf("queue link hour: %w", err)
		}
	}
	return nil
}

type pendingHour struct {
	agent, namespace string
	second, revision int64
}

type hourSummary struct {
	Totals      history.Durations `json:"d"`
	Samples     int               `json:"s"`
	ClockLead   int               `json:"l,omitempty"`
	Excluded    int               `json:"x,omitempty"`
	Limited     bool              `json:"b,omitempty"`
	ChangeCount int               `json:"n,omitempty"`
	Changes     []history.Change  `json:"c,omitempty"`
}

type minuteRun struct {
	Count  int               `json:"n"`
	Values history.Durations `json:"d"`
}

const maxHourFrames = 512
const maxHourPeers = 512
const maxHourBytes = 4 << 20

type archivedFrame struct {
	sample   history.Sample
	states   map[string]history.Kind
	seen     map[string]int64
	counters map[string]history.CounterFrame
}

// Read a complete source frame once and share it across peer reductions.
// Retain absences as breaks instead of joining over invisibility gaps.
func (s *Store) hourFrames(ctx context.Context, h pendingHour) ([]archivedFrame, map[string]bool, bool, error) {
	start := time.Unix(h.second, 0).UTC()
	rows, err := s.reader.QueryContext(ctx, `SELECT f.captured_ns,b.received_ns,f.monotonic_ns,f.session_id,f.sequence,
 f.boot_id,f.gap_before,f.state_digest IS NULL,coalesce(s.states,'{}'),f.observed,f.event_count,
 coalesce(f.core_source,''),f.event_gap,f.core_counters
 FROM link_frames f JOIN batches b USING(agent_id,session_id,sequence)
 LEFT JOIN link_states s ON s.digest=f.state_digest
 WHERE f.agent_id=? AND f.namespace=? AND f.captured_ns>=? AND f.captured_ns<=?
 ORDER BY f.captured_ns,f.id LIMIT ?`, h.agent, h.namespace, start.Add(-history.Lifetime).UnixNano(), start.Add(time.Hour+history.Lifetime).UnixNano(), maxHourFrames+1)
	if err != nil {
		return nil, nil, false, err
	}
	defer rows.Close()
	peers := make(map[string]bool)
	var frames []archivedFrame
	var size int
	for rows.Next() {
		var f archivedFrame
		var at, recv int64
		var states, seen, counters []byte
		p := &f.sample
		if err := rows.Scan(&at, &recv, &p.OffsetNS, &p.Session, &p.Sequence, &p.Boot, &p.GapBefore, &p.Omitted, &states, &seen, &p.EventCount, &p.CoreSource, &p.EventGap, &counters); err != nil {
			return nil, nil, false, err
		}
		size += len(states) + len(seen) + len(counters)
		if len(frames) == maxHourFrames || size > maxHourBytes {
			return nil, nil, true, nil
		}
		if err := json.Unmarshal(states, &f.states); err != nil {
			return nil, nil, false, err
		}
		if err := json.Unmarshal(seen, &f.seen); err != nil {
			return nil, nil, false, err
		}
		if len(counters) > 0 {
			var entries map[string]json.RawMessage
			if err := json.Unmarshal(counters, &entries); err != nil {
				return nil, nil, false, err
			}
			f.counters = make(map[string]history.CounterFrame, len(entries))
			for id, data := range entries {
				value, err := unpackCounters(data)
				if err != nil {
					return nil, nil, false, err
				}
				f.counters[id] = value
			}
		}
		for peer := range f.states {
			peers[peer] = true
		}
		if len(peers) > maxHourPeers {
			return nil, nil, true, nil
		}
		p.At, p.Received = time.Unix(0, at).UTC(), time.Unix(0, recv).UTC()
		frames = append(frames, f)
	}
	return frames, peers, false, rows.Err()
}

func reduceHour(ctx context.Context, h pendingHour, frames []archivedFrame, peers map[string]bool) (string, string, error) {
	start := time.Unix(h.second, 0).UTC()
	summary := make(map[string]hourSummary)
	detail := make(map[string][]minuteRun)
	samples := make([]history.Sample, len(frames))
	for id := range peers {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		for i, f := range frames {
			samples[i] = f.sample
			samples[i].Kind = f.states[id]
			if counter, ok := f.counters[id]; ok {
				samples[i].Counters = &counter
			}
			if at, ok := f.seen[id]; ok {
				samples[i].Observed = time.Unix(0, at).UTC()
			}
		}
		r, err := history.BuildWindow(ctx, samples, start, start.Add(time.Hour), false, true)
		if err != nil {
			return "", "", err
		}
		if r.Samples == 0 && r.Excluded == 0 && r.Totals[history.Gap] == time.Hour.Milliseconds() {
			continue
		}
		summary[id] = hourSummary{r.Totals, r.Samples, r.ClockLead, r.Excluded, r.Limited, r.ChangeCount, r.Changes}
		var runs []minuteRun
		for _, b := range r.Minutes {
			if n := len(runs); n > 0 && maps.Equal(runs[n-1].Values, b) {
				runs[n-1].Count++
				continue
			}
			runs = append(runs, minuteRun{1, b})
		}
		detail[id] = runs
	}
	a, err := json.Marshal(summary)
	if err != nil {
		return "", "", err
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return "", "", err
	}
	if len(a)+len(b) > maxHourBytes {
		return "null", "null", nil
	}
	return string(a), string(b), nil
}

// Replace only the exact revision read by the worker. If another frame
// arrived, the newer pending revision keeps the old hour hidden on reads.
func (s *Store) publishHour(ctx context.Context, h pendingHour, summary, minutes string) error {
	return transact(ctx, s.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM link_pending WHERE revision=? AND namespace=? AND agent_id=? AND hour_s=?`, h.revision, h.namespace, h.agent, h.second)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil || count == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO link_rollups(agent_id,namespace,hour_s,revision,summary,minutes)
    VALUES(?,?,?,?,?,?) ON CONFLICT(agent_id,namespace,hour_s) DO UPDATE SET
    revision=excluded.revision,summary=excluded.summary,minutes=excluded.minutes`,
			h.agent, h.namespace, h.second, h.revision, summary, minutes)
		return err
	})
}

func (s *Store) rebuildHour(ctx context.Context, now time.Time) (bool, error) {
	var h pendingHour
	err := s.reader.QueryRowContext(ctx, `SELECT agent_id,namespace,hour_s,revision FROM link_pending
   WHERE hour_s<=? ORDER BY hour_s,revision LIMIT 1`, now.Add(-time.Hour-history.Lifetime).Unix()).Scan(&h.agent, &h.namespace, &h.second, &h.revision)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	summary, minutes := "null", "null"
	if !time.Unix(h.second, 0).Before(now.Add(-frameRetention)) {
		frames, peers, limited, err := s.hourFrames(ctx, h)
		if err != nil {
			return false, err
		}
		if !limited {
			summary, minutes, err = reduceHour(ctx, h, frames, peers)
			if err != nil {
				return false, err
			}
		}
	}
	return true, s.publishHour(ctx, h, summary, minutes)
}

func (s *Store) expireHistory(ctx context.Context, now time.Time) error {
	return transact(ctx, s.db, func(tx *sql.Tx) error {
		if err := pruneFrames(ctx, tx, 0, now.Add(-frameRetention).UnixNano()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM link_rollups WHERE (agent_id,namespace,hour_s) IN
   (SELECT agent_id,namespace,hour_s FROM link_rollups WHERE hour_s<? ORDER BY hour_s LIMIT 64)`, now.Add(-history.Retention).Truncate(time.Hour).Unix()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE link_rollups SET minutes=NULL WHERE (agent_id,namespace,hour_s) IN
   (SELECT agent_id,namespace,hour_s FROM link_rollups WHERE minutes IS NOT NULL AND hour_s<? ORDER BY hour_s LIMIT 64)`, now.Add(-history.MinuteRetention).Truncate(time.Hour).Unix())
		return err
	})
}

// MaintainHistory processes closed hours outside ingest transactions. Caller
// owns the worker, cancellation and a fixed-code error notification.
func (s *Store) MaintainHistory(ctx context.Context, warn func()) {
	done := make(chan struct{})
	go func() { defer close(done); s.watchDisk(ctx) }()
	defer func() { <-done }()
	timer := time.NewTimer(0)
	defer timer.Stop()
	var nextExpiry time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		now := time.Now().UTC()
		step, cancel := context.WithTimeout(ctx, 5*time.Second)
		var err error
		if !now.Before(nextExpiry) {
			err = s.expireHistory(step, now)
			if err == nil {
				nextExpiry = now.Add(20 * time.Second)
			}
		}
		more := false
		if err == nil {
			more, err = s.rebuildHour(step, now)
		}
		cancel()
		delay := 10 * time.Second
		if err != nil {
			if ctx.Err() == nil && warn != nil {
				warn()
			}
			delay = time.Minute
		} else if more {
			delay = 200 * time.Millisecond
		}
		timer.Reset(delay)
	}
}

func readArchive(ctx context.Context, tx *sql.Tx, ns, agent, peer string, start, end, now time.Time) (history.Report, error) {
	r := history.Report{Aggregated: true, Start: start.UTC(), End: end.UTC(), Totals: history.Durations{}, Changes: []history.Change{}, Minutes: []history.Durations{}}
	for cursor := start; cursor.Before(end); cursor = cursor.Add(time.Hour) {
		r.Hours = append(r.Hours, history.Durations{history.Gap: time.Hour.Milliseconds()})
	}
	label := `$."` + peer + `"`
	rows, err := tx.QueryContext(ctx, `SELECT r.hour_s,json_extract(r.summary,?),
  CASE WHEN r.hour_s=? THEN json_extract(r.minutes,?) END,r.summary='null'
  FROM link_rollups r WHERE r.agent_id=? AND r.namespace=? AND r.hour_s>=? AND r.hour_s<?
  AND NOT EXISTS(SELECT 1 FROM link_pending p WHERE p.agent_id=r.agent_id AND p.namespace=r.namespace AND p.hour_s=r.hour_s)
  ORDER BY r.hour_s`, label, end.Add(-time.Hour).Unix(), label, agent, ns, start.Unix(), end.Unix())
	if err != nil {
		return history.Report{}, fmt.Errorf("read link archive: %w", err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var second int64
		var raw, minutes []byte
		var limited bool
		if err := rows.Scan(&second, &raw, &minutes, &limited); err != nil {
			return history.Report{}, err
		}
		if limited {
			r.Limited = true
			continue
		}
		if len(raw) == 0 {
			continue
		}
		var b hourSummary
		if err := json.Unmarshal(raw, &b); err != nil {
			return history.Report{}, err
		}
		i := int((second - start.Unix()) / 3600)
		if i < 0 || i >= len(r.Hours) || !validDurations(b.Totals, time.Hour) || b.Samples < 0 || b.ChangeCount < len(b.Changes) {
			return history.Report{}, errors.New("invalid archive bucket")
		}
		count++
		r.Hours[i] = b.Totals
		r.Samples += b.Samples
		r.Excluded += b.Excluded
		r.ClockLead += b.ClockLead
		r.Limited = r.Limited || b.Limited
		r.ChangeCount += b.ChangeCount
		for _, change := range b.Changes {
			if change.Previous.Before(start) {
				r.ChangeCount--
				continue
			}
			r.Changes = append(r.Changes, change)
		}
		if len(r.Changes) > history.MaxChanges {
			r.Changes = r.Changes[len(r.Changes)-history.MaxChanges:]
		}
		if i == len(r.Hours)-1 && len(minutes) > 0 && !end.Add(-time.Hour).Before(now.Add(-history.MinuteRetention)) {
			var runs []minuteRun
			if err := json.Unmarshal(minutes, &runs); err != nil {
				return history.Report{}, err
			}
			for _, run := range runs {
				if run.Count < 1 || run.Count > 60-len(r.Minutes) || !validDurations(run.Values, time.Minute) {
					return history.Report{}, errors.New("invalid archive minute")
				}
				for range run.Count {
					r.Minutes = append(r.Minutes, run.Values)
				}
			}
			if len(r.Minutes) != 60 {
				return history.Report{}, errors.New("incomplete archive minute set")
			}
		}
	}
	if err := rows.Err(); err != nil {
		return history.Report{}, err
	}
	if count != len(r.Hours) {
		r.Limited = true
	}
	for _, b := range r.Hours {
		for k, ms := range b {
			r.Totals[k] += ms
		}
	}
	return r, nil
}

func validDurations(d history.Durations, width time.Duration) bool {
	var total int64
	for k, n := range d {
		switch k {
		case history.Gap, history.Unknown, history.ActiveUnknown, history.Idle, history.Direct4, history.Direct6, history.PeerRelay, history.DERP, history.Mixed:
		default:
			return false
		}
		if n < 0 || n > width.Milliseconds() {
			return false
		}
		total += n
	}
	return total == width.Milliseconds()
}
