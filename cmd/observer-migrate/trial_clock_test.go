package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// Crossing the boundary inside a service or filesystem operation must not
// create a fresh trial, enable the new service or wait for the next timer.
func TestTrialClockAcrossOperations(t *testing.T) {
	for _, tc := range []struct {
		name, event, command, prohibited string
		prepare                          []string
		pending, cancel                  bool
	}{
		{name: "arming", event: "save switching", command: "begin", prohibited: "stop original"},
		{name: "armed-canceled", event: "save switching", command: "begin", prohibited: "stop original", cancel: true},
		{name: "stop", event: "stop original", command: "begin", prohibited: "start full"},
		{name: "waiting-record", event: "save awaiting-login", command: "begin"},
		{name: "pending-watch", event: "inspect", command: "watch", prepare: []string{"begin"}, pending: true},
		{name: "pending-verify", event: "inspect", command: "verify", prepare: []string{"begin"}, pending: true},
		{name: "pinned-watch", event: "inspect", command: "watch", prepare: []string{"begin", "watch"}},
		{name: "pinned-canceled", event: "inspect", command: "watch", prepare: []string{"begin", "watch"}, cancel: true},
		{name: "pin-record", event: "save awaiting-login", command: "watch", prepare: []string{"begin"}},
		{name: "verify", event: "inspect", command: "verify", prepare: []string{"begin"}, prohibited: "save awaiting-business-check"},
		{name: "verified-record", event: "save awaiting-business-check", command: "verify", prepare: []string{"begin"}},
		{name: "pre-confirm", event: "inspect", command: "confirm", prepare: []string{"begin", "verify"}, prohibited: "save committing"},
		{name: "intent", event: "save committing", command: "confirm", prepare: []string{"begin", "verify"}, prohibited: "enable"},
		{name: "intent-canceled", event: "save committing", command: "confirm", prepare: []string{"begin", "verify"}, prohibited: "enable", cancel: true},
		{name: "enabled", event: "enable", command: "confirm", prepare: []string{"begin", "verify"}, prohibited: "save committed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab()
			l.must(t, tc.prepare...)
			l.pending = tc.pending
			l.actions = nil
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			want := errExpired
			if tc.cancel {
				want = context.Canceled
			}
			hit := false
			l.hook = func(op string) {
				if op != tc.event || hit {
					return
				}
				hit = true
				if tc.cancel {
					cancel()
				} else {
					l.at.Uptime += window
				}
			}
			err := l.run(ctx, tc.command)
			if !hit || !errors.Is(err, want) || l.disk.Phase != restored || slices.Contains(l.actions, tc.prohibited) {
				t.Fatalf("phase=%s err=%v actions=%v", l.disk.Phase, err, l.actions)
			}
			n := l.mutations
			l.must(t, "watch")
			if l.mutations != n {
				t.Fatal("repeated recovery after restoration")
			}
		})
	}
}

func TestTrialClockLastValidSecond(t *testing.T) {
	l := newLab()
	l.must(t, "begin")
	start := l.disk.Start
	l.at.UTC += int64(window/time.Second) - 1
	l.at.Uptime += window - time.Nanosecond
	l.pending = true
	l.must(t, "watch")
	l.pending = false
	l.must(t, "watch", "watch", "verify", "confirm")
	if l.disk.Phase != committed || l.disk.Start != start || slices.Contains(l.actions, "restore") {
		t.Fatal("valid final moment was lost or extended")
	}
	l.at.Uptime++
	l.at.UTC++
	l.must(t, "watch")
	if l.disk.Phase != committed {
		t.Fatal("timer undid a completed decision")
	}
}

// Use the same forward-service wrapper as Linux, with no external manager.
// A successful status query is not a new grant to change a service later.
func TestServiceClockAtMutation(t *testing.T) {
	for _, point := range []string{"stop", "mask", "start", "enable"} {
		t.Run(point, func(t *testing.T) {
			ctx := t.Context()
			m := newLab()
			s := serviceLab(true)
			base := services{s.invoke}
			tx := transaction{Start: m.at, Original: m.base}
			if point == "start" || point == "enable" {
				if err := base.stopOriginal(ctx, tx); err != nil {
					t.Fatal(err)
				}
			}
			if point == "enable" {
				var err error
				tx.Invocation, err = base.startFull(ctx, tx)
				if err != nil {
					t.Fatal(err)
				}
				m.at.UTC += int64(window / time.Second)
			}
			reads := 0
			s.calls = nil
			guarded := services{func(ctx context.Context, args ...string) ([]byte, error) {
				out, err := s.invoke(ctx, args...)
				if args[0] == "show" {
					reads++
					if point == "stop" && reads == 1 || (point == "mask" || point == "start") && reads == 2 {
						m.at.Uptime += window
					}
				}
				return out, err
			}}.duringTrial(m, tx)
			var err error
			switch point {
			case "stop", "mask":
				err = guarded.stopOriginal(ctx, tx)
			case "start":
				_, err = guarded.startFull(ctx, tx)
			case "enable":
				err = guarded.enableFull(ctx, tx)
			}
			var want []string
			if point == "mask" {
				want = []string{"stop " + original}
			}
			if !errors.Is(err, errExpired) || !slices.Equal(s.calls, want) {
				t.Fatalf("err=%v calls=%v", err, s.calls)
			}
			if err := base.stopNew(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := base.restartOriginal(ctx, true); err != nil || !s.units[original].running() {
				t.Fatal("recovery inherited expired trial")
			}
		})
	}
}
