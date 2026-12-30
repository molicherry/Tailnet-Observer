package wincollector

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestBackgroundUpdateKeepsOriginalIntent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		calls []string
		ok    bool
	}{
		{"absent", []string{"publish"}, true},
		{"paused", []string{"publish"}, true},
		{"resumed", []string{"publish"}, false},
		{"bad-previous", nil, false},
		{"ok", []string{"stop", "publish", "new"}, true},
		{"stop-failed", []string{"stop"}, false},
		{"stop-cancel", []string{"stop", "old"}, false},
		{"publish-failed", []string{"stop", "publish", "old"}, false},
		{"exchange-cancel", []string{"stop", "publish", "undo", "old"}, false},
		{"bad-new", []string{"stop", "publish", "undo", "old"}, false},
		{"start-failed", []string{"stop", "publish", "new", "undo", "old"}, false},
		{"old-changed", []string{"stop", "publish", "new", "undo"}, false},
		{"late-start", []string{"stop", "publish", "new"}, false},
		{"external-pause", []string{"stop", "publish"}, false},
		{"no-activate", []string{"stop", "publish"}, false},
		{"failed-restore", []string{"stop", "publish", "new", "undo", "old"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls []string
			enabled := tc.name != "absent" && tc.name != "paused" && tc.name != "resumed"
			stopped := !enabled
			old, changed := true, false
			recoverFailure := errors.New("recovery failed")
			g := updateGuard{
				stopped: func() bool { return stopped },
				stop: func(c context.Context) error {
					calls = append(calls, "stop")
					if tc.name == "stop-failed" {
						return ErrSetup
					}
					stopped = true
					if tc.name == "stop-cancel" {
						cancel()
						if c.Err() != nil {
							t.Error("orphaned stop")
						}
					}
					return nil
				},
				verify: func(c context.Context, previous bool) bool {
					return c.Err() == nil && previous == old && !changed && tc.name != "bad-previous" && (previous || tc.name != "bad-new")
				},
				start: func(c context.Context) error {
					if !stopped || c.Err() != nil || !enabled {
						t.Fatal("unsafe service start")
					}
					if old {
						calls = append(calls, "old")
						if tc.name == "failed-restore" {
							return recoverFailure
						}
					} else {
						calls = append(calls, "new")
						switch tc.name {
						case "late-start":
							stopped = false
							return context.DeadlineExceeded
						case "start-failed", "old-changed", "failed-restore":
							return ErrSetup
						}
					}
					stopped = false
					return nil
				},
			}
			err := g.exchange(ctx, enabled, func(activate Activate) error {
				if !stopped {
					t.Fatal("updated a live service")
				}
				calls = append(calls, "publish")
				switch tc.name {
				case "publish-failed":
					return ErrSetup
				case "resumed", "external-pause":
					stopped = false
				case "exchange-cancel":
					cancel()
				}
				old = false
				if tc.name == "no-activate" {
					return nil
				}
				e := activate(ctx)
				if enabled && e != nil && !errors.Is(e, ErrInUse) {
					if !stopped {
						t.Fatal("live image would move")
					}
					calls = append(calls, "undo")
					old = true
					changed = tc.name == "old-changed"
				}
				return e
			})
			if (err == nil) != tc.ok || !slices.Equal(calls, tc.calls) || (tc.name == "failed-restore" && !errors.Is(err, recoverFailure)) {
				t.Fatalf("calls %v want %v, error %v", calls, tc.calls, err)
			}
		})
	}
}
