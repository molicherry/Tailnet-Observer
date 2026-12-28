//go:build integration && resourcelab && (windows || linux)

// These measurements are process-local. Run without the race detector for
// numbers and separately with it for correctness. No production VPN or
// machine identity participates, even when run on a logged-in workstation.
package phase3_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/embedded"
	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

const (
	nodes      = 50
	writers    = 10
	active     = 10
	heartbeats = 5
	interval   = 30 * time.Second
	pin        = "100.64.0.50"
	workerEnv  = "OBSERVER_TEST_P3_RESOURCE_CHILD"
)

func node(i int) string { return fmt.Sprintf("lab-%02d", i) }

type reading struct {
	at  time.Time
	cpu time.Duration
	rss uint64
}

func percent(a, b reading) float64 {
	return 100 * float64(b.cpu-a.cpu) / float64(b.at.Sub(a.at))
}

type setup struct {
	Index      int
	Addr       string
	Credential string
	Mode       protocol.AgentMode
	Agent      string
	Namespace  protocol.NamespaceBinding
	Smoke      bool
}

type stats struct {
	Idle, Min, Max, Mean uint64
	IdleCPU, CPU         float64
	Tx, Rx, Samples      int64
	WindowMS             int64
	Connections          connectionStats
}

type connectionStats struct {
	Connects, Rejected, SystemTimeout, Deadline, Slow, WorstMS int64
}

type connectionCounters struct {
	connects, rejected      atomic.Int64
	systemTimeout, deadline atomic.Int64
	slow, worst             atomic.Int64
}

// Count connection attempts after the synthetic outage gate.
// Report no addresses or system error strings.
func (w *connectionCounters) connected(elapsed time.Duration, err error) {
	w.connects.Add(1)
	for {
		old := w.worst.Load()
		if elapsed.Nanoseconds() <= old || w.worst.CompareAndSwap(old, elapsed.Nanoseconds()) {
			break
		}
	}
	if elapsed >= time.Second {
		w.slow.Add(1)
	}
	if err != nil {
		w.rejected.Add(1)
		if errors.Is(err, nativeTimeout) {
			w.systemTimeout.Add(1)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			w.deadline.Add(1)
		}
	}
}

func (w *connectionCounters) snapshot() connectionStats {
	return connectionStats{
		Connects: w.connects.Load(), Rejected: w.rejected.Load(),
		SystemTimeout: w.systemTimeout.Load(), Deadline: w.deadline.Load(),
		Slow: w.slow.Load(), WorstMS: time.Duration(w.worst.Load()).Milliseconds(),
	}
}

func (s connectionStats) log(t *testing.T, p *participant) {
	t.Helper()
	t.Logf("writer=%d connects=%d errors=%d "+timeoutLabel+"=%d deadlines=%d slow_connects=%d worst_ms=%d challenges=%d registrations=%d uploads=%d",
		p.in.Index, s.Connects, s.Rejected, s.SystemTimeout, s.Deadline, s.Slow, s.WorstMS,
		p.challenges.Load(), p.registrations.Load(), p.uploads.Load())
}

type instrument struct {
	index                   int
	endpoint                string
	status                  []byte
	mode                    protocol.AgentMode
	rx, tx, reads, captures atomic.Int64
	offline                 atomic.Bool
	blocked                 atomic.Int64
	onAttempt               func(blocked bool)
	onConnect               func(time.Duration, error)
	beforeConnect           func(context.Context) error
	pipeConnect             func(context.Context) (net.Conn, error)
}

type measuredConn struct {
	net.Conn
	a      *instrument
	remote net.Addr
}

func (c measuredConn) RemoteAddr() net.Addr { return c.remote }
func (c measuredConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.a.rx.Add(int64(n))
	return n, err
}
func (c measuredConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.a.tx.Add(int64(n))
	return n, err
}

func (a *instrument) Verify(ctx context.Context, self string, ip netip.Addr, server string) error {
	if node(a.index) != self || ip.String() != pin || server != node(nodes-1) {
		return sdk.ErrPeerVerificationFailed
	}
	return ctx.Err()
}

func (a *instrument) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	return a.DialContext(ctx, network, addr)
}

