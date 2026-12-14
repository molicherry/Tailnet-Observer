package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Ingest accepts a batch from the authenticated, allowlisted Server handler.
// The batch sequence is the final event sequence or, for a snapshot-only
// heartbeat, a sequence of its own. Only a committed transaction receives ACK.
func (s *Store) Ingest(ctx context.Context, b *protocol.TelemetryBatch) (protocol.BatchAck, error) {
	received := time.Now().UTC()
	if err := ctx.Err(); err != nil {
		return protocol.BatchAck{}, err
	}
	digest, err := checkBatch(b)
	if err != nil {
		return protocol.BatchAck{}, err
	}
	frame, err := prepareFrame(b, received)
	if err != nil {
		return protocol.BatchAck{}, err
	}
	key := b.IdempotencyKey
	ack := protocol.BatchAck{
		SchemaVersion:   protocol.CurrentSchemaVersion,
		BatchID:         b.BatchID,
		IdempotencyKey:  key,
		AckedThroughSeq: key.Sequence,
	}
	err = transact(ctx, s.db, func(tx *sql.Tx) error {
		if err := verifyBinding(ctx, tx, key.AgentID, key.InstanceID, b.Node.Binding); err != nil {
			return err
		}
		var existing string
		err := tx.QueryRowContext(ctx, `SELECT digest FROM batches
			WHERE agent_id=? AND session_id=? AND sequence=?`, key.AgentID, key.SessionID, key.Sequence).Scan(&existing)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read batch receipt: %w", err)
		}
		switch protocol.CheckIdempotency(existing, digest) {
		case protocol.IdempotencyOutcomeConflict:
			return ErrConflict
		case protocol.IdempotencyOutcomeDuplicate:
			ack.DuplicateCount = len(b.Events)
			return nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO batches(agent_id,session_id,sequence,digest,sent_at,received_ns)
			VALUES(?,?,?,?,?,?)`, key.AgentID, key.SessionID, key.Sequence, digest, b.SentAt.UTC().Format(time.RFC3339Nano), received.UnixNano()); err != nil {
			return fmt.Errorf("persist batch receipt: %w", err)
		}
		// Classify timestamps independently of delivery delay. No clock offset
		// can be inferred from sent_at or observed_at alone (T77).
		clock := protocol.NewClockEstimator(nil, protocol.DefaultClockConfig())
		observed := b.SentAt
		quarantined := clock.EvaluateEventTime(observed, received, 0).Quarantined
		if len(b.Events) == 0 {
			// The SDK refreshes sent_at on every attempt. Use the immutable
			// capture time for queued Lite snapshots and preserve sent_at as
			// the legacy fallback. Invalid timestamps roll back the receipt.
			if quarantined {
				return ErrInvalid
			}
			if d := b.Node.LatestDiagnostic; b.Node.AgentMode == protocol.AgentModeLite && d != nil {
				observed = d.CapturedAt
				if clock.EvaluateEventTime(observed, received, d.MonotonicOffsetNS).Quarantined {
					return ErrInvalid
				}
			}
		}
		for i := range b.Events {
			event := &b.Events[i]
			observed = event.ObservedAt
			quarantined = clock.EvaluateEventTime(observed, received, event.MonotonicOffsetNS).Quarantined
			duplicate, err := recordEvent(ctx, tx, key.AgentID, event, received, quarantined)
			if err != nil {
				return err
			}
			switch {
			case duplicate:
				ack.DuplicateCount++
			case quarantined:
				ack.QuarantinedCount++
			default:
				ack.AcceptedCount++
			}
		}
		if err := recordFrame(ctx, tx, b, frame, received); err != nil {
			return err
		}
		if quarantined || (frame != nil && observed.Sub(received) > history.MaxLead) {
			// Preserve raw evidence and the receipt, but exclude an untrusted
			// time from live state. Receipts never depend on the client clock.
			return nil
		}
		return publishSnapshot(ctx, tx, b, observed, received)
	})
	if err != nil {
		return protocol.BatchAck{}, err
	}
	sent := time.Now().UTC()
	ack.ServerTime = &sent
	if b.ClockExchange != nil && !b.ClockExchange.T1.IsZero() {
		ack.ClockExchange = &protocol.ClockExchangeWire{T1: b.ClockExchange.T1, T2: received, T3: sent}
	}
	return ack, nil
}

// Within a session, neither sequence nor observation time may regress.
// A new session needs a newer observation; a retired one is history only.
func publishSnapshot(ctx context.Context, tx *sql.Tx, b *protocol.TelemetryBatch, observed, received time.Time) error {
	raw, err := json.Marshal(b.Node)
	if err != nil {
		return fmt.Errorf("encode snapshot: %w", err)
	}
	k := b.IdempotencyKey
	_, err = tx.ExecContext(ctx, `
		UPDATE agents SET snapshot=@snapshot, session_id=@session, last_sequence=@seq,
			observed_ns=@observed, received_ns=@received
		WHERE agent_id=@agent AND (
			snapshot IS NULL OR
			(session_id=@session AND last_sequence < @seq AND observed_ns <= @observed) OR
			(session_id<>@session AND observed_ns < @observed AND NOT EXISTS (
				SELECT 1 FROM retired_sessions WHERE agent_id=@agent AND session_id=@session
			))
		)`,
		sql.Named("snapshot", raw), sql.Named("session", k.SessionID), sql.Named("seq", k.Sequence),
		sql.Named("observed", observed.UnixNano()), sql.Named("received", received.UnixNano()), sql.Named("agent", k.AgentID))
	if err != nil {
		return fmt.Errorf("update snapshot: %w", err)
	}
	return nil
}

func checkBatch(b *protocol.TelemetryBatch) (string, error) {
	if b == nil || b.SentAt.IsZero() || b.Validate() != nil || b.IdempotencyKey.Sequence > math.MaxInt64 {
		return "", ErrInvalid
	}
	key, binding := b.IdempotencyKey, b.Node.Binding
	var previous uint64
	for _, event := range b.Events {
		if event.InstanceID != key.InstanceID || event.SessionID != key.SessionID ||
			(event.AgentID != "" && event.AgentID != key.AgentID) || event.TailnetID != binding.TailnetID ||
			event.SourceNodeID != binding.NodeID {
			return "", ErrConflict
		}
		if event.Sequence <= previous {
			return "", ErrInvalid
		}
		previous = event.Sequence
	}
	if previous != 0 && previous != key.Sequence {
		return "", ErrInvalid
	}

	digest, err := b.ComputeContentDigest()
	if err != nil || (b.PayloadSHA256 != "" && b.PayloadSHA256 != digest) {
		return "", ErrInvalid
	}
	return digest, nil
}

// Batches can overlap after queue growth or an interrupted acknowledgement.
// Detect conflicting event reuse even when the outer batch key is different.
func recordEvent(ctx context.Context, tx *sql.Tx, agentID string, e *protocol.Event, received time.Time, quarantined bool) (bool, error) {
	raw, err := json.Marshal(e)
	if err != nil {
		return false, fmt.Errorf("encode event: %w", err)
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO events(agent_id,session_id,sequence,received_ns,quarantined,payload)
		VALUES(?,?,?,?,?,?) ON CONFLICT(agent_id,session_id,sequence) DO NOTHING`,
		agentID, e.SessionID, e.Sequence, received.UnixNano(), quarantined, raw)
	if err != nil {
		return false, fmt.Errorf("persist event: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check persisted event: %w", err)
	}
	if n == 1 {
		return false, nil
	}
	var prior []byte
	if err := tx.QueryRowContext(ctx, `SELECT payload FROM events WHERE agent_id=? AND session_id=? AND sequence=?`,
		agentID, e.SessionID, e.Sequence).Scan(&prior); err != nil {
		return false, fmt.Errorf("read duplicate event: %w", err)
	}
	if !bytes.Equal(prior, raw) {
		return false, ErrConflict
	}
	return true, nil
}
