package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// RelayComparison is limited to one approved core writer and one presently
// visible peer. Relative direction (send or receive) never changes at the cut.
type RelayComparison struct {
	Source string              `json:"source"`
	Target string              `json:"target"`
	Cut    int64               `json:"cut"`
	Hours  int                 `json:"hours"`
	Before history.RelayPeriod `json:"before"`
	After  history.RelayPeriod `json:"after"`
}

func ValidRelayRange(cut int64, hours int, now time.Time) bool {
	if cut <= 0 || cut%60 != 0 || hours < 1 || hours > int(history.Week/(2*time.Hour)) {
		return false
	}
	span := time.Duration(hours) * time.Hour
	return cut <= now.Add(-span).Unix() && !time.Unix(cut, 0).Before(now.Add(-history.Week+span))
}

// CompareRelay reads both halves from the same SQLite snapshot. The shared
// boundary is a baseline, never a counter increment or a probe counted twice.
func (s *Store) CompareRelay(parent context.Context, ns protocol.NamespaceBinding, agent, peer string, cut int64, hours int, now time.Time) (RelayComparison, error) {
	if ingest.Target(ns) == nil || !ingest.CoreCollector(agent) || !ingest.ValidID(peer) ||
		peer == ns.LocalNodeID || peer == ns.ServerNodeID || ns.LocalNodeID == ns.ServerNodeID ||
		!ValidRelayRange(cut, hours, now) {
		return RelayComparison{}, ErrLinkUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return RelayComparison{}, fmt.Errorf("start relay comparison: %w", err)
	}
	width := time.Duration(hours) * time.Hour
	pivot := time.Unix(cut, 0).UTC()
	start, end := pivot.Add(-width), pivot.Add(width)
	var samples []history.Sample
	var probes [2][]ingest.ProbeFields
	var limited bool
	var partial [2]bool
	readErr := visibleLink(ctx, tx, ns, agent, peer)
	if readErr == nil {
		samples, limited, readErr = loadFrames(ctx, tx, ns, agent, peer, start, end)
	}
	for i, at := range []time.Time{start, pivot} {
		if readErr == nil {
			probes[i], partial[i], readErr = loadProbes(ctx, tx, ns.Key(), agent, peer, at, at.Add(width))
		}
	}
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return RelayComparison{}, errors.Join(readErr, fmt.Errorf("close relay comparison: %w", err))
	}
	if readErr != nil {
		return RelayComparison{}, readErr
	}
	r := RelayComparison{Source: ns.LocalNodeID, Target: peer, Cut: cut, Hours: hours}
	for i, at := range []time.Time{start, pivot} {
		period, err := history.RelayWindow(ctx, samples, probes[i], at, at.Add(width), limited, partial[i])
		if err != nil {
			return RelayComparison{}, err
		}
		if i == 0 {
			r.Before = period
		} else {
			r.After = period
		}
	}
	return r, nil
}
