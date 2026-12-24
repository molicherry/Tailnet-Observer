//go:build linux && integration

// Compiled against the exact same upstream twice, with and without the
// Observer patches. This test only runs inside a loopback-only namespace.
package transport_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"tailscale.com/ipn/store/mem"
	"tailscale.com/net/netns"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

func labNode(t *testing.T, ctx context.Context, controlURL, name string) (*tsnet.Server, netip.Addr) {
	t.Helper()
	s := &tsnet.Server{ControlURL: controlURL, Hostname: name, Dir: t.TempDir(), Store: new(mem.Store), Ephemeral: true, Logf: logger.Discard, UserLogf: logger.Discard}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error("node close failed")
		}
	})
	state, err := s.Up(ctx)
	if err != nil || state == nil || state.Self == nil || len(state.TailscaleIPs) == 0 || state.BackendState != "Running" {
		t.Fatal("isolated node startup failed")
	}
	// Wait for a DERP frame. A node being Running is not proof that the
	// other endpoint can deliver its first packet yet.
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		ms := s.Sys().MagicSock.Get()
		if r := ms.GetLastNetcheckReport(ctx); r != nil && r.PreferredDERP != 0 && !s.Sys().HealthTracker.Get().GetDERPRegionReceivedTime(r.PreferredDERP).IsZero() {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("relay handshake timeout")
		case <-tick.C:
		}
	}
	return s, state.TailscaleIPs[0]
}

type metric struct {
	Tx uint64 `json:"tx_bytes"`
	Rx uint64 `json:"rx_bytes"`
}

type transportReading struct {
	paths             map[string]metric
	received, missing *uint64
}

func sample(ctx context.Context, s *tsnet.Server) (*transportReading, error) {
	lc, err := s.LocalClient()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/observer/full", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Observer-Passive", "1")
	res, err := lc.DoLocalRequest(req)
	if err != nil {
		return nil, err
	}
	var f struct {
		Peers    map[string]struct{ Paths map[string]metric }
		Quality  map[string]struct{ Received, Missing *uint64 }
		Revision string
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&f)
	if errors.Join(err, res.Body.Close()) != nil || res.StatusCode != 200 || f.Revision != "495fc46e0376ace00c2c941cafd9d43a7be01e73" || len(f.Peers) != 1 {
		return nil, errors.New("unexpected local core response")
	}
	for id, peer := range f.Peers {
		if len(peer.Paths) == 4 {
			q := f.Quality[id]
			return &transportReading{paths: peer.Paths, received: q.Received, missing: q.Missing}, nil
		}
	}
	return nil, errors.New("missing counters")
}

// TestTransport uses a single full-duplex stream and checks every byte.
// Power, system TUN performance and production Tailnet access are out of scope.
func TestTransport(t *testing.T) { runTransport(t, 0, 5*time.Millisecond) }

// TestSustainedTransport adds 16 MiB of warmup and 256 MiB of measured
// traffic in each direction. The original latency workload is unchanged.
func TestSustainedTransport(t *testing.T) { runTransport(t, 4096, 5*time.Millisecond) }

// TestPeriodicTransport leaves the sender and receiver busy across a
// 30-second poll. A run too short for the second read is inconclusive
// and fails even when its payload is intact.
func TestPeriodicTransport(t *testing.T) { runTransport(t, 32768, 30*time.Second) }

