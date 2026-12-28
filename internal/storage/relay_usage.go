package storage

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

//go:embed relay_usage.sql
var relaySchema string

// RelayUsage owns only private, receiver-scoped observations (ADR-0091).
// No endpoint, client list, manager state or credential crosses this boundary.
type RelayUsage struct {
	db    *sql.DB
	scope string
}

type RelayBudget struct {
	LimitGiB  int64  `json:"limit_gib"`
	Direction string `json:"direction"`
	CycleDay  int    `json:"cycle_day"`
	Offset    int    `json:"offset_minutes"`
}

type BudgetChange struct {
	Node     string      `json:"node"`
	Revision string      `json:"revision"`
	Version  int64       `json:"version"`
	Budget   RelayBudget `json:"budget"`
}

type RelayMonth struct {
	BudgetChange
	Start   int64 `json:"start"`
	End     int64 `json:"end"`
	Last    int64 `json:"last"`
	Current bool  `json:"current"`
	Covered int64 `json:"covered_seconds"`
	Gaps    int64 `json:"gaps"`
	Resets  int64 `json:"resets"`
	// Strings keep even a high-throughput counter exact across the JS boundary.
	In      int64  `json:"received_bytes,string"`
	Out     int64  `json:"sent_bytes,string"`
	Counted int64  `json:"counted_bytes,string"`
	Percent int64  `json:"percent"`
	Level   string `json:"level"`
}

const (
	relaySlot        = 15 * 60
	relayRetention   = 35 * 86400
	maxRelayInterval = 90
)

var (
	ErrRelayChanged  = errors.New("relay budget or source changed")
	errRelayCapacity = errors.New("relay usage binding limit reached")
)

func (b RelayBudget) Valid() bool {
	return b.LimitGiB >= 0 && b.LimitGiB <= 1<<20 && (b.Direction == "out" || b.Direction == "both") &&
		b.CycleDay >= 1 && b.CycleDay <= 31 && b.Offset >= -12*60 && b.Offset <= 14*60 && b.Offset%15 == 0
}
func (q BudgetChange) Valid() bool {
	return d.Name(q.Node) && d.Digest(q.Revision) && q.Version >= 0 && q.Version < 1<<53-1 && q.Budget.Valid()
}

// cycle uses a fixed UTC offset, independent of either machine's time zone.
// Construct both boundaries from the configured day, not last month's clamp.
func (b RelayBudget) cycle(now int64) (int64, int64) {
	zone := time.FixedZone("", b.Offset*60)
	date := time.Unix(now, 0).In(zone)
	year, month, _ := date.Date()
	boundary := func(m time.Month) int64 {
		last := time.Date(year, m+1, 0, 0, 0, 0, 0, zone).Day()
		return time.Date(year, m, min(last, b.CycleDay), 0, 0, 0, 0, zone).Unix()
	}
	if now < boundary(month) {
		month--
	}
	return boundary(month), boundary(month + 1)
}

func OpenRelayUsage(ctx context.Context, path, scope string) (*RelayUsage, error) {
	if !d.Digest(scope) {
		return nil, ErrInvalid
	}
	db, err := openSQLite(ctx, path)
	if err != nil {
		return nil, err
	}
	err = transact(ctx, db, func(tx *sql.Tx) error {
		var app, version int
		if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if app == 0 && version == 0 {
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				return ErrInvalid
			}
			if _, err := tx.ExecContext(ctx, relaySchema); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO relay_scope(id,scope) VALUES(1,?)", scope)
			return err
		}
		if app != 0x544f5255 || version != 1 {
			return ErrInvalid
		}
		var key string
		if err := tx.QueryRowContext(ctx, "SELECT scope FROM relay_scope WHERE id=1").Scan(&key); err != nil {
			return err
		}
		if key != scope {
			return ErrInvalid
		}
		return nil
	})
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &RelayUsage{db: db, scope: scope}, nil
}
func (s *RelayUsage) BoundTo(scope string) bool { return s != nil && s.scope == scope && scope != "" }
func (s *RelayUsage) Close() error              { return s.db.Close() }

func freshReport(n d.Node, now int64) bool {
	return n.State == "running" && n.Counters != nil && n.Current(now)
}

type relayPoint struct {
	seen, epoch             int64
	active                  bool
	in, out, received, sent int64
}

func readRelayPoint(ctx context.Context, tx *sql.Tx, n d.Node) (relayPoint, error) {
	var p relayPoint
	err := tx.QueryRowContext(ctx, `SELECT seen,epoch,active,inbound,outbound,received,sent
 FROM relay_sources WHERE node=? AND revision=?`, n.Node, n.Revision).
		Scan(&p.seen, &p.epoch, &p.active, &p.in, &p.out, &p.received, &p.sent)
	return p, err
}

