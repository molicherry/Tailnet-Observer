package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// ActivityEvidence is an allowlist. Never serialize the original event
// envelope, its attributes, session, sequence or counter generation.
type ActivityEvidence struct {
	At            time.Time          `json:"at"`
	Target        string             `json:"target"`
	Event         protocol.EventType `json:"event"`
	Severity      protocol.Severity  `json:"severity"`
	Previous      protocol.PathType  `json:"previous,omitempty"`
	Current       protocol.PathType  `json:"current,omitempty"`
	PreviousRelay string             `json:"previous_relay,omitempty"`
	CurrentRelay  string             `json:"current_relay,omitempty"`
	Method        string             `json:"method,omitempty"`
	Outcome       string             `json:"outcome,omitempty"`
}

type RecentActivity struct {
	Items   []ActivityEvidence `json:"items"`
	Limited bool               `json:"limited"`
}

// ActivityForVisiblePeers reads the previous hour of the current writer's
// core journal in one SQLite statement. Restrict visibility before LIMIT:
// removed peers and the receiver must not affect counts or truncation.
// Different frames may reference the same stored event after an ACK retry.
func (s *Store) ActivityForVisiblePeers(ctx context.Context, ns protocol.NamespaceBinding, agent string, peers []string, at, now time.Time) (*RecentActivity, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !ingest.CoreCollector(agent) || at.IsZero() || at.After(now.Add(history.MaxLead)) {
		return nil, nil
	}
	result := &RecentActivity{Items: []ActivityEvidence{}}
	start := now.Add(-time.Hour)
	if len(peers) == 0 || at.Before(start) {
		return result, nil
	}
	visible := make(map[string]bool, len(peers))
	for _, peer := range peers {
		if !ingest.ValidID(peer) || peer == ns.LocalNodeID || peer == ns.ServerNodeID || visible[peer] {
			return nil, ErrInvalid
		}
		visible[peer] = true
	}
	ids, err := json.Marshal(peers)
	if err != nil {
		return nil, fmt.Errorf("encode event audience: %w", err)
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT e.core_observed_ns,e.payload,e.session_id,e.sequence,f.core_source FROM link_frames f
		JOIN events e ON e.agent_id=f.agent_id AND e.session_id=f.session_id
			AND e.sequence BETWEEN f.sequence-f.event_count+1 AND f.sequence
		JOIN batches b ON b.agent_id=f.agent_id AND b.session_id=f.session_id AND b.sequence=f.sequence
		WHERE f.agent_id=? AND f.namespace=? AND f.core_source IS NOT NULL AND f.event_count>0
			AND f.captured_ns BETWEEN ? AND ? AND f.captured_ns-b.received_ns<=?
			AND e.core_observed_ns>=? AND e.core_observed_ns<? AND e.quarantined=0
			AND json_extract(e.payload,'$.target_node_id') IN (SELECT value FROM json_each(?))
			AND (json_extract(e.payload,'$.event')<>'probe.completed' OR json_extract(e.payload,'$.attributes.outcome')='timeout')
		GROUP BY e.agent_id,e.session_id,e.sequence
		ORDER BY e.core_observed_ns DESC,e.session_id DESC,e.sequence DESC LIMIT ?`,
		agent, ns.Key(), start.UnixNano(), at.UnixNano(), history.MaxLead.Nanoseconds(),
		start.UnixNano(), now.UnixNano(), string(ids), history.MaxChanges+1)
	if err != nil {
		return nil, fmt.Errorf("query recent activity: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		if len(result.Items) == history.MaxChanges {
			result.Limited = true
			break
		}
		var stamp int64
		var raw []byte
		var session, source string
		var sequence uint64
		if err := rows.Scan(&stamp, &raw, &session, &sequence, &source); err != nil {
			return nil, fmt.Errorf("read recent activity: %w", err)
		}
		var e protocol.Event
		if json.Unmarshal(raw, &e) != nil || e.AgentID != agent || e.TailnetID != ns.TailnetID || e.InstanceID != ns.InstanceID ||
			e.SessionID != session || e.Sequence != sequence || e.CounterSourceID != source ||
			e.SourceNodeID != ns.LocalNodeID || !visible[e.TargetNodeID] || !e.ObservedAt.Equal(time.Unix(0, stamp)) ||
			e.ObservedAt.After(at) || e.Confidence != protocol.ConfidenceHigh {
			return nil, ErrInvalid
		}
		row := ActivityEvidence{At: e.ObservedAt.UTC(), Target: e.TargetNodeID, Event: e.Event, Severity: e.Severity}
		if e.Event == protocol.EventProbeCompleted {
			p, ok := ingest.ProbeResult(e)
			if !ok || p.Outcome != ingest.ProbeTimeout || (p.Method == "icmp") != ingest.FullCollector(agent) {
				return nil, ErrInvalid
			}
			row.Method, row.Outcome = p.Method, p.Outcome
		} else {
			if !ingest.ValidSelectionEvent(e) {
				return nil, ErrInvalid
			}
			row.Previous, row.Current = e.Path.Previous, e.Path.Current
			row.PreviousRelay, row.CurrentRelay = e.Path.PreviousRelay, e.Path.CurrentRelay
		}
		result.Items = append(result.Items, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recent activity: %w", err)
	}
	return result, ctx.Err()
}