func runTransport(t *testing.T, blocks int, interval time.Duration) {
	stream := blocks > 0
	periodic := interval == 30*time.Second
	ifaces, err := net.Interfaces()
	if err != nil || len(ifaces) != 1 || ifaces[0].Flags&net.FlagLoopback == 0 {
		t.Fatal("requires --network none")
	}
	mode := os.Getenv("LAB_MODE")
	if !slices.Contains([]string{"stock", "off", "read", "blocked"}, mode) {
		t.Fatal("unexpected test mode")
	}
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	limit := 55 * time.Second
	if periodic {
		limit = 92 * time.Second
	}
	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()
	derp := integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1")
	control := &testcontrol.Server{DERPMap: derp, Logf: logger.Discard}
	controller := httptest.NewServer(control)
	control.HTTPTestServer = controller
	t.Cleanup(controller.Close)
	a, _ := labNode(t, ctx, controller.URL, "sender")
	b, ip := labNode(t, ctx, controller.URL, "receiver")
	ln, err := b.Listen("tcp", ":18080")
	if err != nil {
		t.Fatal("overlay listen failed")
	}
	defer func() {
		if err := ln.Close(); err != nil {
			t.Error("listener close failed")
		}
	}()
	deadline, _ := ctx.Deadline()
	echoed := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			echoed <- err
			return
		}
		if err = conn.SetDeadline(deadline); err == nil {
			_, err = io.Copy(conn, conn)
		}
		echoed <- errors.Join(err, conn.Close())
	}()
	client, err := a.Dial(ctx, "tcp", netip.AddrPortFrom(ip, 18080).String())
	if err != nil {
		t.Fatal("overlay dial failed")
	}
	defer func() {
		if client != nil {
			if err := client.Close(); err != nil {
				t.Error("client close failed")
			}
		}
	}()
	if client.SetDeadline(deadline) != nil {
		t.Fatal("deadline failed")
	}
	payload := bytes.Repeat([]byte("lab-data"), 4096)
	reply := make([]byte, len(payload))
	exchange := func() {
		if n, err := client.Write(payload); err != nil || n != len(payload) {
			t.Fatal("write failed")
		}
		if _, err := io.ReadFull(client, reply); err != nil || !bytes.Equal(payload, reply) {
			t.Fatal("echo mismatch")
		}
	}
	for range 4 {
		exchange()
	}
	var first, last string
	if stream {
		if err := streamBlocks(ctx, client, 256); err != nil {
			t.Fatal("stream warmup")
		}
		first = endpointFamily(ctx, a)
	}
	monitoring := mode == "read" || mode == "blocked"
	var before *transportReading
	if monitoring {
		before, err = sample(ctx, a)
		if err != nil {
			t.Fatal("baseline snapshot failed")
		}
	}
	// The consumer writes its last observed interval before signaling
	// completion. The test reads it only after receiving that signal.
	var readSpan time.Duration
	stop := make(chan struct{})
	finished := make(chan int, 1)
	if monitoring {
		started := make(chan struct{})
		go func() {
			n := 0
			var firstRead time.Time
			var polls <-chan time.Time
			if periodic && mode == "read" {
				firstRead = time.Now()
				ticker := time.NewTicker(interval)
				defer ticker.Stop()
				polls = ticker.C
			}
			defer func() { finished <- n }()
			for {
				if _, err := sample(ctx, a); err != nil {
					if n == 0 {
						close(started)
					}
					n = -1
					return
				}
				n++
				if !firstRead.IsZero() {
					readSpan = time.Since(firstRead)
				}
				if n == 1 {
					close(started)
				}
				if mode == "blocked" {
					select {
					case <-stop:
					case <-ctx.Done():
					}
					return
				}
				if !periodic {
					polls = time.After(interval)
				}
				select {
				case <-stop:
					return
				case <-ctx.Done():
					return
				case <-polls:
				}
			}
		}()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("blocked sampler setup")
		}
	}
	const rounds = 48
	samples := make([]int64, 0, rounds)
	begin := time.Now()
	expected := uint64(rounds * len(payload))
	var transferErr error
	if stream {
		expected = uint64(blocks) * 65536
		transferErr = streamBlocks(ctx, client, blocks)
	} else {
		for range rounds {
			start := time.Now()
			exchange()
			samples = append(samples, time.Since(start).Microseconds())
		}
	}
	elapsed := time.Since(begin)
	close(stop)
	if stream {
		last = endpointFamily(ctx, a)
	}
	count := 0
	path := "unobserved"
	if monitoring {
		select {
		case count = <-finished:
		case <-ctx.Done():
			t.Fatal("sampler shutdown")
		}
		if count < 1 || mode == "blocked" && count != 1 || stream && mode == "read" && count < 2 {
			t.Fatal("sampler failure")
		}
		if periodic && mode == "read" && readSpan < interval {
			t.Fatal("missing periodic snapshot")
		}
		after, err := sample(ctx, a)
		if err != nil {
			t.Fatal("final snapshot failed")
		}
		// Exercise the actual WireGuard -> magicsock -> LocalAPI chain.
		// Only compare quiescent boundaries. A mid-transfer observation
		// can legitimately omit a concurrent two-counter publication.
		if before.received == nil || after.received == nil || *after.received <= *before.received ||
			before.missing == nil || after.missing == nil || *after.missing < *before.missing {
			t.Fatal("missing or discontinuous passive receive counters")
		}
		var tx, rx uint64
		var kinds []string
		for _, k := range []string{"derp", "direct_ipv4", "direct_ipv6", "peer_relay"} {
			l, ok := before.paths[k]
			r, ok2 := after.paths[k]
			if !ok || !ok2 || r.Tx < l.Tx || r.Rx < l.Rx {
				t.Fatal("counter discontinuity")
			}
			tx += r.Tx - l.Tx
			rx += r.Rx - l.Rx
			if l != r {
				kinds = append(kinds, k)
			}
		}
		if tx < expected || rx < expected {
			t.Fatal("missing encrypted traffic")
		}
		path = strings.Join(kinds, "+")
	}
	if transferErr != nil {
		t.Fatal("stream integrity")
	}
	if client.Close() != nil {
		t.Fatal("client close failed")
	}
	client = nil
	select {
	case err := <-echoed:
		if err != nil {
			t.Fatal("echo close failed")
		}
	case <-ctx.Done():
		t.Fatal("echo timeout")
	}
	if periodic {
		if elapsed < interval {
			t.Fatal("measurement shorter than polling period")
		}
		t.Logf("LAB periodic=%s bytes_each=%d elapsed_us=%d samples=%d path=%s before=%s after=%s procs=%d read_span_ms=%d", mode, expected, elapsed.Microseconds(), count, path, first, last, runtime.GOMAXPROCS(0), readSpan.Milliseconds())
		return
	}
	if stream {
		t.Logf("LAB stream=%s bytes_each=%d elapsed_us=%d samples=%d path=%s before=%s after=%s procs=%d", mode, expected, elapsed.Microseconds(), count, path, first, last, runtime.GOMAXPROCS(0))
		return
	}
	slices.Sort(samples)
	fmt.Printf("LAB mode=%s bytes_each=%d rounds=%d p50_us=%d p95_us=%d elapsed_us=%d samples=%d path=%s GOMAXPROCS=%d\n", mode, len(payload), rounds, samples[rounds/2-1], samples[(rounds*95+99)/100-1], elapsed.Microseconds(), count, path, runtime.GOMAXPROCS(0))
}

