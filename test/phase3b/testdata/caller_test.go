//go:build linux && integration

// Compiled in the pinned official module. It runs in a different process
// from Mihomo, with its own in-memory peer and loopback-only coordination.
package peer_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"tailscale.com/ipn/store/mem"
	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

func TestIsolatedInboundPeer(t *testing.T)    { runInbound(t, "immediate") }
func TestIsolatedInboundStock(t *testing.T)   { runInbound(t, "stock") }
func TestIsolatedInboundMeta(t *testing.T)    { runInbound(t, "meta") }
func TestIsolatedInboundHook(t *testing.T)    { runInbound(t, "hook") }
func TestIsolatedInboundBoth(t *testing.T)    { runInbound(t, "both") }
func TestIsolatedInboundTraffic(t *testing.T) { runInbound(t, "traffic") }

func TestIsolatedInboundExperiment(t *testing.T) { runInbound(t, os.Getenv("LAB_VARIANT")) }

func runInbound(t *testing.T, scenario string) {
	plan := planFor(t, scenario)
	requireIsolatedLab(t)
	netns.SetEnabled(false)
	defer netns.SetEnabled(true)
	ctx, cancel := context.WithTimeout(t.Context(), 78*time.Second)
	defer cancel()
	derp := integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1")
	control := &testcontrol.Server{DERPMap: derp, Logf: logger.Discard, AllOnline: plan.online}
	srv := httptest.NewServer(control)
	control.HTTPTestServer = srv
	defer srv.Close()
	dir := t.TempDir()
	newCaller := func() *tsnet.Server {
		user := &tsnet.Server{ControlURL: srv.URL, Hostname: "caller", Dir: dir, Logf: logger.Discard, UserLogf: logger.Discard}
		// A persistent identity needs the ordinary store in the private
		// tmpfs directory. The official in-memory store is ephemeral only.
		if scenario != "both" {
			user.Store, user.Ephemeral = new(mem.Store), true
		}
		return user
	}
	user := newCaller()
	defer func() {
		if err := user.Close(); err != nil {
			t.Error("peer close")
		}
	}()
	st, err := user.Up(ctx)
	if err != nil || st == nil || st.Self == nil || st.Self.ID == "" || st.BackendState != "Running" {
		t.Fatal("test peer failed to start")
	}
	if len(control.AllNodes()) != 1 {
		t.Fatal("unexpected initial peer count")
	}
	program, test := "/lab/inbound.test", "^TestIsolatedMihomoInbound$"
	direct := true
	switch plan.receiver {
	case "stock":
		program = "/lab/caller.test"
	case "meta":
		program = "/lab/meta.test"
	case "hook":
		program = "/lab/hook.test"
	case "inbound":
		direct = false
		if plan.profile {
			test = "^TestIsolatedMihomoProfile$"
		}
	default:
		t.Fatal("unexpected fixture")
	}
	if direct {
		test = "^TestIsolatedStockReceiver$"
	}
	cmd := exec.CommandContext(ctx, program, "-test.run="+test, "-test.timeout=70s", "-test.v")
	cmd.Env = []string{"HOME=/lab", "TMPDIR=/lab", "GOMAXPROCS=2", "LAB_LOCAL_CONTROLLER=" + srv.URL, "LAB_WORKLOAD=" + scenario}
	var received io.WriteCloser
	if plan.receipt {
		received, err = cmd.StdinPipe()
		if err != nil {
			t.Fatal("stock synchronization pipe")
		}
		defer func() {
			if err := received.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
				t.Error("stock synchronization close")
			}
		}()
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal("test event pipe")
	}
	if err := cmd.Start(); err != nil {
		t.Fatal("cannot start test fixture")
	}
	waited := false
	defer func() {
		if !waited {
			cancel()
			if err := cmd.Wait(); err != nil && !errors.Is(ctx.Err(), context.Canceled) {
				t.Error("child cleanup")
			}
		}
	}()
	stage := "spawn"
	scan := bufio.NewScanner(pipe)
	var prior string
	var rounds, requests, samples, closed, idle int
	var handoffs, retired int
	var priorDone time.Time
	exchange := labExchange{plan: plan, receipt: received, events: scan}
	defer func() {
		for _, c := range exchange.continuing {
			if c != nil {
				closeLabSocket(t, c)
			}
		}
		for _, verify := range exchange.held {
			verify()
		}
	}()
	for scan.Scan() {
		if plan.churn && strings.HasPrefix(scan.Text(), "OBSERVER_RESOURCE ") {
			if closed != rounds || samples != closed-1 {
				t.Fatal("resource event out of order")
			}
			resourceSample(t, scan.Text(), "OBSERVER_RESOURCE", rounds)
			samples++
			continue
		}
		if strings.HasPrefix(scan.Text(), "OBSERVER_IDLE ") {
			if idle >= len(plan.idleChecks) || samples != plan.rounds || closed != plan.rounds {
				t.Fatal("idle event out of order")
			}
			resourceSample(t, scan.Text(), "OBSERVER_IDLE", plan.idleChecks[idle]*1000)
			idle++
			continue
		}
		label, ok := strings.CutPrefix(scan.Text(), "OBSERVER_INBOUND ")
		if !ok {
			continue
		}
		switch label {
		case "rules-closed":
			if scenario != "profile-target" || rounds != 1 || retired != 0 || stage != "start" {
				t.Fatal("retired rules out of order")
			}
			retired++
			t.Log("LAB held_backend=closed active=0 listeners=0")
			stage = label
		case "handoff":
			if !plan.profile || handoffs+1 != rounds || closed != 0 || stage != "start" && stage != "rules-closed" {
				t.Fatal("profile handoff out of order")
			}
			handoffs++
			stage = label
		case "released":
			if direct && !plan.churn || closed+handoffs+1 != rounds || stage != "close" {
				t.Fatal("release out of order")
			}
			closed++
			if plan.holding(rounds - 1) {
				t.Log("LAB held_backend=closed active=0 listeners=0")
			}
			stage = label
		case "construct", "start", "identity", "ready", "drain", "close", "complete":
			stage = label
		default:
			t.Fatal("unrecognized test event")
		}
		if stage != "ready" {
			continue
		}
		if rounds >= plan.rounds || ((!direct || plan.churn) && closed+handoffs != rounds) ||
			plan.profile && closed != 0 || len(control.AllNodes()) != 2 {
			t.Fatal("unexpected node count with two rules")
		}
		if rounds == 1 && scenario == "both" {
			if err := user.Close(); err != nil {
				t.Fatal("caller shutdown")
			}
			user = newCaller()
			next, err := user.Up(ctx)
			if err != nil || next == nil || next.Self == nil || next.Self.ID != st.Self.ID || next.BackendState != "Running" || len(control.AllNodes()) != 2 {
				t.Fatal("caller identity after restart")
			}
		}
		id, ip := findPeer(t, ctx, user)
		if prior != "" && id != prior {
			t.Fatal("duplicate node after reload")
		}
		prior = id
		if rounds == 1 || plan.profile && rounds > 1 {
			t.Logf("LAB gap_ms=%d", time.Since(priorDone).Milliseconds())
			if plan.quiet > 0 {
				begin := time.Now()
				labDelay(t, ctx, plan.quiet)
				t.Logf("LAB quiet_ms=%d", time.Since(begin).Milliseconds())
			}
		}
		if rounds == 1 && scenario == "traffic" {
			requireFixtureTraffic(t, ctx, user, ip)
		}
		for pair := 0; pair < plan.pairs(rounds); pair++ {
			for position := 0; position < 2; position++ {
				if exchange.roundTrip(t, ctx, user, ip, rounds+pair, position) {
					requests++
				} else if plan.mode == "next-same" {
					// A separate diagnostic request, after the first failure
					// has already failed the test. Never retry it again.
					if !exchange.roundTrip(t, ctx, user, ip, rounds, position) {
						t.Fatal("follow-up not delivered")
					}
					requests++
				}
			}
		}
		// Do not write to the retained pair until both new dials and
		// payloads have been checked. A warmup could hide a first failure.
		if scenario == "profile-held" && rounds == 1 {
			exchange.verifyContinuation(t)
			requests += 2
		}
		priorDone = time.Now()
		if received != nil {
			if n, err := received.Write([]byte{byte(rounds + 1)}); err != nil || n != 1 {
				t.Fatal("stock round receipt")
			}
		}
		rounds++
	}
	if scan.Err() != nil {
		t.Fatal("test event read failed")
	}
	err = cmd.Wait()
	waited = true
	if err != nil || stage != "complete" || rounds != plan.rounds || ((!direct || plan.churn) && closed+handoffs != rounds) || (plan.churn && samples != rounds) || idle != len(plan.idleChecks) || len(control.AllNodes()) != 2 {
		t.Fatalf("lab stage=%s rounds=%d nodes=%d", stage, rounds, len(control.AllNodes()))
	}
	if plan.profile {
		if closed != 1 || handoffs != rounds-1 || (retired == 1) != (scenario == "profile-target") {
			t.Fatal("incomplete profile lifecycle")
		}
		t.Logf("LAB handoffs=%d transport=preserved shutdown=verified", handoffs)
	}
	if exchange.missed {
		if !t.Failed() || !plan.follow(1) {
			t.Fatal("unexpected first port outcome")
		}
		if scenario == "next-same" {
			if requests != 4 {
				t.Fatal("missing follow-up")
			}
			t.Log("LAB same_port=verified first_accepts=1 second_accepts=1 bytes_each=4096 released=true")
		} else {
			if requests != 3 {
				t.Fatal("unexpected port count")
			}
			t.Log("LAB next_port=verified prior_accepts=0 prior_bytes=0 second_bytes=4096 released=true")
		}
		return
	}
	if requests == 0 {
		t.Fatal("missing traffic")
	}
	t.Logf("LAB inbound=pass rounds=%d rules=2 nodes=2 distinct_outbound_nodes=1 requests=%d tx_bytes=%d rx_bytes=%d", rounds, requests, 4096*requests, 4096*requests)
}

