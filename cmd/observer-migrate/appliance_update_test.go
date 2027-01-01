package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestBusyBoxUpdateAnonymousResult(t *testing.T) {
	if err := bbProofResult("verified\n", nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", "node\n", "profile\n", "core\n", "policy\n", "target\n", "receiver\n", "verified", "verified\nnoise", "noise\nverified\n", "verified\n"} {
		for _, child := range []error{nil, errors.New("noise")} {
			if child == nil && s == "verified\n" {
				continue
			}
			if err := bbProofResult(s, child); err == nil || strings.Contains(err.Error(), "noise") {
				t.Fatalf("unsafe result for %q", s)
			}
		}
	}
}

type updateLab struct {
	updated, live bool
	steps         []string
	fail          string
	stop          context.CancelFunc
}

func (u *updateLab) step(ctx context.Context, next bool, op string) error {
	if next != u.updated {
		return errKit
	}
	if next {
		op += "-new"
	} else {
		op += "-old"
	}
	u.steps = append(u.steps, op)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if u.fail == "cancel-"+op {
		u.stop()
	}
	if u.fail == op || strings.Contains(u.fail, "+"+op) || strings.HasPrefix(u.fail, op+"+") {
		return errBBGuard
	}
	return nil
}

func (u *updateLab) pause(ctx context.Context, updated bool) error {
	if e := u.step(ctx, updated, "pause"); e != nil {
		return e
	}
	u.live = false
	return nil
}

func (u *updateLab) exchange(ctx context.Context, updated bool) (bool, error) {
	if u.live {
		return false, errBBGuard
	}
	if e := u.step(ctx, updated, "exchange"); e != nil {
		return false, e
	}
	u.updated = !updated
	if u.fail == "sync" && !updated {
		return true, errors.New("simulated directory sync failure")
	}
	return true, nil
}
func (u *updateLab) resume(ctx context.Context, updated bool) error {
	e := u.step(ctx, updated, "resume")
	if updated || e == nil {
		u.live = true
	}
	return e
}
func TestBusyBoxMonitorHandoff(t *testing.T) {
	for _, tc := range []struct {
		failure       string
		want          error
		updated, live bool
		steps         string
	}{
		{"", nil, true, true, "pause-old exchange-old resume-new"},
		{"pause-old", errBBUpdateRestored, false, true, "pause-old resume-old"},
		{"cancel-pause-old", errBBUpdateRestored, false, true, "pause-old resume-old"},
		{"exchange-old", errBBUpdateRestored, false, true, "pause-old exchange-old resume-old"},
		{"cancel-exchange-old", errBBUpdateRestored, false, true, "pause-old exchange-old pause-new exchange-new resume-old"},
		{"sync", errBBUpdateRestored, false, true, "pause-old exchange-old pause-new exchange-new resume-old"},
		{"resume-new", errBBUpdateRestored, false, true, "pause-old exchange-old resume-new pause-new exchange-new resume-old"},
		{"resume-new+pause-new", errBBUpdateConsole, true, true, "pause-old exchange-old resume-new pause-new"},
		{"resume-new+exchange-new", errBBUpdateConsole, true, false, "pause-old exchange-old resume-new pause-new exchange-new"},
		{"resume-new+resume-old", errBBUpdateConsole, false, false, "pause-old exchange-old resume-new pause-new exchange-new resume-old"},
	} {
		t.Run(tc.failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			u := &updateLab{live: true, fail: tc.failure, stop: cancel}
			err := bbSwitchMonitor(ctx, u)
			if !errors.Is(err, tc.want) || u.updated != tc.updated || u.live != tc.live || strings.Join(u.steps, " ") != tc.steps {
				t.Fatalf("unexpected state %#v error %v", u.steps, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	u := &updateLab{live: true}
	if !errors.Is(bbSwitchMonitor(ctx, u), context.Canceled) || len(u.steps) != 0 {
		t.Fatal("changed after cancellation")
	}
}