// The continuous workload keeps a single full-duplex TCP stream busy.
// Include an increasing block index to catch duplicates or reordering.
// No timing result is usable until the sender and receiver both finish.
func streamBlocks(ctx context.Context, c net.Conn, blocks int) (err error) {
	writeDone := make(chan error, 1)
	interrupted := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { interrupted <- c.SetDeadline(time.Now()) })
	defer func() {
		if !stop() {
			err = errors.Join(err, ctx.Err(), <-interrupted)
		}
	}()
	go func() {
		buf := bytes.Repeat([]byte("lab-data"), 8192)
		for index := 0; index < blocks; index++ {
			if err := ctx.Err(); err != nil {
				writeDone <- err
				return
			}
			binary.LittleEndian.PutUint64(buf, uint64(index))
			if n, err := c.Write(buf); err != nil || n != len(buf) {
				writeDone <- errors.Join(err, io.ErrShortWrite, c.SetReadDeadline(time.Now()))
				return
			}
		}
		writeDone <- nil
	}()
	expected := bytes.Repeat([]byte("lab-data"), 8192)
	got := make([]byte, len(expected))
	for index := 0; index < blocks; index++ {
		binary.LittleEndian.PutUint64(expected, uint64(index))
		if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, expected) {
			return errors.Join(errors.New("stream verification failed"), err, c.SetWriteDeadline(time.Now()), <-writeDone)
		}
	}
	return <-writeDone
}

// Classify only the endpoint present at an observed boundary. There is
// no path inference for intermediate packets or an absent address.
func endpointFamily(ctx context.Context, s *tsnet.Server) string {
	lc, err := s.LocalClient()
	if err != nil {
		return "unknown"
	}
	st, err := lc.Status(ctx)
	if err != nil || st == nil || len(st.Peer) != 1 {
		return "unknown"
	}
	for _, p := range st.Peer {
		if p == nil || !p.InEngine || p.PeerRelay != "" {
			return "unknown"
		}
		addr, err := netip.ParseAddrPort(p.CurAddr)
		if err != nil || addr.Port() == 0 {
			return "unknown"
		}
		if addr.Addr().Unmap().Is4() {
			return "v4"
		}
		return "v6"
	}
	return "unknown"
}