type labExchange struct {
	plan       labPlan
	held       []func()
	continuing [2]net.Conn
	receipt    io.Writer
	events     *bufio.Scanner
	missed     bool
}

func (x *labExchange) roundTrip(t *testing.T, ctx context.Context, s *tsnet.Server, ip netip.Addr, round, position int) bool {
	t.Helper()
	rule := x.plan.portIndex(round, position)
	follow := x.plan.follow(round)
	first := position == 0 && !x.missed
	var trace *firstDialTrace
	if x.plan.timing && follow && first {
		trace = observeFirstDial(t, ctx, s)
	}
	dial, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	started := time.Now()
	c, err := s.Dial(dial, "tcp", netip.AddrPortFrom(ip, uint16(18081+rule)).String())
	elapsed := time.Since(started)
	kept := false
	defer func() {
		if !kept && c != nil {
			closeLabSocket(t, c)
		}
	}()
	if trace != nil {
		trace.stop()
	}
	if first {
		t.Logf("LAB first_port_round=%d dial_ms=%d", round, elapsed.Milliseconds())
	} else if position == 0 {
		t.Logf("LAB same_dial_ms=%d", elapsed.Milliseconds())
	}
	if follow && first {
		// Send a single test-only process signal. There is no extra overlay
		// packet before the next independent application request.
		value := byte(1)
		if err != nil {
			value = 0
		}
		if n, e := x.receipt.Write([]byte{value}); e != nil || n != 1 {
			t.Fatal("first port signal")
		}
		if trace != nil {
			trace.report(t, ctx, s, started, x.events)
		}
	}
	if follow && position == 1 {
		t.Logf("LAB next_dial_ms=%d", elapsed.Milliseconds())
	}
	if err != nil {
		reportPath(t, ctx, s, ip, errors.Is(err, context.DeadlineExceeded) || errors.Is(dial.Err(), context.DeadlineExceeded), started, !follow && !x.plan.profile)
		if follow && first {
			// Keep the initial failure even if every later request works.
			t.Errorf("overlay dial round=%d rule=%d", round, rule)
			x.missed = true
			return false
		}
		t.Fatalf("overlay dial round=%d rule=%d", round, rule)
	}
	if err := c.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		t.Fatal("overlay deadline")
	}
	payload := bytes.Repeat([]byte{byte(11 + round*2 + rule)}, 4096)
	if n, err := c.Write(payload); err != nil || n != len(payload) {
		t.Fatal("overlay send")
	}
	if x.plan.holding(round) {
		heldReply(t, c, payload, rule, &x.held)
		kept = true
		return true
	}
	if x.plan.mode == "profile-held" && round == 0 {
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, payload) {
			t.Fatal("initial retained payload")
		}
		x.continuing[rule] = c
		kept = true
		t.Logf("LAB overlay_round=%d rule=%d verified_bytes=%d", round, rule, len(got))
		return true
	}
	got, err := io.ReadAll(io.LimitReader(c, int64(len(payload)+1)))
	if err != nil || !bytes.Equal(payload, got) {
		t.Fatal("overlay payload or EOF")
	}
	t.Logf("LAB overlay_round=%d rule=%d verified_bytes=%d", round, rule, len(got))
	return true
}