func (a *instrument) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" || addr != pin+":8080" {
		return nil, sdk.ErrPeerVerificationFailed
	}
	if a.pipeConnect == nil {
		dst, err := netip.ParseAddrPort(a.endpoint)
		if err != nil || dst.Addr().String() != "127.0.0.1" || dst.Port() == 0 {
			return nil, sdk.ErrPeerVerificationFailed
		}
	} else if a.endpoint != "lab-pipe" {
		return nil, sdk.ErrPeerVerificationFailed
	}
	offline := a.offline.Load()
	if a.onAttempt != nil {
		a.onAttempt(offline)
	}
	if offline {
		a.blocked.Add(1)
		return nil, sdk.ErrTailnetUnreachable
	}
	var started time.Time
	if a.onConnect != nil {
		started = time.Now()
	}
	var c net.Conn
	var err error
	// Only the isolated short recovery test injects a failure here. Keep
	// destination validation and the chosen transport independent of it.
	if a.beforeConnect != nil {
		err = a.beforeConnect(ctx)
	}
	if err == nil {
		if a.pipeConnect != nil {
			c, err = a.pipeConnect(ctx)
		} else {
			c, err = (&net.Dialer{}).DialContext(ctx, network, a.endpoint)
		}
	}
	if a.onConnect != nil {
		a.onConnect(time.Since(started), err)
	}
	if err != nil {
		return nil, err
	}
	return measuredConn{c, a, net.TCPAddrFromAddrPort(netip.MustParseAddrPort(addr))}, nil
}

func (a *instrument) Status(ctx context.Context) ([]byte, error) {
	a.reads.Add(1)
	return bytes.Clone(a.status), ctx.Err()
}

func (a *instrument) Capture(ctx context.Context) (full.Frame, error) {
	// The sampler reads the core before and after collecting host status.
	sample := uint64((a.captures.Add(1) + 1) / 2)
	f := full.Frame{Self: node(a.index), Revision: ingest.FullRevision, Source: fmt.Sprintf("mc-%032x", a.index+1), Peers: map[string]protocol.CorePeer{}}
	if a.mode == protocol.AgentModeEmbedded {
		f.Revision = ingest.EmbeddedRevision
		f.Dials = &full.DialCounts{Total: sample * 2, Failed: 1}
	}
	for j := 1; j < nodes; j++ {
		p := protocol.CorePeer{Generation: 1, Selected: protocol.PathTypeUnknown, Paths: map[protocol.PathType]protocol.PathCounters{}}
		for _, path := range protocol.CorePaths() {
			p.Paths[path] = protocol.PathCounters{}
		}
		if j <= active {
			p.Selected = protocol.PathTypeDirectIPv4
			p.Paths[p.Selected] = protocol.PathCounters{TxBytes: sample * 128, RxBytes: sample * 64, TxPackets: 2 * sample, RxPackets: sample}
		}
		f.Peers[node((a.index+j)%nodes)] = p
	}
	return f, ctx.Err()
}

func (a *instrument) run(ctx context.Context, in setup, dir string) error {
	token := protocol.NewSecretString(in.Credential)
	defer token.Clear()
	ns := in.Namespace
	if a.mode == protocol.AgentModeEmbedded {
		return embedded.Run(ctx, embedded.Config{Server: ns.ServerURL, ServerNodeID: ns.ServerNodeID, ServerTailnetIP: pin, StateDir: dir, Self: ns.LocalNodeID, Token: token}, a)
	}
	cfg := lite.ContinuousConfig{
		QueuePath: filepath.Join(dir, "outbox.sqlite"), Namespace: ns, AgentID: in.Agent, Token: token,
		Policy: sdk.DialPolicyConfig{ServerBaseURL: ns.ServerURL, TransportMode: ns.Channel, ExpectedServerNodeID: ns.ServerNodeID,
			AllowTailnetHTTP: true, ServerTailnetIP: pin, TailnetDialer: a, Timeout: 10 * time.Second,
			VerifyTailnetPeer: func(ctx context.Context, ip netip.Addr, id string) error {
				return a.Verify(ctx, ns.LocalNodeID, ip, id)
			}},
		Collect: func(ctx context.Context) (protocol.NodeSnapshot, error) {
			data, err := a.Status(ctx)
			if err != nil {
				return protocol.NodeSnapshot{}, err
			}
			return lite.ParseStatus(data, ns.TailnetID)
		},
	}
	if a.mode == protocol.AgentModeFull {
		cfg.ReadCore = a.Capture
	}
	return lite.RunContinuous(ctx, cfg)
}

