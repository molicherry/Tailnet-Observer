package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"tailscale.com/ipn/ipnstate"
)

// Synthetic input for the private presenter. No test opens a browser.
const exampleApproval = "https://login.tailscale.com/a/example-only"

func TestApprovalProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		steps := []*ipnstate.Status{
			nil, nil, {BackendState: "NeedsLogin"},
			{BackendState: "NeedsLogin", AuthURL: exampleApproval},
			{BackendState: "NeedsLogin", AuthURL: exampleApproval},
			{BackendState: "NeedsMachineAuth"}, {BackendState: "NeedsMachineAuth"},
			{BackendState: "Starting"}, {BackendState: "Running"},
		}
		var progress bytes.Buffer
		handoffs := 0
		err := waitForApproval(ctx, func(context.Context) (*ipnstate.Status, error) {
			if len(steps) == 0 {
				t.Fatal("polled after reaching Running")
			}
			v := steps[0]
			steps = steps[1:]
			return v, nil
		}, func(link string) error {
			if link != exampleApproval {
				t.Fatal("presented unexpected request")
			}
			handoffs++
			return nil
		}, &progress)
		want := "Tailscale status unavailable\nWaiting for the Tailscale sign-in request\n" +
			"Waiting for Tailscale login confirmation\nWaiting for Tailscale device approval\nTailscale node starting\n"
		if err != nil || handoffs != 1 || len(steps) != 0 || progress.String() != want {
			t.Fatal("missing, repeated, or unrecognized approval stage")
		}
	})
}

func TestApprovalTimeoutStage(t *testing.T) {
	for _, tc := range []struct {
		state, want string
	}{
		{"NeedsLogin", "Waiting for Tailscale login confirmation"},
		{"NeedsMachineAuth", "Waiting for Tailscale device approval"},
		{"Starting", "Tailscale node starting"},
		{"private-state", "Tailscale node not running"},
		{"read-error", "Tailscale status unavailable"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const duration = 75 * time.Second
				start := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), duration)
				defer cancel()
				handoffs := 0
				var out bytes.Buffer
				err := waitForApproval(ctx, func(context.Context) (*ipnstate.Status, error) {
					if handoffs == 0 {
						return &ipnstate.Status{BackendState: "NeedsLogin", AuthURL: exampleApproval}, nil
					}
					if tc.state == "read-error" {
						return nil, errors.New("private-error " + exampleApproval)
					}
					return &ipnstate.Status{BackendState: tc.state, AuthURL: exampleApproval}, nil
				}, func(string) error { handoffs++; return nil }, &out)
				if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != duration || handoffs != 1 ||
					!strings.Contains(err.Error(), tc.want) || !strings.HasSuffix(out.String(), tc.want+"\n") {
					t.Fatal("wrong deadline, last observed stage, or handoff count")
				}
				for _, marker := range []string{"private-", "observer-server", "https://", "example-only"} {
					if strings.Contains(out.String()+err.Error(), marker) {
						t.Fatal("approval output was not restricted to known messages")
					}
				}
			})
		})
	}
}

func TestApprovalFirstReadLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
		defer cancel()
		calls := 0
		err := waitForApproval(ctx, func(ctx context.Context) (*ipnstate.Status, error) {
			calls++
			<-ctx.Done()
			return &ipnstate.Status{AuthURL: exampleApproval}, ctx.Err()
		}, func(string) error {
			t.Fatal("presented an expired request")
			return nil
		}, io.Discard)
		if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil || time.Since(start) != time.Minute || calls != 1 ||
			!strings.Contains(err.Error(), "no interactive sign-in request") {
			t.Fatal("first read exceeded its own deadline")
		}
	})
}

func TestApprovalHandoffRequired(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  ipnstate.Status
		present bool
	}{
		{"already running", ipnstate.Status{BackendState: "Running", AuthURL: exampleApproval}, false},
		{"unexpected destination", ipnstate.Status{AuthURL: "https://example.invalid/private"}, false},
		{"presenter error", ipnstate.Status{AuthURL: exampleApproval}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			var out bytes.Buffer
			called := false
			err := waitForApproval(ctx, func(context.Context) (*ipnstate.Status, error) {
				return &tc.status, nil
			}, func(link string) error {
				called = true
				return errors.New("private " + link)
			}, &out)
			if err == nil || ctx.Err() != nil || called != tc.present || out.Len() != 0 ||
				strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "https://") {
				t.Fatal("incorrect handoff or unredacted failure")
			}
		})
	}
}

func TestApprovalCanceledBeforeHandoff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := waitForApproval(ctx, func(context.Context) (*ipnstate.Status, error) {
		cancel()
		return &ipnstate.Status{AuthURL: exampleApproval}, nil
	}, func(string) error {
		t.Fatal("presented a canceled request")
		return nil
	}, io.Discard)
	if !errors.Is(err, context.Canceled) {
		t.Fatal("missing cancellation")
	}
}