func (x *labExchange) verifyContinuation(t *testing.T) {
	for rule, c := range x.continuing {
		if c == nil || c.SetDeadline(time.Now().Add(6*time.Second)) != nil {
			t.Fatal("retained socket unavailable")
		}
		payload := bytes.Repeat([]byte{byte(11 + 2*2 + rule)}, 4096)
		if n, err := c.Write(payload); err != nil || n != len(payload) {
			t.Fatal("continuation send")
		}
		got, err := io.ReadAll(io.LimitReader(c, int64(len(payload)+1)))
		if err != nil || !bytes.Equal(payload, got) {
			t.Fatal("continuation reply or EOF")
		}
		t.Logf("LAB continued_rule=%d verified_bytes=%d", rule, len(got))
		closeLabSocket(t, c)
		x.continuing[rule] = nil
	}
}

type stackChange struct {
	at time.Time
	stackCounts
}

type firstDialTrace struct {
	prior   time.Time
	online  bool
	changes [32]stackChange
	count   int
	stop    func()
}

func localHandshake(t *testing.T, ctx context.Context, s *tsnet.Server) (time.Time, bool) {
	t.Helper()
	lc, err := s.LocalClient()
	if err != nil {
		t.Fatal("test local client")
	}
	check, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	st, err := lc.Status(check)
	if err == nil && st != nil && len(st.Peer) == 1 {
		for _, p := range st.Peer {
			if p != nil {
				return p.LastHandshake, p.Online
			}
		}
	}
	t.Fatal("test peer status")
	return time.Time{}, false
}

