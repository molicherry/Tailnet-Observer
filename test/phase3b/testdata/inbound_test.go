//go:build integration && linux && with_gvisor && !no_tailscale

// A test overlay for the pinned outbound package. Only the parent test's
// isolated testcontrol service is accepted. No extra tsnet server is created.
package outbound

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/tailscale/net/netns"
)

func stepLab(t *testing.T, label string) {
	t.Helper()
	if _, err := fmt.Println("OBSERVER_INBOUND", label); err != nil {
		t.Fatal("lab output failed")
	}
}

func isolatedInboundLab(t *testing.T) (context.Context, string, labPlan) {
	t.Helper()
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) != 1 || ifaces[0].Flags&net.FlagLoopback == 0 {
		t.Fatal("requires --network none")
	}
	ctl := os.Getenv("LAB_LOCAL_CONTROLLER")
	a, err := netip.ParseAddrPort(strings.TrimPrefix(ctl, "http://"))
	if err != nil || ctl != "http://"+a.String() || a.Addr().String() != "127.0.0.1" || a.Port() == 0 {
		t.Fatal("requires isolated testcontrol")
	}
	log.SetLevel(log.SILENT)
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	home := C.Path.HomeDir()
	C.SetHomeDir(t.TempDir())
	t.Cleanup(func() { C.SetHomeDir(home) })
	ctx, cancel := context.WithTimeout(t.Context(), 64*time.Second)
	t.Cleanup(cancel)
	plan := planFor(t, os.Getenv("LAB_WORKLOAD"))
	if plan.receiver != "inbound" {
		t.Fatal("expected outbound fixture")
	}
	return ctx, ctl, plan
}

func TestIsolatedMihomoInbound(t *testing.T) {
	ctx, ctl, plan := isolatedInboundLab(t)
	if plan.profile {
		t.Fatal("full profile must use the executor")
	}
	var previous string
	for round := 0; round < plan.rounds; round++ {
		previous = exerciseLabOutbound(t, ctx, ctl, round, previous, plan)
		if t.Failed() {
			t.Fatal("outbound cleanup failed")
		}
		stepLab(t, "released")
		if plan.churn {
			reportLabResource(t, "OBSERVER_RESOURCE", round+1)
		}
	}
	plan.measureIdle(t, ctx)
	stepLab(t, "complete")
}

