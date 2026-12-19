package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func drainHistory(t *testing.T, s *Store, now time.Time) {
	t.Helper()
	for range 20 {
		more, err := s.rebuildHour(t.Context(), now)
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			return
		}
	}
	t.Fatal("rebuild did not drain")
}

func TestCalendarRollupWithLateFrames(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC()
	edge := now.Truncate(time.Hour).Add(-3 * time.Hour)
	start := edge.Add(-45 * time.Second)
	s := openFrames(t, filepath.Join(t.TempDir(), "history.db"))
	window := func(at time.Time, peer string) history.Report {
		t.Helper()
		r, err := s.HistoryRange(ctx, testNS, "agent", peer, edge.Add(-time.Hour), edge.Add(time.Hour), at)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Hours) != 2 {
			t.Fatal("wrong window")
		}
		return r
	}
	archived := now.Add(8 * history.Window)
	saveFrame(t, s, frameBatch(start, 1))
	saveFrame(t, s, frameBatch(start, 3))
	saveFrame(t, s, frameBatch(start, 4))
	drainHistory(t, s, now)
	if r := window(archived, "peer.test"); !r.Aggregated || r.Totals.KnownMS() != 30000 {
		t.Fatal("bridged sequence gap", r.Totals)
	}
	saveFrame(t, s, frameBatch(start, 2))
	if r := window(archived, "peer.test"); !r.Limited || r.Totals.KnownMS() != 0 {
		t.Fatal("stale generation still visible")
	}
	drainHistory(t, s, now)
	normal := window(now, "peer.test")
	for _, r := range []history.Report{normal, window(archived, "peer.test")} {
		if r.Limited || r.Samples != 4 || r.Totals.KnownMS() != 90000 || r.Totals[history.Gap] != 7200000-90000 ||
			r.Hours[0][history.Direct4] != 45000 || r.Hours[1][history.Direct4] != 45000 || len(r.Minutes) != 60 || r.Minutes[0][history.Direct4] != 45000 {
			t.Fatalf("unexpected split %d %+v", r.Samples, r.Totals)
		}
	}
	if r := window(archived, testNS.ServerNodeID); r.Totals[history.Idle] != 90000 || r.Totals.KnownMS() != 0 {
		t.Fatal("monitor attribution")
	}
	if r, err := s.HistoryRange(ctx, testNS, "agent", "peer.test", now.Add(-history.Week), now, now); err != nil || r.Samples != 4 || len(r.Hours) != 168 || r.Aggregated {
		t.Fatal("week", r.Samples, err)
	}
	var text string
	if err := s.db.QueryRowContext(ctx, "SELECT summary||minutes FROM link_rollups WHERE hour_s=?", edge.Unix()).Scan(&text); err != nil || strings.Contains(text, "100.64.") || strings.Contains(text, "omit-this-name") || strings.Contains(text, "boot-a") {
		t.Fatal("unsafe rollup", err)
	}
	if err := s.expireHistory(ctx, archived); err != nil {
		t.Fatal(err)
	}
	frameCounts(t, s, 0, 0)
	if r := window(archived, "peer.test"); r.Totals.KnownMS() != 90000 || len(r.Minutes) != 60 {
		t.Fatal("lost rollup with raw frames")
	}
	later := now.Add(91 * history.Window)
	if err := s.expireHistory(ctx, later); err != nil {
		t.Fatal(err)
	}
	if r := window(later, "peer.test"); r.Totals.KnownMS() != 90000 || len(r.Minutes) != 0 {
		t.Fatal("wrong tier after 90 days")
	}
	if err := s.expireHistory(ctx, now.Add(366*history.Window)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM link_rollups").Scan(&n); err != nil || n != 0 {
		t.Fatal("retained expired hours", n, err)
	}
}

func TestArchiveGuardAndRevision(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC()
	start := now.Add(-4 * time.Hour).Truncate(time.Hour).Add(5 * time.Minute)
	s := openFrames(t, filepath.Join(t.TempDir(), "history.db"))
	saveFrame(t, s, frameBatch(start, 1))
	var h pendingHour
	if err := s.db.QueryRowContext(ctx, "SELECT agent_id,namespace,hour_s,revision FROM link_pending").Scan(&h.agent, &h.namespace, &h.second, &h.revision); err != nil {
		t.Fatal(err)
	}
	saveFrame(t, s, frameBatch(start, 2))
	if err := s.publishHour(ctx, h, "{}", "{}"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM link_rollups").Scan(&n); err != nil || n != 0 {
		t.Fatal("committed stale work")
	}
	drainHistory(t, s, now)
	first := start.Truncate(time.Hour)
	when := now.Add(9 * history.Window)
	query := func(ns protocol.NamespaceBinding, id string, from, to time.Time) error {
		_, err := s.HistoryRange(ctx, ns, "agent", id, from, to, when)
		return err
	}
	changed := testNS
	changed.InstanceID = "new"
	if !errors.Is(query(changed, "peer.test", first, first.Add(time.Hour)), ErrLinkUnavailable) {
		t.Fatal("leaked other instance")
	}
	if !errors.Is(query(testNS, "hidden", first, first.Add(time.Hour)), ErrLinkUnavailable) {
		t.Fatal("enumerated historical peer")
	}
	for _, span := range [][2]time.Time{{first, first}, {first.Add(time.Second), first.Add(time.Hour + time.Second)}, {first, when.Add(2 * time.Hour)}, {first.Add(-history.Retention), first}} {
		if !errors.Is(query(testNS, "peer.test", span[0], span[1]), ErrLinkUnavailable) {
			t.Fatal("accepted invalid range")
		}
	}
	changedRecord := frameBatch(start, 3)
	changedRecord.Node.Peers = changedRecord.Node.Peers[1:]
	saveFrame(t, s, changedRecord)
	if !errors.Is(query(testNS, "peer.test", first, first.Add(time.Hour)), ErrLinkUnavailable) {
		t.Fatal("old visibility survived")
	}
}

func TestV2UpgradeAndConcurrentRebuild(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "upgrade.sqlite")
	old := oldServer(t, path)
	if _, err := old.ExecContext(ctx, serverV2); err != nil {
		t.Fatal(err)
	}
	s := openFrames(t, path)
	names, err := filepath.Glob(path + ".before-v3-*.sqlite")
	if err != nil || len(names) != 1 {
		t.Fatal("missing v2 backup", err)
	}
	before, err := sql.Open("sqlite", names[0])
	if err != nil {
		t.Fatal(err)
	}
	defer before.Close()
	var version int
	if err := before.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		t.Fatal("wrong version", err)
	}
	start := time.Now().UTC().Truncate(time.Hour).Add(-2*time.Hour + 5*time.Minute)
	worker, stop := context.WithCancel(ctx)
	defer stop()
	var wg sync.WaitGroup
	wg.Go(func() { s.MaintainHistory(worker, func() { t.Error("maintenance error") }) })
	for i := 1; i <= 8; i++ {
		saveFrame(t, s, frameBatch(start, i))
	}
	stop()
	wg.Wait()
	drainHistory(t, s, time.Now())
	first := start.Truncate(time.Hour)
	r, err := s.HistoryRange(ctx, testNS, "agent", "peer.test", first, first.Add(time.Hour), time.Now().Add(9*history.Window))
	if err != nil || r.Samples != 8 || r.Totals.KnownMS() != 210000 {
		t.Fatal("wrong final generation", r.Totals, err)
	}
}
