package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	frameRetention = 7 * 24 * time.Hour
	frameLimit     = 24576
	frameBytes     = 32 << 10
)

// A separate read-only WAL connection keeps the ingestion queue independent
// of chart reads. Only one history query can occupy the reader at a time.
func openHistoryReader(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := sqliteFile(abs)
	uri.RawQuery = "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(1000)"
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

type frame struct {
	states, observed string
	digest           []byte
}

// Keep only sanitized Lite fields. There is one state set per distinct
// visibility/activity/path combination, not one database row per peer per tick.
func prepareFrame(b *protocol.TelemetryBatch, received time.Time) (*frame, error) {
	d := b.Node.LatestDiagnostic
	if d == nil || b.Node.AgentMode != protocol.AgentModeLite || len(b.Events) != 0 ||
		d.CapturedAt.Before(received.Add(-frameRetention)) || len(b.TargetNamespaceKey) != 64 {
		return nil, nil
	}
	if _, err := hex.DecodeString(b.TargetNamespaceKey); err != nil || !ingest.ValidBatch(b) {
		return nil, nil
	}
	states := make(map[string]history.Kind, len(b.Node.Peers))
	observed := map[string]int64{}
	for _, p := range b.Node.Peers {
		k := history.Unknown
		switch p.Activity {
		case protocol.ActivityIdle:
			k = history.Idle
		case protocol.ActivityActive:
			k = history.ActiveUnknown
			if p.Observed && p.Source == protocol.SourceObserved && p.PathType != protocol.PathTypeUnknown {
				k = history.Kind(p.PathType)
				observed[p.PeerNodeID] = p.LastSeenAt.UnixNano()
			}
		}
		states[p.PeerNodeID] = k
	}
	stateJSON, err := json.Marshal(states)
	if err != nil {
		return nil, fmt.Errorf("encode history states: %w", err)
	}
	times, err := json.Marshal(observed)
	if err != nil {
		return nil, fmt.Errorf("encode history times: %w", err)
	}
	if len(stateJSON)+len(times) > frameBytes {
		return &frame{observed: "{}"}, nil // explicit break, preserve the live snapshot
	}
	digest := sha256.Sum256(stateJSON)
	return &frame{states: string(stateJSON), observed: string(times), digest: digest[:]}, nil
}

func recordFrame(ctx context.Context, tx *sql.Tx, b *protocol.TelemetryBatch, f *frame, received time.Time) error {
	if f == nil {
		return nil
	}
	if f.digest != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO link_states(digest,states) VALUES(?,?) ON CONFLICT(digest) DO NOTHING`,
			f.digest, f.states); err != nil {
			return fmt.Errorf("save link states: %w", err)
		}
	}
	k, d := b.IdempotencyKey, b.Node.LatestDiagnostic
	result, err := tx.ExecContext(ctx, `INSERT INTO link_frames(agent_id,namespace,session_id,sequence,
        boot_id,captured_ns,monotonic_ns,gap_before,state_digest,observed) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		k.AgentID, b.TargetNamespaceKey, k.SessionID, k.Sequence, d.BootID, d.CapturedAt.UnixNano(),
		d.MonotonicOffsetNS, d.OfflineCacheStatus == protocol.OfflineCacheDegradedDropped, f.digest, f.observed)
	if err != nil {
		return fmt.Errorf("save link frame: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return fmt.Errorf("read link frame index: %w", err)
	}
	return pruneFrames(ctx, tx, id-frameLimit, received.Add(-frameRetention).UnixNano())
}

func pruneFrames(ctx context.Context, tx *sql.Tx, oldestID, cutoff int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM link_frames WHERE id<=?`, oldestID); err != nil {
		return fmt.Errorf("bound history size: %w", err)
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM link_frames WHERE id IN
        (SELECT id FROM link_frames WHERE captured_ns<? ORDER BY captured_ns LIMIT 64)`, cutoff)
	if err != nil {
		return fmt.Errorf("expire old link frames: %w", err)
	}
	return nil
}

var ErrLinkUnavailable = errors.New("link outside current visibility")

