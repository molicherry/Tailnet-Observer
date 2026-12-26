package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Only measured intervals enter v5. Even 512 maximum-length peer labels
// with 24 maximum-size timing samples each fit the column's hard bound.
func packPassive(core *protocol.CoreSnapshot) (*string, error) {
	var values map[string]*protocol.PassiveInterval
	for peer, p := range core.Peers {
		if p.Passive != nil {
			if values == nil {
				values = make(map[string]*protocol.PassiveInterval)
			}
			values[peer] = p.Passive
		}
	}
	if values == nil {
		return nil, nil
	}
	data, err := json.Marshal(values)
	if err != nil || len(data) > 256<<10 {
		return nil, ErrInvalid
	}
	s := string(data)
	return &s, nil
}

// Private v4 encoding per peer: generation, intervening change count and
// tx/rx bytes then tx/rx packets for each family in protocol.CorePaths order.
// Keep uint64 as JSON array elements: SQLite never casts an individual
// counter to a signed INTEGER or floating point value.
func packCounters(core *protocol.CoreSnapshot, events []protocol.Event) (string, error) {
	changes := make(map[string]uint64)
	for _, e := range events {
		if e.Event != protocol.EventProbeCompleted {
			changes[e.TargetNodeID]++
		}
	}
	out := make(map[string][18]uint64, len(core.Peers))
	for id, p := range core.Peers {
		row := [18]uint64{p.Generation, changes[id]}
		for i, k := range protocol.CorePaths() {
			c := p.Paths[k]
			pos := 2 + i*4
			row[pos], row[pos+1], row[pos+2], row[pos+3] = c.TxBytes, c.RxBytes, c.TxPackets, c.RxPackets
		}
		out[id] = row
	}
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > 256<<10 {
		return "", ErrInvalid
	}
	return string(raw), nil
}

func unpackCounters(data []byte) (history.CounterFrame, error) {
	var v []uint64
	if json.Unmarshal(data, &v) != nil || len(v) != 18 || v[0] == 0 || v[1] > ingest.MaxCoreChanges {
		return history.CounterFrame{}, ErrInvalid
	}
	f := history.CounterFrame{Generation: v[0], Changes: v[1]}
	for i := range f.Paths {
		p := 2 + 4*i
		f.Paths[i] = protocol.PathCounters{TxBytes: v[p], RxBytes: v[p+1], TxPackets: v[p+2], RxPackets: v[p+3]}
	}
	return f, nil
}

// Use the same visibility and read transaction as the history frames.
// Only project a bounded list of selection changes, never raw event JSON.
func loadCoreEvents(ctx context.Context, tx *sql.Tx, namespace, agent, peer string, start, end time.Time) ([]history.CoreChange, error) {
	rows, err := tx.QueryContext(ctx, `SELECT e.payload FROM link_frames f
		JOIN events e ON e.agent_id=f.agent_id AND e.session_id=f.session_id
			AND e.sequence BETWEEN f.sequence-f.event_count+1 AND f.sequence
		JOIN batches b ON b.agent_id=f.agent_id AND b.session_id=f.session_id AND b.sequence=f.sequence
		WHERE f.agent_id=? AND f.namespace=? AND f.core_source IS NOT NULL AND f.event_count>0
			AND f.captured_ns>=? AND f.captured_ns<=? AND f.captured_ns-b.received_ns<=?
			AND e.core_observed_ns BETWEEN ? AND ?
			AND e.quarantined=0 AND json_extract(e.payload,'$.target_node_id')=?
			AND json_extract(e.payload,'$.event')<>'probe.completed'
		ORDER BY e.core_observed_ns DESC,f.id DESC,e.sequence DESC LIMIT ?`,
		agent, namespace, start.UnixNano(), end.Add(ingest.MaxCoreEventAge).UnixNano(), history.MaxLead.Nanoseconds(),
		start.UnixNano(), end.UnixNano(), peer, history.MaxChanges+1)
	if err != nil {
		return nil, fmt.Errorf("query core events: %w", err)
	}
	defer rows.Close()
	var out []history.CoreChange
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("read core event: %w", err)
		}
		var e protocol.Event
		if json.Unmarshal(raw, &e) != nil || e.AgentID != agent || e.TargetNodeID != peer || !ingest.ValidSelectionEvent(e) {
			return nil, ErrInvalid
		}
		if e.ObservedAt.Before(start) || e.ObservedAt.After(end) {
			continue
		}
		out = append(out, history.CoreChange{At: e.ObservedAt, Previous: e.Path.Previous, Current: e.Path.Current, Event: e.Event,
			PreviousRelay: e.Path.PreviousRelay, CurrentRelay: e.Path.CurrentRelay})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate core events: %w", err)
	}
	slices.Reverse(out)
	return out, nil
}