func addRelayPoint(ctx context.Context, tx *sql.Tx, n d.Node, now int64) error {
	if !freshReport(n, now) {
		_, err := tx.ExecContext(ctx, "UPDATE relay_sources SET active=0 WHERE node=? AND active=1", n.Node)
		return err
	}
	p, err := readRelayPoint(ctx, tx, n)
	first := errors.Is(err, sql.ErrNoRows)
	if err != nil && !first {
		return err
	}
	if !first && n.Seen <= p.seen {
		if n.Seen == p.seen {
			return nil
		}
		// The local wall clock moved backwards. Never apply old deltas twice.
		_, err := tx.ExecContext(ctx, "UPDATE relay_sources SET active=0 WHERE node=? AND active=1", n.Node)
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE relay_sources SET active=0 WHERE node=? AND revision!=? AND active=1`, n.Node, n.Revision); err != nil {
		return err
	}
	c := n.Counters
	if first {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM relay_sources").Scan(&count); err != nil {
			return err
		}
		// Never recycle an existing binding or quota for a new incarnation.
		if count >= d.MaxNodes*4 {
			return errRelayCapacity
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO relay_sources(node,revision,seen,epoch,active,inbound,outbound,received,sent)
   VALUES(?,?,?,?,1,?,?,?,?)`, n.Node, n.Revision, n.Seen, n.Since, c.In, c.Out, c.Received, c.Sent)
		return err
	}
	elapsed := n.Seen - p.seen
	var rx, txBytes, covered, gaps, resets int64
	at := n.Seen
	switch {
	case p.epoch != n.Since || p.in > c.In || p.out > c.Out || p.sent > c.Sent || p.received > c.Received:
		resets = 1
	case !p.active || elapsed > maxRelayInterval:
		gaps = 1
	default:
		// Attribute a complete interval by its start. The cycle start lies on
		// the same 15-minute grid, so an interval straddling it is excluded.
		at = p.seen
		rx, txBytes, covered = c.In-p.in, c.Out-p.out, elapsed
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO relay_slots(node,revision,slot,inbound,outbound,covered,gaps,resets)
  VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(node,revision,slot) DO UPDATE SET
   inbound=inbound+excluded.inbound,outbound=outbound+excluded.outbound,covered=covered+excluded.covered,
   gaps=gaps+excluded.gaps,resets=resets+excluded.resets`, n.Node, n.Revision, at/relaySlot*relaySlot, rx, txBytes, covered, gaps, resets); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE relay_sources SET seen=?,epoch=?,active=1,inbound=?,outbound=?,received=?,sent=?
  WHERE node=? AND revision=?`, n.Seen, n.Since, c.In, c.Out, c.Received, c.Sent, n.Node, n.Revision)
	return err
}

