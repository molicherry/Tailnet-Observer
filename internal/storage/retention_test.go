package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// Seed more than two maintenance transactions for an old source. Deleting
// the parent too early would erase the entire backlog via the foreign key.
func TestRelayExpiryBoundedIncludingCascade(t *testing.T) {
	ctx := t.Context()
	s := testUsage(t, filepath.Join(t.TempDir(), "usage"))
	at := time.Date(2026, 5, 2, 1, 0, 0, 0, time.UTC)
	old := at.Add(-40 * 24 * time.Hour)
	o := usageObservation(old, 1, 1)
	captureUsage(t, s, o)
	a := o.Nodes[0]
	if _, err := s.db.ExecContext(ctx, `WITH RECURSIVE ticks(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM ticks WHERE i<1024)
    INSERT INTO relay_slots(node,revision,slot,inbound,outbound,covered,gaps,resets)
    SELECT ?,?,?-900*i,100,50,1,0,0 FROM ticks`, a.Node, a.Revision, old.Unix()); err != nil {
		t.Fatal(err)
	}
	count := func(table string) int {
		t.Helper()
		var n int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE node=? AND revision=?", a.Node, a.Revision).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Observe(canceled, d.Overview{Now: at.Unix()}); !errors.Is(err, context.Canceled) || count("relay_slots") != 1025 {
		t.Fatal("canceled expiry changed state", err)
	}
	before := 1025
	for i := 0; i < 5; i++ {
		current := usageObservation(at.Add(time.Duration(i)*20*time.Second), int64(200+i), int64(300+2*i))
		current.Nodes[0].Node = "new-site"
		active := captureUsage(t, s, current)
		if !active.Current || active.Covered != int64(20*i) || active.In != int64(i) || active.Out != int64(2*i) {
			t.Fatal("active counting interrupted", active)
		}
		after := count("relay_slots")
		t.Logf("tick=%d expired=%d remaining=%d", i, before-after, after)
		if after != max(0, before-256) {
			t.Fatalf("expiry removed %d rows at once", before-after)
		}
		if (after > 0) != (count("relay_sources") == 1) {
			t.Fatal("source retention diverged")
		}
		if after > 0 {
			var oldest int64
			if err := s.db.QueryRowContext(ctx, "SELECT MIN(slot) FROM relay_slots WHERE node=?", a.Node).Scan(&oldest); err != nil || oldest != old.Unix()-int64(after-1)*relaySlot {
				t.Fatal("expired out of order", oldest, err)
			}
		}
		before = after
	}
}

func TestRelayExpiryAtomicPreservesQuotas(t *testing.T) {
	ctx := t.Context()
	s := testUsage(t, filepath.Join(t.TempDir(), "usage"))
	at := time.Date(2026, 5, 2, 1, 0, 0, 0, time.UTC)
	o := usageObservation(at, 10, 20)
	change := captureUsage(t, s, o).BudgetChange
	change.Budget.LimitGiB = 7
	if err := s.SetBudget(ctx, o, change); err != nil {
		t.Fatal(err)
	}
	captureUsage(t, s, usageObservation(at.Add(20*time.Second), 20, 30))
	if _, err := s.db.ExecContext(ctx, "CREATE TEMP TRIGGER interrupt BEFORE UPDATE ON relay_sources BEGIN SELECT RAISE(ABORT,'test'); END;"); err != nil {
		t.Fatal(err)
	}
	future := usageObservation(at.Add(40*24*time.Hour), 30, 40)
	if err := s.Observe(ctx, future); err == nil {
		t.Fatal("an injected failure must abort the transaction")
	}
	if got := currentUsage(t, s, usageObservation(at.Add(20*time.Second), 20, 30)); got.Out != 10 || got.Covered != 20 || got.Budget != change.Budget || got.Version != 1 {
		t.Fatal("partial expiry", got)
	}
	if _, err := s.db.ExecContext(ctx, "DROP TRIGGER interrupt;"); err != nil {
		t.Fatal(err)
	}
	if got := captureUsage(t, s, future); got.Gaps != 1 || got.Out != 0 || got.Covered != 0 || got.Budget != change.Budget || got.Version != 1 || got.Level != "unknown" {
		t.Fatal("fresh cycle lost gap or budget", got)
	}
	var expired int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM relay_slots WHERE slot<?", future.Now-relayRetention).Scan(&expired); err != nil || expired != 0 {
		t.Fatal("stale source survived retry", expired, err)
	}
}

func TestFrameExpiryBoundedAfterAbnormalIDJump(t *testing.T) {
	ctx := t.Context()
	s := openFrames(t, filepath.Join(t.TempDir(), "db"))
	start := time.Now().UTC().Add(-2 * time.Hour)
	for i := 1; i <= 130; i++ {
		saveFrame(t, s, frameBatch(start, i))
	}
	for _, want := range []int{66, 2, 0} {
		if err := transact(ctx, s.db, func(tx *sql.Tx) error { return pruneFrames(ctx, tx, 130, 0) }); err != nil {
			t.Fatal(err)
		}
		var got int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM link_frames").Scan(&got); err != nil || got != want {
			t.Fatalf("frame backlog got=%d want=%d err=%v", got, want, err)
		}
		requireCounts(t, s, 130, 0)
	}
}
