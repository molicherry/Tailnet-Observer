//go:build windows && observer_windows_full

package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
)

func TestBackgroundProfileBoundaries(t *testing.T) {
	for _, args := range [][]string{nil, {"127.0.0.1"}, {"192.0.2.1"}, {"https://host.example.invalid"}, {"http://100.64.0.7", "100.64.0.7"}, {"100.64.0.7", ""}, {"100.64.0.7", "x", "y"}, {"http://100.64.0.7/a"}, {"100.64.0.1:8888"}} {
		if _, ok := manualBackground(args); ok {
			t.Error("accepted unsuitable target")
		}
	}
	for _, args := range [][]string{{"100.64.0.7"}, {"https://host.example.invalid", "100.64.0.7"}} {
		if _, ok := manualBackground(args); !ok {
			t.Error("did not accept fixed private target")
		}
	}
	if err := backgroundFactory(wc.Binding{}, nil)(t.Context(), nil); !errors.Is(err, wc.ErrSetup) {
		t.Error("unbound worker")
	}
	if err := backgroundCommand(t.Context(), []string{"run", "--other"}); err == nil {
		t.Error("argument accepted")
	}
}

func TestBackgroundEnrollmentHold(t *testing.T) {
	hold := &enroll.Temporary{After: time.Minute}
	for _, e := range []error{hold, errors.Join(errIdentity, hold)} {
		if out := backgroundResult(t.Context(), e); out != wc.RetryAfter(time.Minute) || out.Error() != wc.ErrTransient.Error() {
			t.Fatal("anonymous challenge or request lost its server hold")
		}
	}
	for _, stop := range []error{errDenied, lite.ErrAuthorizationRejected, errTargetChanged, errProfile, lite.ErrDeliveryRejected} {
		if errors.Is(backgroundResult(t.Context(), errors.Join(stop, hold)), wc.ErrTransient) {
			t.Fatal("hold masked a terminal result")
		}
	}
}

func TestBackgroundReopensOnlyForLostCore(t *testing.T) {
	var states []string
	count := 0
	send := backgroundEvents(func(s string) { states = append(states, s) }, func() { count++ })
	for _, m := range []string{"pending", "active", "receipt/v1.1.1", "other value", "Full delivery delayed: pending snapshots retained", "Full sampling gap: missed, expired or evicted snapshots", "Full sampling gap: local status or identity unavailable"} {
		send(m)
	}
	if count != 1 || !slices.Equal(states, []string{wc.Pending, wc.Approved, wc.Sending, wc.Buffering, wc.Buffering, wc.Waiting}) {
		t.Fatalf("incorrect resume %d %v", count, states)
	}
	for _, tc := range []struct{ in, want error }{
		{errDenied, wc.ErrRejected}, {lite.ErrAuthorizationRejected, wc.ErrRejected}, {lite.ErrDeliveryRejected, wc.ErrSetup},
		{errProfile, wc.ErrSetup}, {errTargetChanged, wc.ErrSetup}, {errJoin, wc.ErrTransient}, {context.DeadlineExceeded, wc.ErrTransient}, {nil, wc.ErrTransient},
	} {
		if !errors.Is(backgroundResult(t.Context(), tc.in), tc.want) {
			t.Errorf("wrong error class for %v", tc.in)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(backgroundResult(ctx, nil), context.Canceled) {
		t.Fatal("cancelled restart")
	}
}
