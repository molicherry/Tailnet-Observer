//go:build integration && resourcelab && soaklab && (windows || linux)

package phase3_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

func TestMixDialerBoundary(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	const target = pin + ":8080"
	a := &instrument{endpoint: "lab-pipe"}
	var attempts, checks int
	a.onConnect = func(time.Duration, error) { attempts++ }
	a.beforeConnect = func(context.Context) error {
		checks++
		return nil
	}
	// Neither the pipe sentinel nor a host:port can select the other
	// transport. Only the explicitly injected test dialer may use a pipe.
	if _, err := a.DialContext(ctx, "tcp", target); !errors.Is(err, sdk.ErrPeerVerificationFailed) {
		t.Fatal("pipe without a dialer")
	}
	l := newMixPipe()
	a.pipeConnect = l.connect
	for _, bad := range []struct{ endpoint, network, address string }{
		{"127.0.0.1:1", "tcp", target},
		{"lab-pipe", "udp", target},
		{"lab-pipe", "tcp", pin + ":8081"},
	} {
		a.endpoint = bad.endpoint
		if _, err := a.DialContext(ctx, bad.network, bad.address); !errors.Is(err, sdk.ErrPeerVerificationFailed) {
			t.Fatal("invalid test transport accepted")
		}
	}
	a.offline.Store(true)
	if _, err := a.DialContext(ctx, "tcp", target); !errors.Is(err, sdk.ErrTailnetUnreachable) || a.blocked.Load() != 1 || attempts != 0 || checks != 0 {
		t.Fatal("offline gate attempted delivery")
	}
	a.offline.Store(false)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := a.DialContext(canceled, "tcp", target); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation missed")
	}
	if err := errors.Join(l.Close(), l.Close()); err != nil {
		t.Fatal("listener shutdown")
	}
	if _, err := a.DialContext(ctx, "tcp", target); !errors.Is(err, net.ErrClosed) || attempts != 2 || checks != 2 {
		t.Fatal("closed pipe permitted new connection")
	}
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatal("closed pipe accepted new connection")
	}
	a.beforeConnect = func(context.Context) error { return nativeTimeout }
	if _, err := a.DialContext(ctx, "tcp", target); !errors.Is(err, nativeTimeout) || attempts != 3 {
		t.Fatal("injected failure reached the closed listener")
	}
}

func TestConcurrentConnectionCounts(t *testing.T) {
	var counts connectionCounters
	var group sync.WaitGroup
	for i := range 10 {
		group.Go(func() {
			counts.connected(time.Duration(1000+i)*time.Millisecond, &net.OpError{Op: "dial", Err: nativeTimeout})
			counts.connected(10*time.Millisecond, nil)
			counts.connected(time.Second, context.DeadlineExceeded)
		})
	}
	group.Wait()
	if counts.snapshot() != (connectionStats{
		Connects: 30, Rejected: 20, SystemTimeout: 10, Deadline: 10, Slow: 20, WorstMS: 1009,
	}) {
		t.Fatal("connection outcome accounting")
	}
}
