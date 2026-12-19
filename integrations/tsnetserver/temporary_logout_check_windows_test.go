//go:build windows && ts_omit_logtail

package main

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"tailscale.com/ipn/ipnstate"
)

type logoutFixture struct {
	explicitErr, readErr error
	status               *ipnstate.Status
	calls                int
}

func (f *logoutFixture) Logout(context.Context) error {
	f.calls++
	return f.explicitErr
}

func (f *logoutFixture) StatusWithoutPeers(context.Context) (*ipnstate.Status, error) {
	return f.status, f.readErr
}

func TestTemporaryLogout(t *testing.T) {
	for _, test := range []struct {
		name   string
		result bool
	}{
		{"complete", true}, {"control", false}, {"read", false}, {"close", false},
		{"still-running", false}, {"has-address", false}, {"missing", false}, {"timeout", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var trace temporaryLogoutTrace
				sentinel := errors.New("untrusted detail")
				c := &logoutFixture{status: &ipnstate.Status{BackendState: "NeedsLogin"}}
				var closeErr error
				switch test.name {
				case "control":
					c.explicitErr = sentinel
				case "read":
					c.readErr = sentinel
				case "close":
					closeErr = sentinel
				case "still-running":
					c.status.BackendState = "Running"
				case "has-address":
					c.status.TailscaleIPs = []netip.Addr{netip.MustParseAddr("100.64.0.2")}
				case "missing":
					c.status = nil
				case "timeout":
					c.explicitErr = context.DeadlineExceeded
				}
				trace.logf("Unrelated log %v", sentinel)
				trace.logf("[v1] TryLogout control response: mustRegen=%v, newURL=%v, err=%v", false, "not for logs", c.explicitErr)
				closes := 0
				result, ok := trace.finish(c, func() error {
					closes++
					trace.logf("logged out ephemeral node on shutdown")
					return closeErr
				}, 16*time.Second)
				if ok != test.result || c.calls != 1 || closes != 1 {
					t.Fatal("incorrect result or cleanup count")
				}
				if strings.Contains(result, "untrusted detail") || strings.Contains(result, "not for logs") {
					t.Fatal("unexpected logout details")
				}
				if test.name == "control" &&
					(!strings.Contains(result, "control=failed") || !strings.Contains(result, "automatic=ok")) {
					t.Fatal("shutdown concealed explicit failure")
				}
			})
		})
	}
}

func TestTemporaryLogoutSignals(t *testing.T) {
	var trace temporaryLogoutTrace
	var group sync.WaitGroup
	start := make(chan struct{})
	for range 8 {
		group.Go(func() {
			<-start
			for range 100 {
				trace.logf("[v1] TryLogout control response: mustRegen=%v, newURL=%v, err=%v", false, "", nil)
				trace.logf("error deleting profile: %v", errors.New("do not report"))
				trace.logf("failed to log out ephemeral node on shutdown after %v: %v", time.Second, context.Canceled)
			}
		})
	}
	close(start)
	group.Wait()
	if trace.direct.Load() != logoutSuccess || trace.shutdown.Load() != logoutFailure || !trace.profileError.Load() {
		t.Fatal("control, profile and shutdown signals were not kept separate")
	}
}
