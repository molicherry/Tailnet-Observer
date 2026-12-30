package storage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// DeliveryWindow is private receipt evidence (ADR-0129). Only these two
// wall clocks and the observed ordering leave the storage boundary.
type DeliveryWindow struct {
	ServerTime time.Time       `json:"server_time"`
	Samples    []DeliveryPoint `json:"samples"`
}

type DeliveryPoint struct {
	SampledAt  time.Time `json:"sampled_at"`
	ReceivedAt time.Time `json:"received_at"`
	Relation   string    `json:"relation"`
}

type deliveryFrame struct {
	at, received, offset, sequence int64
	session, boot                  string
	gap                            bool
}

func (f deliveryFrame) relationTo(prev deliveryFrame) string {
	switch {
	case f.session == "" || f.boot == "" || prev.session == "" || prev.boot == "":
		return "unknown"
	case f.session != prev.session || f.boot != prev.boot:
		return "session"
	case f.gap:
		return "gap"
	case f.at <= prev.at || f.received <= prev.received || f.offset <= prev.offset || f.sequence <= prev.sequence:
		return "unordered"
	default:
		// A backlog may also advance both timestamps. This makes no claim
		// about freshness, sampling frequency, or the absence of drops.
		return "advanced"
	}
}

// RecentDeliveries selects at most four retained snapshots, never the
// latest four attempts at HTTP delivery. Use a single read view. The index
// starts with (agent_id, namespace, captured_ns) and batches has a matching
// primary key. No event, peer, snapshot body or clock estimate is loaded.
func (s *Store) RecentDeliveries(parent context.Context, ns protocol.NamespaceBinding, agent string, now time.Time) (DeliveryWindow, error) {
	if ingest.Target(ns) == nil || !ingest.ValidID(agent) || now.IsZero() {
		return DeliveryWindow{}, ErrLinkUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	rows, err := s.reader.QueryContext(ctx, `SELECT f.captured_ns,b.received_ns,f.monotonic_ns,f.session_id,f.sequence,f.boot_id,f.gap_before
		FROM link_frames AS f INDEXED BY link_window
		CROSS JOIN batches AS b USING(agent_id,session_id,sequence)
		WHERE f.agent_id=? AND f.namespace=? AND f.captured_ns>=? AND f.captured_ns<=?
		AND EXISTS (SELECT 1 FROM agents CROSS JOIN server_tailnet
			WHERE agent_id=? AND instance_id=? AND node_id=? AND tailnet_id=? AND snapshot IS NOT NULL)
		ORDER BY f.captured_ns DESC,f.id DESC LIMIT 4`, agent, ns.Key(), now.Add(-frameRetention).UnixNano(), now.UnixNano(),
		agent, ns.InstanceID, ns.LocalNodeID, ns.TailnetID)
	if err != nil {
		return DeliveryWindow{}, fmt.Errorf("query private report times: %w", err)
	}
	defer rows.Close()
	list := make([]deliveryFrame, 0, 4)
	for rows.Next() {
		var f deliveryFrame
		if err := rows.Scan(&f.at, &f.received, &f.offset, &f.session, &f.sequence, &f.boot, &f.gap); err != nil {
			return DeliveryWindow{}, fmt.Errorf("read private report times: %w", err)
		}
		if f.at <= 0 || f.received <= 0 || f.received > now.UnixNano() || f.offset < 0 || f.sequence <= 0 {
			return DeliveryWindow{}, ErrLinkUnavailable
		}
		list = append(list, f)
	}
	if err := rows.Err(); err != nil {
		return DeliveryWindow{}, fmt.Errorf("finish private report times: %w", err)
	}
	slices.Reverse(list)
	out := DeliveryWindow{ServerTime: now.UTC(), Samples: make([]DeliveryPoint, 0, len(list))}
	for i, f := range list {
		relation := "first"
		if i > 0 {
			relation = f.relationTo(list[i-1])
		}
		out.Samples = append(out.Samples, DeliveryPoint{SampledAt: time.Unix(0, f.at).UTC(), ReceivedAt: time.Unix(0, f.received).UTC(), Relation: relation})
	}
	return out, nil
}