func exerciseLabOutbound(t *testing.T, ctx context.Context, ctl string, round int, previous string, plan labPlan) string {
	t.Helper()
	stepLab(t, "construct")
	backend, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal("local test service unavailable")
	}
	defer func() {
		if err := backend.Close(); err != nil {
			t.Error("backend close")
		}
	}()
	// Account for an intentional quiet interval only in the listener's
	// wait for a connection. Each actual TCP and I/O deadline is unchanged.
	acceptBudget := 30 * time.Second
	if round == 1 {
		acceptBudget += plan.quiet
	}
	if err := backend.SetDeadline(time.Now().Add(acceptBudget)); err != nil {
		t.Fatal("backend deadline")
	}
	opt := TailscaleOption{
		Name: "isolated", Hostname: "inbound", ControlURL: ctl, StateDir: "fixture",
		Inbounds: []TailscaleInboundOption{
			{Listen: ":18081", Target: backend.Addr().String(), MaxConnections: 1, IdleTimeout: 8},
			{Listen: ":18082", Target: backend.Addr().String(), MaxConnections: 1, IdleTimeout: 8},
		},
	}
	enabled := plan.enabled(round)
	if enabled {
		// Deliberately omit all credentials. Start the real observer
		// binding but do not generate additional network traffic.
		opt.Observer = &TailscaleObserverOption{Enabled: true, Mode: "passive", Server: "https://observer.invalid"}
	} else if round > 0 || plan.mode == "off-on" || plan.mode == "cycle-switch" {
		opt.Observer = &TailscaleObserverOption{Enabled: false}
	}
	out, err := NewTailscale(opt)
	if err != nil {
		t.Fatal("outbound construction")
	}
	var held []*net.TCPConn
	defer func() {
		if err := out.Close(); err != nil {
			t.Error("outbound close")
		}
		for _, conn := range held {
			verifyHeldBackend(t, conn)
		}
		if out.observer.isStarted() {
			t.Error("observer running after close")
		}
		if out.inbounds != nil {
			for _, rule := range out.inbounds.Stats() {
				if rule.ActiveConns != 0 {
					t.Error("active after close")
				}
			}
			out.inbounds.mu.Lock()
			empty := len(out.inbounds.activeConns) == 0 && len(out.inbounds.listeners) == 0 && out.inbounds.closed
			out.inbounds.mu.Unlock()
			if !empty {
				t.Error("inbound resources retained")
			}
		}
	}()
	if out.inbounds == nil || out.observer.isEnabled() != enabled {
		t.Fatal("unexpected activation")
	}
	stepLab(t, "start")
	// Do not call Dial, Up, or ensureStarted. Only the configured inbounds
	// should start a node. Wait for the owner's asynchronous initialization.
	if err := out.waitBackendInitialized(ctx); err != nil {
		t.Fatal("backend not initialized")
	}
	lc, err := out.server.LocalClient()
	if err != nil {
		t.Fatal("local client")
	}
	stepLab(t, "identity")
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var id string
	for {
		out.inbounds.mu.Lock()
		ready := len(out.inbounds.listeners) == 2 && !out.inbounds.closed
		out.inbounds.mu.Unlock()
		st, err := lc.Status(ctx)
		if ready && err == nil && st != nil && st.BackendState == "Running" && st.Self != nil && st.Self.ID != "" && len(st.Peer) == 1 {
			id = string(st.Self.ID)
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("node readiness")
		case <-ticker.C:
		}
	}
	if previous != "" && previous != id {
		t.Fatal("stable identity changed on reload")
	}
	if out.observer.isStarted() != enabled || out.observer.isDeduplicated() {
		t.Fatal("unexpected observer lifecycle")
	}
	var readStack func() stackCounts
	var first stackCounts
	if plan.timing && round == 1 {
		readStack = labCounters(t, out.server.Sys().Netstack.Get())
	}
	stepLab(t, "ready")
	pairs := plan.pairs(round)
	start := 0
	if plan.follow(round) {
		// The controller reports whether the first dial completed. A
		// failed first attempt is omitted from the expected counters.
		// Only next-same sends an extra request to that rule.
		switch labSignal(t, ctx) {
		case 0:
			if plan.mode != "next-same" {
				start = 1
			}
		case 1:
		default:
			t.Fatal("unexpected first port result")
		}
		if readStack != nil {
			// The parent waits for this reply before sending the first
			// application byte or opening another connection.
			first = readStack()
			if first.tx < 0 || first.rx < 0 || first.retrans < 0 || start == 0 && (first.tx == 0 || first.rx == 0) {
				t.Fatal("inconsistent first connection counters")
			}
			if _, err := fmt.Println("OBSERVER_TCP", first.tx, first.rx, first.retrans); err != nil {
				t.Fatal("test counter pipe")
			}
		}
	}
	for i := start; i < 2*pairs; i++ {
		conn, err := backend.AcceptTCP()
		if err != nil {
			t.Fatal("no local connection")
		}
		if plan.holding(round) {
			held = append(held, conn)
			echoLabService(t, conn, round, i)
		} else {
			checkLabService(t, conn, round, plan.portIndex(round, i))
		}
	}
	stepLab(t, "drain")
	wantActive := int64(0)
	if plan.receipt {
		awaitLabReceipt(t, ctx, round)
	}
	if readStack != nil {
		// A zero on a failed first connection is informative only if the
		// same counters respond to the independently verified next port.
		after := readStack()
		if after.tx <= first.tx || after.rx <= first.rx || after.retrans < first.retrans {
			t.Fatal("unresponsive receiver counters")
		}
	}
	if plan.holding(round) {
		wantActive = 1
	}
	for {
		stats := out.inbounds.Stats()
		if len(stats) != 2 {
			t.Fatal("rule count")
		}
		if stats[0].ActiveConns == wantActive && stats[1].ActiveConns == wantActive {
			for index, s := range stats {
				expected := uint64(pairs)
				if start == 1 && index == plan.portIndex(round, 0) {
					expected = 0
				}
				if s.AcceptedConns != expected || s.RejectedConns != 0 || s.DialErrors != 0 || s.BytesIn != expected*4096 || s.BytesOut != expected*4096 {
					t.Fatal("rule counters")
				}
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("connections did not close")
		case <-ticker.C:
		}
	}
	if round == 0 {
		labDelay(t, ctx, plan.beforeClose)
	}
	stepLab(t, "close")
	return id
}

func checkLabService(t *testing.T, c *net.TCPConn, round, index int) {
	t.Helper()
	defer closeLabBackend(t, c)
	echoLabService(t, c, round, index)
}

func echoLabService(t *testing.T, c *net.TCPConn, round, index int) {
	t.Helper()
	if !c.RemoteAddr().(*net.TCPAddr).IP.IsLoopback() {
		t.Fatal("non-local client")
	}
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal("local deadline")
	}
	buf := make([]byte, 4096)
	if _, err := io.ReadFull(c, buf); err != nil || !bytes.Equal(buf, bytes.Repeat([]byte{byte(11 + round*2 + index)}, len(buf))) {
		t.Fatal("local request mismatch")
	}
	if n, err := c.Write(buf); err != nil || n != len(buf) {
		t.Fatal("local reply")
	}
}

func verifyHeldBackend(t *testing.T, conn *net.TCPConn) {
	t.Helper()
	var extra [1]byte
	n, err := conn.Read(extra[:])
	if n != 0 || !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Error("held backend did not observe shutdown")
	}
	closeLabBackend(t, conn)
}

func closeLabBackend(t *testing.T, conn *net.TCPConn) {
	t.Helper()
	if err := conn.Close(); err != nil {
		t.Error("local socket close")
	}
}
