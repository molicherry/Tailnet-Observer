//go:build linux && integration

// Compiled for the official and MetaCubeX test receivers. Only the import
// prefix changes between cores. Neither receiver depends on Mihomo.
package peer_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/net/netns"
	"tailscale.com/tsnet"
	"tailscale.com/types/logger"
)

func requireIsolatedLab(t *testing.T) {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) != 1 || ifaces[0].Flags&net.FlagLoopback == 0 {
		t.Fatal("requires --network none")
	}
	dir, err := os.Getwd()
	if err != nil || dir != "/lab" || os.Getenv("TMPDIR") != "/lab" {
		t.Fatal("requires isolated /lab")
	}
}

func findPeer(t *testing.T, ctx context.Context, s *tsnet.Server) (string, netip.Addr) {
	t.Helper()
	c, err := s.LocalClient()
	if err != nil {
		t.Fatal("test peer local client")
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := c.Status(ctx)
		if err == nil && status != nil && len(status.Peer) == 1 {
			for _, p := range status.Peer {
				if p == nil || p.ID == "" {
					continue
				}
				for _, addr := range p.TailscaleIPs {
					if addr.Is4() {
						return string(p.ID), addr
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			t.Fatal("missing test peer")
		case <-ticker.C:
		}
	}
}

// TestIsolatedStockReceiver runs only as the controller's isolated child.
// Use two plain listeners without the outbound or loopback forwarding.
func TestIsolatedStockReceiver(t *testing.T) {
	requireIsolatedLab(t)
	ctl := os.Getenv("LAB_LOCAL_CONTROLLER")
	a, err := netip.ParseAddrPort(strings.TrimPrefix(ctl, "http://"))
	if err != nil || ctl != "http://"+a.String() || a.Addr().String() != "127.0.0.1" || a.Port() == 0 {
		t.Fatal("requires isolated testcontrol")
	}
	netns.SetEnabled(false)
	defer netns.SetEnabled(true)
	ctx, cancel := context.WithTimeout(t.Context(), 64*time.Second)
	defer cancel()
	plan := planFor(t, os.Getenv("LAB_WORKLOAD"))
	if plan.receiver == "inbound" {
		t.Fatal("expected direct fixture")
	}
	dir := t.TempDir()
	var previous string
	for round := 0; round < plan.rounds; round++ {
		previous = stockRound(t, ctx, ctl, dir, round, previous, plan)
		if plan.churn {
			if t.Failed() {
				t.Fatal("direct cleanup failed")
			}
			stockStep(t, "released")
			reportLabResource(t, "OBSERVER_RESOURCE", round+1)
		}
	}
	plan.measureIdle(t, ctx)
	stockStep(t, "complete")
}

func stockStep(t *testing.T, label string) {
	t.Helper()
	if _, err := fmt.Println("OBSERVER_INBOUND", label); err != nil {
		t.Fatal("control pipe failed")
	}
}

func stockRound(t *testing.T, ctx context.Context, url, dir string, round int, previous string, plan labPlan) string {
	t.Helper()
	stockStep(t, "construct")
	s := &tsnet.Server{ControlURL: url, Hostname: "inbound", Dir: dir, Logf: logger.Discard, UserLogf: logger.Discard}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error("stock close")
		}
	}()
	stockStep(t, "start")
	var id string
	if plan.early {
		// Match the owner's nonblocking Start without making a preflight
		// connection or replacing the normal direct-listener control.
		if err := s.Start(); err != nil {
			t.Fatal("direct start")
		}
		lc, err := s.LocalClient()
		if err != nil {
			t.Fatal("direct local client")
		}
		for {
			st, err := lc.Status(ctx)
			if err == nil && st != nil && st.Self != nil && st.Self.ID != "" && st.BackendState == "Running" {
				id = string(st.Self.ID)
				break
			}
			labDelay(t, ctx, 50*time.Millisecond)
		}
	} else {
		st, err := s.Up(ctx)
		if err != nil || st == nil || st.Self == nil || st.Self.ID == "" || st.BackendState != "Running" {
			t.Fatal("stock startup")
		}
		id = string(st.Self.ID)
	}
	if previous != "" && previous != id {
		t.Fatal("stock identity changed")
	}
	stockStep(t, "identity")
	findPeer(t, ctx, s)
	var listeners []net.Listener
	for _, addr := range []string{":18081", ":18082"} {
		ln, err := s.Listen("tcp", addr)
		if err != nil {
			t.Fatal("stock listen")
		}
		listeners = append(listeners, ln)
		closeOnce := sync.OnceFunc(func() {
			if err := ln.Close(); err != nil {
				t.Error("stock listener close")
			}
		})
		stop := context.AfterFunc(ctx, closeOnce)
		defer func() { stop(); closeOnce() }()
	}
	stockStep(t, "ready")
	if plan.pairs(round) > 0 {
		for rule, ln := range listeners {
			c, err := ln.Accept()
			if err != nil {
				t.Fatal("stock accept")
			}
			stockEcho(t, c, round, rule)
		}
	}
	// Do not tear down the entire stock network stack until the client
	// has actually verified both replies and EOF. No timer or TCP retry.
	stockStep(t, "drain")
	awaitLabReceipt(t, ctx, round)
	stockStep(t, "close")
	return id
}

func stockEcho(t *testing.T, c net.Conn, round, rule int) {
	t.Helper()
	defer func() {
		if err := c.Close(); err != nil {
			t.Error("stock connection close")
		}
	}()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal("stock deadline")
	}
	b := make([]byte, 4096)
	if _, err := io.ReadFull(c, b); err != nil || !bytes.Equal(b, bytes.Repeat([]byte{byte(11 + 2*round + rule)}, 4096)) {
		t.Fatal("stock data")
	}
	if n, err := c.Write(b); err != nil || n != len(b) {
		t.Fatal("stock echo")
	}
}