// Sample the existing caller's netstack, without issuing any traffic or
// affecting its dial. Do not perform logging or LocalAPI I/O while sampling.
func observeFirstDial(t *testing.T, ctx context.Context, s *tsnet.Server) *firstDialTrace {
	t.Helper()
	var d firstDialTrace
	d.prior, d.online = localHandshake(t, ctx, s)
	read := labCounters(t, s.Sys().Netstack.Get())
	stop, done := make(chan struct{}), make(chan struct{})
	d.stop = func() { close(stop); <-done }
	go func() {
		defer close(done)
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		var previous stackCounts
		observe := func() {
			current := read()
			if current == previous {
				return
			}
			if d.count < len(d.changes) {
				d.changes[d.count] = stackChange{time.Now(), current}
			}
			d.count++
			previous = current
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				observe()
				return
			case <-ticker.C:
				observe()
			}
		}
	}()
	return &d
}

func (d *firstDialTrace) report(t *testing.T, ctx context.Context, s *tsnet.Server, started time.Time, events *bufio.Scanner) {
	t.Helper()
	after, _ := localHandshake(t, ctx, s)
	age, changed := int64(-1), int64(-1)
	if !d.prior.IsZero() && !d.prior.After(started) {
		age = started.Sub(d.prior).Milliseconds()
	}
	if after.After(started) {
		changed = after.Sub(started).Milliseconds()
	}
	t.Logf("LAB peer_online=%t prior_age_ms=%d current_handshake_ms=%d", d.online, age, changed)
	if d.count == 0 || d.count > len(d.changes) {
		t.Fatal("missing or truncated counter history")
	}
	for _, r := range d.changes[:d.count] {
		if r.tx < 0 || r.rx < 0 || r.retrans < 0 || r.at.Before(started) {
			t.Fatal("unexpected caller counters")
		}
		t.Logf("LAB caller_ms=%d tx=%d rx=%d retrans=%d", r.at.Sub(started).Milliseconds(), r.tx, r.rx, r.retrans)
	}
	for events.Scan() {
		line := events.Text()
		if strings.HasPrefix(line, "OBSERVER_INBOUND ") {
			t.Fatal("counter signal out of order")
		}
		if !strings.HasPrefix(line, "OBSERVER_TCP ") {
			continue
		}
		var v stackCounts
		const format = "OBSERVER_TCP %d %d %d"
		n, err := fmt.Sscanf(line, format, &v.tx, &v.rx, &v.retrans)
		if err != nil || n != 3 || v.tx < 0 || v.rx < 0 || v.retrans < 0 || line != fmt.Sprintf(format, v.tx, v.rx, v.retrans) {
			t.Fatal("invalid receiver counters")
		}
		t.Logf("LAB receiver_tx=%d rx=%d retrans=%d", v.tx, v.rx, v.retrans)
		return
	}
	t.Fatal("no receiver counters")
}