// LinkHistory returns the caller's own configured direction only. Even a
// previously visible peer cannot be enumerated once it leaves the snapshot.
func (s *Store) LinkHistory(parent context.Context, ns protocol.NamespaceBinding, agent, peer string, now time.Time) (history.Report, error) {
	if ingest.Target(ns) == nil || !ingest.ValidID(agent) || !ingest.ValidID(peer) || peer == ns.LocalNodeID {
		return history.Report{}, ErrLinkUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return history.Report{}, fmt.Errorf("start history query: %w", err)
	}
	samples, limited, readErr := loadFrames(ctx, tx, ns, agent, peer, now)
	closeErr := tx.Rollback()
	if closeErr != nil && !errors.Is(closeErr, sql.ErrTxDone) {
		return history.Report{}, errors.Join(readErr, fmt.Errorf("close history read: %w", closeErr))
	}
	if readErr != nil {
		return history.Report{}, readErr
	}
	return history.Build(ctx, samples, now, limited)
}

func loadFrames(ctx context.Context, tx *sql.Tx, ns protocol.NamespaceBinding, agent, peer string, now time.Time) ([]history.Sample, bool, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT snapshot FROM agents CROSS JOIN server_tailnet
         WHERE agent_id=? AND instance_id=? AND node_id=? AND tailnet_id=?`, agent, ns.InstanceID, ns.LocalNodeID, ns.TailnetID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && len(raw) == 0) {
		return nil, false, ErrLinkUnavailable
	}
	if err != nil {
		return nil, false, fmt.Errorf("check link visibility: %w", err)
	}
	var n protocol.NodeSnapshot
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, false, fmt.Errorf("read visibility: %w", err)
	}
	if n.AgentMode != protocol.AgentModeLite || n.Binding.NodeID != ns.LocalNodeID || n.Binding.TailnetID != ns.TailnetID ||
		n.LatestDiagnostic == nil || n.LatestDiagnostic.TransportMode != ns.Channel ||
		!slices.ContainsFunc(n.Peers, func(p protocol.PeerLinkSample) bool { return p.PeerNodeID == peer }) {
		return nil, false, ErrLinkUnavailable
	}
	// ValidID excludes JSON quoting characters. Quote the whole label so dots
	// in a stable ID are never interpreted as nested object navigation.
	label := `$."` + peer + `"`
	rows, err := tx.QueryContext(ctx, `SELECT f.captured_ns,b.received_ns,f.monotonic_ns,f.session_id,f.sequence,
        f.boot_id,f.gap_before,f.state_digest IS NULL,coalesce(json_extract(s.states,?),''),json_extract(f.observed,?)
        FROM link_frames f JOIN batches b USING(agent_id,session_id,sequence)
        LEFT JOIN link_states s ON f.state_digest=s.digest
        WHERE f.agent_id=? AND f.namespace=? AND f.captured_ns>=? AND f.captured_ns<=?
        ORDER BY f.captured_ns DESC,f.id DESC LIMIT ?`, label, label, agent, ns.Key(),
		now.Add(-history.Window-history.Lifetime).UnixNano(), now.UnixNano(), history.MaxSamples+1)
	if err != nil {
		return nil, false, fmt.Errorf("query link history: %w", err)
	}
	defer rows.Close()
	var samples []history.Sample
	limited := false
	for rows.Next() {
		if len(samples) == history.MaxSamples {
			limited = true
			break
		}
		var at, received int64
		var seen sql.NullInt64
		var p history.Sample
		if err := rows.Scan(&at, &received, &p.OffsetNS, &p.Session, &p.Sequence, &p.Boot, &p.GapBefore, &p.Omitted, &p.Kind, &seen); err != nil {
			return nil, false, fmt.Errorf("read link history: %w", err)
		}
		p.At = time.Unix(0, at).UTC()
		p.Received = time.Unix(0, received).UTC()
		if seen.Valid {
			p.Observed = time.Unix(0, seen.Int64).UTC()
		}
		samples = append(samples, p)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate link history: %w", err)
	}
	slices.Reverse(samples)
	return samples, limited, nil
}
