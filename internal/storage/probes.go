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

const maxProbeSamples = 256

// Keep generated traffic separate from the selected application paths.
// Only a link visible in this same read transaction can be queried.
func loadProbes(ctx context.Context, tx *sql.Tx, namespace, agent, peer string, start, end time.Time) ([]ingest.ProbeFields, bool, error) {
	return loadProbeSamples(ctx, tx, namespace, agent, peer, start, end, nil)
}

// visit receives validated events while their source clock and sequence are
// still available. Only aggregate projections leave storage.
func loadProbeSamples(ctx context.Context, tx *sql.Tx, namespace, agent, peer string, start, end time.Time, visit func(protocol.Event, ingest.ProbeFields)) ([]ingest.ProbeFields, bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT e.payload FROM link_frames f
		JOIN events e ON e.agent_id=f.agent_id AND e.session_id=f.session_id
			AND e.sequence BETWEEN f.sequence-f.event_count+1 AND f.sequence
		JOIN batches b ON b.agent_id=f.agent_id AND b.session_id=f.session_id AND b.sequence=f.sequence
		WHERE f.agent_id=? AND f.namespace=? AND f.core_source IS NOT NULL AND f.event_count>0
			AND f.captured_ns>=? AND f.captured_ns<=? AND f.captured_ns-b.received_ns<=?
			AND e.core_observed_ns>=? AND e.core_observed_ns<?
			AND e.quarantined=0 AND (?='' OR json_extract(e.payload,'$.target_node_id')=?)
			AND json_extract(e.payload,'$.event')='probe.completed'
		ORDER BY e.core_observed_ns DESC,f.id DESC,e.sequence DESC LIMIT ?`,
		agent, namespace, start.UnixNano(), end.Add(ingest.MaxCoreEventAge).UnixNano(), history.MaxLead.Nanoseconds(),
		start.UnixNano(), end.UnixNano(), peer, peer, maxProbeSamples+1)
	if err != nil {
		return nil, false, fmt.Errorf("query probe samples: %w", err)
	}
	defer rows.Close()
	var samples []ingest.ProbeFields
	limited := false
	for rows.Next() {
		if len(samples) == maxProbeSamples {
			limited = true
			break
		}
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, false, fmt.Errorf("read probe sample: %w", err)
		}
		var e protocol.Event
		if json.Unmarshal(raw, &e) != nil || e.AgentID != agent || peer != "" && e.TargetNodeID != peer || e.ObservedAt.Before(start) || !e.ObservedAt.Before(end) {
			return nil, false, ErrInvalid
		}
		fields, ok := ingest.ProbeResult(e)
		if !ok {
			return nil, false, ErrInvalid
		}
		fields.Peer = e.TargetNodeID
		if visit != nil {
			visit(e, fields)
		}
		samples = append(samples, fields)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate probe samples: %w", err)
	}
	slices.Reverse(samples)
	return samples, limited, nil
}