func newInstrument(t *testing.T, in setup) *instrument {
	t.Helper()
	a := &instrument{index: in.Index, endpoint: in.Addr, mode: in.Mode}
	peers := map[string]any{}
	for j := 1; j < nodes; j++ {
		id := node((in.Index + j) % nodes)
		peer := map[string]any{"ID": id, "Active": j <= active}
		if in.Mode == protocol.AgentModeLite && j <= active {
			// A home relay and peer totals alone prove neither a selected DERP
			// path nor path-specific packet counters. Keep half unobserved.
			peer["Relay"] = "lab"
			peer["TxBytes"], peer["RxBytes"] = 4096, 8192
			if j <= active/2 {
				peer["CurAddr"] = fmt.Sprintf("192.0.2.%d:41641", j)
			}
		}
		peers[id] = peer
	}
	raw, err := json.Marshal(map[string]any{"BackendState": "Running", "Peer": peers,
		"Self": map[string]any{"ID": node(in.Index), "OS": runtime.GOOS, "TailscaleIPs": []string{fmt.Sprintf("100.64.0.%d", in.Index+1)}}})
	if err != nil {
		t.Fatal("encode synthetic status")
	}
	a.status = raw
	return a
}

func runWorker(t *testing.T) {
	var in setup
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 4096)).Decode(&in); err != nil || in.Index < 0 || in.Index >= writers ||
		(in.Mode != protocol.AgentModeFull && in.Mode != protocol.AgentModeEmbedded && in.Mode != protocol.AgentModeLite) || in.Namespace.LocalNodeID != node(in.Index) {
		t.Fatal("invalid child setup")
	}
	a := newInstrument(t, in)
	// Keep the regular budget measurement free from connection timing.
	var connections connectionCounters
	if in.Smoke {
		a.onConnect = connections.connected
	}
	dir := testutil.TempDir(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	wait := func(d time.Duration, exited <-chan struct{}) {
		select {
		case <-ctx.Done():
			t.Fatal("worker timeout")
		case <-exited:
			t.Fatal("writer terminated unexpectedly")
		case <-time.After(d):
		}
	}
	runtime.GC()
	baseline := measure(t)
	if !in.Smoke {
		wait(interval, nil)
	}
	idle := measure(t)
	if a.reads.Load() != 0 || a.tx.Load() != 0 || a.rx.Load() != 0 {
		t.Fatal("unexpected disabled activity")
	}
	result := stats{Idle: idle.rss}
	// The pipeline smoke check has no timed idle phase. Two adjacent
	// clock readings may be identical, so it cannot provide a rate.
	if !in.Smoke {
		if idle.at.Sub(baseline.at) < interval {
			t.Fatal("invalid idle measurement window")
		}
		result.IdleCPU = percent(baseline, idle)
	}
	done := make(chan struct{})
	var runErr error
	go func() { defer close(done); runErr = a.run(ctx, in, dir) }()
	defer func() {
		cancel()
		<-done
		if !errors.Is(runErr, context.Canceled) {
			t.Error("writer cancellation failed")
		}
	}()
	// Ignore startup, connection setup and initial database costs for CPU.
	// Keep those costs in the working-set samples. No forced GC while active.
	count := heartbeats
	if in.Smoke {
		count = 1
	}
	wait(8*time.Second, done)
	start := measure(t)
	tx0, rx0 := a.tx.Load(), a.rx.Load()
	result.Min = start.rss
	last := start
	for j := range count {
		if j > 0 {
			wait(time.Until(start.at.Add(time.Duration(j)*interval)), done)
			last = measure(t)
		}
		result.Min = min(result.Min, last.rss)
		result.Max = max(result.Max, last.rss)
		result.Mean += last.rss
	}
	result.Mean /= uint64(count)
	if count > 1 {
		result.WindowMS = last.at.Sub(start.at).Milliseconds()
		result.CPU = percent(start, last)
		result.Tx = a.tx.Load() - tx0
		result.Rx = a.rx.Load() - rx0
		if result.Tx <= 0 || result.Rx <= 0 {
			t.Fatal("no steady-state traffic")
		}
	}
	if in.Smoke {
		result.Connections = connections.snapshot()
	}
	result.Samples = a.reads.Load()
	expectedCaptures := 2 * result.Samples
	if in.Mode == protocol.AgentModeLite {
		expectedCaptures = 0
	}
	if result.Samples != int64(count) || a.captures.Load() != expectedCaptures {
		t.Fatal("unexpected number of samples")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal("invalid metrics")
	}
	if _, err := fmt.Printf("LAB %s\n", raw); err != nil {
		t.Fatal("failed to write metrics")
	}
}
