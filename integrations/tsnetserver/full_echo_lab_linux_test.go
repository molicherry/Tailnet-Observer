//go:build linux && integration && observer_echo_lab

package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
)

// Only for a disposable networkless guest with a synthetic point-to-point
// echo fixture. No host daemon, actual account, gateway or external access.
// The fixture either replies to the first datagram and drops the second,
// or runs the client with a group that cannot create ping sockets.
func TestFullEchoIsolatedKernel(t *testing.T) {
	mode := os.Getenv("OBSERVER_SYNTHETIC_ECHO")
	if os.Geteuid() == 0 || os.Getuid() != os.Geteuid() || (mode != "reply-drop" && mode != "denied") {
		t.Fatal("unprivileged guest fixture required")
	}
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) != 2 {
		t.Fatal("guest is not isolated")
	}
	for _, d := range ifaces {
		if d.Name != linuxDevice && d.Name != "lo" {
			t.Fatal("unexpected interface")
		}
	}
	pair := echoPair{src: netip.MustParseAddr("100.100.88.11"), dst: netip.MustParseAddr("100.100.88.19")}
	if _, e := linuxInterface(pair.src); e != nil {
		t.Fatal("missing synthetic source")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	ms, err := sendPinnedEcho(ctx, pair)
	if mode == "denied" {
		if ms != 0 || !errors.Is(err, errPinnedRoute) || errors.Is(err, lite.ErrEchoTimeout) {
			t.Fatal("local rejection counted as loss")
		}
		return
	}
	if err != nil || ms <= 0 || ms >= echoWait {
		t.Fatal("no valid matching echo", err)
	}
	start := time.Now()
	ms, err = sendPinnedEcho(ctx, pair)
	if ms != 0 || !errors.Is(err, lite.ErrEchoTimeout) || time.Since(start) < echoWait {
		t.Fatal("sent request lost without a valid timeout", err)
	}
	short, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stop()
	ms, err = sendPinnedEcho(short, pair)
	if ms != 0 || !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, lite.ErrEchoTimeout) {
		t.Fatal("cancellation counted as loss", err)
	}
}
