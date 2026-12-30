package storage

import (
	"context"
	"errors"
	"github.com/molicherry/Tailnet-Observer/internal/alerts"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestAlertLogBindingDurabilityAndConcurrentDecision(t *testing.T) {
	a, b := alerts.Subject("a"), alerts.Subject("b")
	p := filepath.Join(t.TempDir(), "alerts.sqlite")
	ctx := t.Context()
	log, err := OpenAlertLog(ctx, p, a)
	if err != nil || !log.BoundTo(a) || log.BoundTo(b) {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	var id string
	if err := log.Change(ctx, func(s *alerts.State) error {
		c := s.Policy.KeyHealth(b, now, now.Add(30*time.Second), time.Time{}, true)
		if _, e := s.Apply(now, s.Revision, []alerts.Check{*c}); e != nil {
			return e
		}
		id = s.Open[0].ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if x, e := OpenAlertLog(ctx, p, b); e == nil || x != nil {
		t.Fatal("wrong receiver")
	}
	if x, e := OpenRelayUsage(ctx, p, a); e == nil || x != nil {
		t.Fatal("wrong application")
	}
	log, err = OpenAlertLog(ctx, p, a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := log.Close(); e != nil {
			t.Error(e)
		}
	})
	replies := make(chan error, 2)
	var wg sync.WaitGroup
	for _, a := range []string{"ack", "mute_hour"} {
		wg.Go(func() { replies <- log.Change(ctx, func(s *alerts.State) error { return s.Act(now, id, 1, a) }) })
	}
	wg.Wait()
	x, y := <-replies, <-replies
	if (x == nil) == (y == nil) || !errors.Is(errors.Join(x, y), alerts.ErrConflict) {
		t.Fatalf("wrong atomic decision %v %v", x, y)
	}
	if e := log.Change(ctx, func(s *alerts.State) error { s.Open[0].Rule = "untrusted"; return nil }); !errors.Is(e, ErrInvalid) {
		t.Fatal("invalid stored")
	}
	s, err := log.Read(ctx)
	if err != nil || len(s.Open) != 1 || s.Open[0].Revision != 2 || s.Open[0].Rule != alerts.Expiry {
		t.Fatal(s, err)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, e := log.Read(cancelled); e == nil {
		t.Fatal("cancel")
	}
}