func reportPath(t *testing.T, ctx context.Context, s *tsnet.Server, ip netip.Addr, expired bool, started time.Time, diagnose bool) {
	t.Helper()
	lc, err := s.LocalClient()
	if err != nil {
		t.Log("LAB status=unavailable")
		return
	}
	check, cancel := context.WithTimeout(ctx, time.Second)
	st, err := lc.Status(check)
	cancel()
	if err == nil && st != nil && len(st.Peer) == 1 {
		for _, p := range st.Peer {
			if p != nil {
				if p.LastHandshake.After(started) {
					t.Logf("LAB handshake_ms=%d", p.LastHandshake.Sub(started).Milliseconds())
				}
				t.Logf("LAB map=%t engine=%t magicsock=%t new_handshake=%t", p.InNetworkMap, p.InEngine, p.InMagicSock, p.LastHandshake.After(started))
			}
		}
	}
	if !diagnose {
		t.Logf("LAB deadline=%t probes=false", expired)
		return
	}
	// The first dial already failed. Probe only this fixture's other test
	// node for a diagnostic, without retrying or accepting a failed dial.
	disco := fixturePing(ctx, s, ip, tailcfg.PingDisco)
	tsmp := fixturePing(ctx, s, ip, tailcfg.PingTSMP)
	t.Logf("LAB deadline=%t disco=%t tsmp=%t", expired, disco, tsmp)
}

func fixturePing(ctx context.Context, s *tsnet.Server, ip netip.Addr, kind tailcfg.PingType) bool {
	lc, err := s.LocalClient()
	if err != nil {
		return false
	}
	ping, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	r, err := lc.Ping(ping, ip, kind)
	return err == nil && r != nil && r.Err == ""
}

// This separate workload models a peer already sending periodic TSMP
// traffic. It never turns a failure of the immediate TCP case into a pass.
func requireFixtureTraffic(t *testing.T, ctx context.Context, s *tsnet.Server, ip netip.Addr) {
	t.Helper()
	start := time.Now()
	wait, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	for {
		if fixturePing(wait, s, ip, tailcfg.PingTSMP) {
			t.Logf("LAB first_tsmp_ms=%d", time.Since(start).Milliseconds())
			return
		}
		select {
		case <-wait.Done():
			t.Fatal("missing fixture traffic")
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Keep each original client socket open until the owner has actually
// stopped. Read completion is inspected separately from the next dial.
func heldReply(t *testing.T, c net.Conn, payload []byte, rule int, checks *[]func()) {
	t.Helper()
	reply := make([]byte, len(payload))
	if _, err := io.ReadFull(c, reply); err != nil || !bytes.Equal(reply, payload) {
		t.Fatal("held payload")
	}
	t.Logf("LAB held_rule=%d verified_bytes=%d", rule, len(reply))
	result := make(chan string, 1)
	go func() {
		var extra [1]byte
		n, err := c.Read(extra[:])
		switch {
		case n != 0:
			result <- "data"
		case errors.Is(err, io.EOF):
			result <- "eof"
		case errors.Is(err, syscall.ECONNRESET):
			result <- "reset"
		case errors.Is(err, os.ErrDeadlineExceeded):
			result <- "timeout"
		default:
			result <- "other"
		}
	}()
	*checks = append(*checks, func() {
		state := <-result
		t.Logf("LAB old_rule=%d end=%s", rule, state)
		if state != "eof" && state != "reset" {
			t.Error("held client did not observe shutdown")
		}
		closeLabSocket(t, c)
	})
}

func closeLabSocket(t *testing.T, c net.Conn) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Error("caller socket close")
	}
}

func resourceSample(t *testing.T, line, event string, expected int) {
	t.Helper()
	var number, count, routines int
	var heap uint64
	format := event + " %d %d %d %d"
	n, err := fmt.Sscanf(line, format, &number, &count, &routines, &heap)
	if err != nil || n != 4 || number < expected || count < 1 || routines < 1 || heap == 0 ||
		fmt.Sprintf(format, number, count, routines, heap) != line {
		t.Fatal("invalid resource event")
	}
	if event == "OBSERVER_IDLE" {
		t.Logf("LAB idle_ms=%d fd=%d goroutines=%d heap=%d", number, count, routines, heap)
		return
	}
	if number != expected {
		t.Fatal("unexpected shutdown count")
	}
	t.Logf("LAB closed=%d fd=%d goroutines=%d heap=%d", number, count, routines, heap)
}