// Observe is called by the service ticker, never from a browser refresh.
func (s *RelayUsage) Observe(ctx context.Context, o d.Overview) error {
	if !o.Valid() {
		return ErrInvalid
	}
	var capacity error
	err := transact(ctx, s.db, func(tx *sql.Tx) error {
		cutoff := o.Now - relayRetention
		// Bound the expiry work even when a long-idle site returns. Never
		// delete a parent with remaining slots: ON DELETE CASCADE would
		// silently defeat the batch bound and block live observations.
		if _, err := tx.ExecContext(ctx, `DELETE FROM relay_slots WHERE (node,revision,slot) IN
   (SELECT node,revision,slot FROM relay_slots WHERE slot<? ORDER BY slot LIMIT 256)`, cutoff); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM relay_sources WHERE (node,revision) IN
   (SELECT node,revision FROM relay_sources AS r WHERE seen<? AND version=0
    AND NOT EXISTS (SELECT 1 FROM relay_slots WHERE node=r.node AND revision=r.revision)
    ORDER BY seen LIMIT 32)`, cutoff); err != nil {
			return err
		}
		names := make([]any, 0, len(o.Nodes))
		for _, n := range o.Nodes {
			names = append(names, n.Node)
		}
		query := "UPDATE relay_sources SET active=0 WHERE active=1"
		if len(names) > 0 {
			query += " AND node NOT IN (?" + strings.Repeat(",?", len(names)-1) + ")"
		}
		if _, err := tx.ExecContext(ctx, query, names...); err != nil {
			return err
		}
		for _, n := range o.Nodes {
			if err := addRelayPoint(ctx, tx, n, o.Now); err != nil {
				if errors.Is(err, errRelayCapacity) {
					// A new profile must not stop accounting for existing sites.
					capacity = err
					continue
				}
				return fmt.Errorf("record relay observation: %w", err)
			}
		}
		return nil
	})
	return errors.Join(err, capacity)
}

func (s *RelayUsage) SetBudget(ctx context.Context, o d.Overview, q BudgetChange) error {
	if !o.Valid() || !q.Valid() {
		return ErrInvalid
	}
	for _, n := range o.Nodes {
		if n.Node != q.Node || n.Revision != q.Revision || !freshReport(n, o.Now) {
			continue
		}
		b := q.Budget
		result, err := s.db.ExecContext(ctx, `UPDATE relay_sources SET version=version+1,limit_gib=?,direction=?,cycle_day=?,offset_minutes=?
   WHERE node=? AND revision=? AND version=? AND active=1 AND seen BETWEEN ? AND ?
     AND epoch=? AND inbound<=? AND outbound<=? AND received<=? AND sent<=?`,
			b.LimitGiB, b.Direction, b.CycleDay, b.Offset, q.Node, q.Revision, q.Version, o.Now-maxRelayInterval, n.Seen,
			n.Since, n.Counters.In, n.Counters.Out, n.Counters.Received, n.Counters.Sent)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 1 {
			return nil
		}
		break
	}
	return ErrRelayChanged
}

func (m *RelayMonth) finish() error {
	m.Level = "unknown"
	if m.Covered == 0 {
		return nil
	}
	m.Counted = m.Out
	if m.Budget.Direction == "both" {
		if math.MaxInt64-m.Out < m.In {
			return ErrInvalid
		}
		m.Counted += m.In
	}
	if m.Budget.LimitGiB == 0 {
		m.Level = "off"
		return nil
	}
	limit := m.Budget.LimitGiB << 30
	// Floor the percentage to avoid raising an alert just before its threshold.
	m.Percent = min(limit, m.Counted) * 100 / limit
	switch {
	case m.Percent >= 100:
		m.Level = "exceeded"
	case m.Percent >= 90:
		m.Level = "critical"
	case m.Percent >= 70:
		m.Level = "warning"
	default:
		m.Level = "tracking"
	}
	return nil
}

// Months returns only bindings in the current, independently verified view.
func (s *RelayUsage) Months(ctx context.Context, o d.Overview) ([]RelayMonth, error) {
	if !o.Valid() {
		return nil, ErrInvalid
	}
	months := make([]RelayMonth, 0, len(o.Nodes))
	err := transact(ctx, s.db, func(tx *sql.Tx) error {
		for _, n := range o.Nodes {
			m := RelayMonth{BudgetChange: BudgetChange{Node: n.Node, Revision: n.Revision}}
			b := &m.Budget
			var p relayPoint
			err := tx.QueryRowContext(ctx, `SELECT seen,version,limit_gib,direction,cycle_day,offset_minutes,
     active,epoch,inbound,outbound,received,sent FROM relay_sources
     WHERE node=? AND revision=?`, n.Node, n.Revision).Scan(&m.Last, &m.Version, &b.LimitGiB, &b.Direction, &b.CycleDay, &b.Offset,
				&p.active, &p.epoch, &p.in, &p.out, &p.received, &p.sent)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if !m.BudgetChange.Valid() {
				return ErrInvalid
			}
			if m.Last > o.Now {
				continue
			}
			// The Runner may have restarted between two independent reads.
			// Preserve older totals but never present that baseline as current.
			c := n.Counters
			m.Current = p.active && freshReport(n, o.Now) && n.Seen >= m.Last &&
				o.Now-m.Last <= maxRelayInterval && p.epoch == n.Since &&
				p.in <= c.In && p.out <= c.Out && p.received <= c.Received && p.sent <= c.Sent
			m.Start, m.End = b.cycle(o.Now)
			err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(inbound),0),coalesce(sum(outbound),0),coalesce(sum(covered),0),
    coalesce(sum(gaps),0),coalesce(sum(resets),0) FROM relay_slots WHERE node=? AND revision=? AND slot>=?`,
				n.Node, n.Revision, m.Start).Scan(&m.In, &m.Out, &m.Covered, &m.Gaps, &m.Resets)
			if err != nil {
				return err
			}
			if m.Covered > o.Now-m.Start {
				return ErrInvalid
			}
			if err := m.finish(); err != nil {
				return err
			}
			months = append(months, m)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return months, nil
}
