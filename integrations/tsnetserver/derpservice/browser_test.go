package derpservice

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"tailscale.com/ipn/ipnstate"
)

func TestBrowserEnrollmentIsSingleUse(t *testing.T) {
	const page = "https://login.tailscale.com/a/test-only-approval"
	for _, tc := range []struct {
		name          string
		first, second string
		pages         int
	}{
		{"unexpected host", "https://login.tailscale.com.invalid/a/test-only-approval", "", 0},
		{"credentials", "https://login.tailscale.com@invalid.example/a/test-only-approval", "", 0},
		{"redirect", page + "?next=other", "", 0},
		{"line break", page + "\r\n", "", 0},
		{"replaced", page, page + "-new", 1},
		{"browser unavailable", page, "", 1},
		{"not approved", page, page, 1},
		{"no page", "", "", 0},
		{"already running", "", "", 0},
		{"missing node key", page, "", 1},
		{"approved", page, page, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
				defer cancel()
				pages, reads := 0, 0
				start := time.Now()
				read := func(c context.Context) (*ipnstate.Status, error) {
					if c.Err() != nil {
						t.Fatal("polled after cancellation")
					}
					reads++
					s := &ipnstate.Status{BackendState: "NeedsLogin", AuthURL: tc.first}
					if reads > 1 {
						s.AuthURL = tc.second
					}
					if tc.name == "already running" || reads > 2 && (tc.name == "approved" || tc.name == "missing node key") {
						s.BackendState = "Running"
						s.HaveNodeKey = tc.name != "missing node key"
						s.Self = &ipnstate.PeerStatus{ID: "synthetic", Online: reads > 3 || tc.name == "already running", InNetworkMap: true}
						s.TailscaleIPs = []netip.Addr{netip.MustParseAddr("100.64.0.18")}
					}
					return s, nil
				}
				show := func(url string) error {
					pages++
					if url != page {
						t.Fatal("untrusted page reached handoff")
					}
					if tc.name == "browser unavailable" {
						return errors.New("no browser")
					}
					return nil
				}
				err := awaitLogin(ctx, read, show)
				if (err == nil) != (tc.name == "approved") || pages != tc.pages {
					t.Fatalf("accepted=%t pages=%d", err == nil, pages)
				}
				if tc.name == "no page" && time.Since(start) != time.Minute {
					t.Fatal("missing initial handoff deadline")
				}
				if tc.name == "not approved" && time.Since(start) != 2*time.Minute {
					t.Fatal("lost approval deadline")
				}
				if tc.name == "approved" && reads != 4 {
					t.Fatal("accepted an offline node")
				}
			})
		})
	}
}

// The deadline can be reached before the context timer goroutine has closed
// Done. Model that scheduling window explicitly instead of racing two timers.
type pendingDeadline struct {
	context.Context
	at time.Time
}

func (c pendingDeadline) Deadline() (time.Time, bool) { return c.at, true }

func TestBrowserEnrollmentDeadlineBoundary(t *testing.T) {
	for _, tc := range []struct {
		name         string
		reads, pages int
		accept       bool
	}{
		{"expired", 0, 0, false},
		{"page at deadline", 1, 0, false},
		{"tick at deadline", 2, 1, false},
		{"reply at deadline", 2, 1, false},
		{"reply just before", 2, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stop := time.Now().Add(time.Second)
				if tc.name == "expired" {
					stop = time.Now()
				}
				ctx := pendingDeadline{t.Context(), stop}
				reads, pages := 0, 0
				read := func(context.Context) (*ipnstate.Status, error) {
					reads++
					if reads > tc.reads {
						return nil, errNotMember
					}
					if reads == 1 || tc.name == "tick at deadline" {
						if tc.name == "page at deadline" {
							time.Sleep(time.Until(stop))
						}
						return &ipnstate.Status{BackendState: "NeedsLogin", AuthURL: "https://login.tailscale.com/a/test-only-approval"}, nil
					}
					wait := time.Until(stop)
					if tc.accept {
						wait -= time.Nanosecond
					}
					time.Sleep(wait)
					return &ipnstate.Status{
						BackendState: "Running", HaveNodeKey: true,
						Self:         &ipnstate.PeerStatus{ID: "synthetic", Online: true, InNetworkMap: true},
						TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.18")},
					}, nil
				}
				err := awaitLogin(ctx, read, func(string) error {
					pages++
					return nil
				})
				if (err == nil) != tc.accept || reads != tc.reads || pages != tc.pages {
					t.Fatalf("accepted=%t reads=%d pages=%d", err == nil, reads, pages)
				}
			})
		})
	}
}
