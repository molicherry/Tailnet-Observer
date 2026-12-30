//go:build integration && observer_derp_lab && observer_full && ts_omit_logtail

package derpservice

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/net/stun/stuntest"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/tstest/natlab"
	"tailscale.com/types/nettype"
	"tailscale.com/wgengine/magicsock"
)

// The overlay and the TLS bootstrap region are private to this test.
// No production control server, policy, device key or VPN is used.
type pathLab struct {
	t              *testing.T
	ctx            context.Context
	url            string
	fabric         *testFabric
	a, b           *tsnet.Server
	src, dst, site identity
	relay          *plane
	stream         net.Conn
}

func newPathLab(t *testing.T, withUDP bool) *pathLab {
	t.Helper()
	return newPathLabWithRelay(t, withUDP, nil)
}

func newPathLabWithRelay(t *testing.T, withUDP bool, wrap func(net.Listener) net.Listener) *pathLab {
	t.Helper()
	started := time.Now()
	ctrl := labController(t, "", false)
	// testcontrol normally leaves the tailnet's stable identity unset.
	// Model a network which advertises it in *every* map, including the
	// initial response. The client must still resolve it through LocalAPI.
	ctrl.ModifyFirstMapResponse = func(res *tailcfg.MapResponse, _ *tailcfg.MapRequest) {
		if res.Node != nil && res.Node.StableTailnetID.IsZero() {
			res.Node.StableTailnetID = "lab-network"
			ctrl.UpdateNode(res.Node.Clone())
		}
	}
	// testing cancels t.Context *before* cleanup callbacks run. The test
	// link must carry both sides' TCP FIN until the stream has closed.
	// Own its deadline and cancel it last, after all listeners shut down.
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	t.Cleanup(cancel)
	var fabric *testFabric
	if withUDP {
		fabric = loopbackFabric(t, ctrl)
	}
	url := ctrl.HTTPTestServer.URL
	fabric.prepare(0)
	receiver, site := laboratoryNode(t, ctx, url, "lab-relay")
	fabric.prepare(1)
	a, src, as := laboratoryServer(t, ctx, url, "lab-alice")
	fabric.prepare(2)
	b, dst, bs := laboratoryServer(t, ctx, url, "lab-bob")
	t.Logf("three synthetic nodes connected in %s", time.Since(started).Round(time.Millisecond))
	p := &pathLab{t: t, ctx: ctx, url: url, fabric: fabric, a: as, b: bs, src: src, dst: dst, site: site}
	p.wait(12*time.Second, "common network", func() bool {
		for _, pair := range []struct {
			node        *Endpoint
			own, remote identity
		}{{a, src, dst}, {b, dst, src}, {a, src, site}, {b, dst, site}, {receiver, site, src}, {receiver, site, dst}} {
			id, err := pair.node.member(ctx, pair.own, netip.AddrPortFrom(pair.remote.address, 44444).String())
			if err != nil || id != pair.remote.id {
				return false
			}
		}
		return true
	})
	ln, err := receiver.open(ctx, site, DefaultPort)
	if err != nil {
		t.Fatal("private relay listener failed")
	}
	if wrap != nil {
		ln = wrap(ln)
	}
	p.relay = startPlane(ctx, ln, func(ctx context.Context, remote string) (string, error) { return receiver.member(ctx, site, remote) }, recheck)
	t.Cleanup(p.closeRelay)
	l, err := b.open(ctx, dst, 44444)
	if err != nil {
		t.Fatal("test echo listener failed")
	}
	t.Cleanup(func() {
		if l.Close() != nil {
			t.Error("test echo listener cleanup failed")
		}
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		if err := c.SetDeadline(time.Now().Add(150 * time.Second)); err != nil {
			return
		}
		if _, err := io.Copy(c, c); err != nil && ctx.Err() == nil {
			t.Errorf("echo connection failed (%T)", err)
		}
	}()
	p.stream, err = a.connect(ctx, netip.AddrPortFrom(dst.address, 44444), dst.id)
	if err != nil {
		t.Fatal("initial stream failed")
	}
	t.Cleanup(func() {
		if err := p.stream.Close(); err != nil {
			t.Error("stream cleanup failed")
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("stream shutdown timed out")
		}
	})
	p.echo()
	t.Logf("initial TCP echo after %s", time.Since(started).Round(time.Millisecond))
	return p
}

func (p *pathLab) closeRelay() {
	if p.relay != nil {
		if err := p.relay.close(); err != nil {
			p.t.Error("private relay shutdown failed")
		}
		p.relay = nil
	}
}

func (p *pathLab) wait(timeout time.Duration, what string, ready func() bool) {
	p.t.Helper()
	until := time.Now().Add(timeout)
	for !ready() {
		if time.Now().After(until) {
			p.t.Fatalf("timed out waiting for %s", what)
		}
		select {
		case <-p.ctx.Done():
			p.t.Fatal("lab cancelled")
		case <-time.After(320 * time.Millisecond):
		}
	}
}

func (p *pathLab) echo() {
	p.t.Helper()
	p.transfer(8192)
}

func (p *pathLab) transfer(size int) {
	p.t.Helper()
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		p.t.Fatal(err)
	}
	got := make([]byte, len(data))
	if p.stream.SetDeadline(time.Now().Add(8*time.Second)) != nil {
		p.t.Fatal("stream deadline failed")
	}
	n, err := p.stream.Write(data)
	if err != nil || n != len(data) {
		p.t.Fatal("stream write failed")
	}
	if n, err := io.ReadFull(p.stream, got); err != nil || !bytes.Equal(data, got) {
		p.t.Fatalf("lost or corrupted stream data (read %d, err %T)", n, err)
	}
}

func (p *pathLab) request(node *tsnet.Server, mode string, code int, relays ...string) []magicsock.ObserverPathView {
	p.t.Helper()
	self, peer := p.src.id, p.dst.id
	if node == p.b {
		self, peer = peer, self
	}
	method := http.MethodGet
	var body io.Reader
	if mode != "" {
		method = http.MethodPost
		b, err := json.Marshal(map[string]any{"self": self, "peer": peer, "mode": mode, "relays": relays})
		if err != nil {
			p.t.Fatal(err)
		}
		body = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(p.ctx, 3*time.Second)
	defer cancel()
	c, err := node.LocalClient()
	if err != nil {
		p.t.Fatal("missing local API")
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://local-tailscaled.sock/localapi/v0/observer/path", body)
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Observer-Path", "1")
	res, err := c.DoLocalRequest(req)
	if err != nil {
		p.t.Fatalf("local request failed (%T)", err)
	}
	defer res.Body.Close()
	if res.StatusCode != code {
		p.t.Fatalf("unexpected %s %q response %d, want %d", method, mode, res.StatusCode, code)
	}
	if code != http.StatusOK {
		return nil
	}
	var v struct {
		Self  string
		Paths []magicsock.ObserverPathView
	}
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil || v.Self != self {
		p.t.Fatal("invalid local response")
	}
	if len(v.Paths) > 1 || len(v.Paths) == 1 && v.Paths[0].Peer != peer {
		p.t.Fatal("path identity mismatch")
	}
	if len(v.Paths) == 1 && v.Paths[0].Progress != nil {
		p.t.Fatal("unnegotiated selection diagnostics")
	}
	return v.Paths
}

// Use the same negotiated read and local projection as a real client.
// Inspect a fresh snapshot instead of treating UI polls as votes.
func (p *pathLab) pendingEvidence(reason string, target int) bool {
	p.t.Helper()
	c, err := p.a.LocalClient()
	if err != nil {
		p.t.Fatal("local API not available")
	}
	s, err := fullpath.Read(p.ctx, c.DoLocalRequest, p.src.id)
	if err != nil || len(s.Paths) != 1 {
		p.t.Fatal("invalid negotiated path response")
	}
	row := s.Paths[0]
	if row.Reason != reason {
		return false
	}
	v, ok := s.Refs(map[string]string{p.site.id: "site", p.dst.id: "peer"})
	if !ok || len(v) != 1 || v[0].Hints == nil || v[0].Hints.Votes < 1 || v[0].Hints.Target != target || v[0].Hints.Votes >= v[0].Hints.Need {
		p.t.Fatal("missing pending decision evidence")
	}
	p.t.Logf("%s: %d/%d confirmed at sample time", reason, v[0].Hints.Votes, v[0].Hints.Need)
	return true
}

func (p *pathLab) view(node *tsnet.Server) magicsock.ObserverPathView {
	p.t.Helper()
	return p.expectSites(node, 1)
}

func (p *pathLab) expectSites(node *tsnet.Server, n int) magicsock.ObserverPathView {
	p.t.Helper()
	all := p.request(node, "", 200)
	if len(all) != 1 || len(all[0].Relays) != n {
		p.t.Fatal("missing configured path")
	}
	return all[0]
}

func (p *pathLab) bothRelayed() bool {
	return p.view(p.a).Relay == p.site.id && p.view(p.b).Relay == p.site.id
}

// A TTL, an unpaired peer and an unhealthy relay can all prevent a
// handover. Keep only synthetic state transitions and aggregate counters.
// Do not print peer identities, socket addresses or packet contents.
func (p *pathLab) waitManual(timeout time.Duration, what string) {
	p.t.Helper()
	start := time.Now()
	var previous [2]int64
	p.wait(timeout, what, func() bool {
		a, b := p.view(p.a), p.view(p.b)
		at := [2]int64{a.Updated, b.Updated}
		if at != previous {
			previous = at
			counters := p.relay.counters()
			if counters == nil {
				p.t.Fatal("missing relay counters")
			}
			x, y := a.Relays[0], b.Relays[0]
			p.t.Logf("manual +%ds: %s/%s %d/%d active=%t; %s/%s %d/%d active=%t; clients=%d frames=%d/%d denied=%d",
				int(time.Since(start).Seconds()), x.State, a.Reason, x.Quality.Replies, x.Quality.Sent, a.Relay != "",
				y.State, b.Reason, y.Quality.Replies, y.Quality.Sent, b.Relay != "",
				counters.Clients, counters.Received, counters.Sent, counters.Denied)
		}
		return a.Relay == p.site.id && b.Relay == p.site.id
	})
}

func (p *pathLab) verifyFrames() {
	p.t.Helper()
	p.verifySite(p.site, p.relay, 1)
}

func (p *pathLab) verifySite(site identity, relay *plane, n int) {
	p.t.Helper()
	a, b := p.expectSites(p.a, n), p.expectSites(p.b, n)
	if a.Relay != site.id || b.Relay != site.id {
		p.t.Fatal("asymmetric private selection")
	}
	c, err := p.a.LocalClient()
	if err != nil {
		p.t.Fatal("local client unavailable")
	}
	status, err := fullpath.Read(p.ctx, c.DoLocalRequest, p.src.id)
	if err != nil || len(status.Paths) != 1 || status.Paths[0].Relay != site.id || status.Paths[0].Peer != p.dst.id {
		p.t.Fatal("Full client read mismatch")
	}
	if (status.Paths[0].Progress != nil) != (a.Mode == "auto") {
		p.t.Fatal("unexpected active decision evidence")
	}
	old := relay.counters()
	p.echo()
	p.wait(5*time.Second, "transport counters", func() bool {
		x, y := p.expectSites(p.a, n), p.expectSites(p.b, n)
		curr := relay.counters()
		if x.Relay != site.id || y.Relay != site.id {
			p.t.Fatal("path changed during the measured transfer")
		}
		return x.Sent > a.Sent && y.Sent > b.Sent && x.Received > a.Received && y.Received > b.Received && curr.In-old.In >= 16384 && curr.Out-old.Out >= 16384 && curr.Denied == 0
	})
}

func TestObserverPathManual(t *testing.T) {
	p := newPathLab(t, false)
	if len(p.request(p.a, "", 200)) != 0 {
		t.Fatal("enabled by default")
	}
	for _, invalid := range [][]string{nil, {p.src.id}, {p.dst.id}, {p.site.id, p.site.id}, {"not-a-member"}} {
		p.request(p.a, "manual", 409, invalid...)
	}
	p.request(p.a, "manual", 200, p.site.id)
	p.wait(12*time.Second, "remote consent prompt", func() bool { return p.view(p.a).Relays[0].State == "waiting_peer" })
	if p.view(p.a).Relay != "" || len(p.request(p.b, "", 200)) != 0 {
		t.Fatal("unilateral path activation")
	}
	p.echo()
	c, err := p.b.LocalClient()
	if err != nil {
		t.Fatal("local client unavailable")
	}
	if _, err := fullpath.Apply(p.ctx, c.DoLocalRequest, fullpath.Change{Self: p.dst.id, Peer: p.src.id, Mode: "assist", Relays: []string{p.site.id}}); err != nil {
		t.Fatal("Full client apply mismatch")
	}

	p.waitManual(31*time.Second, "mutual private transport")
	p.verifyFrames()
	preset := p.rememberManual()
	if kind, label := p.selected(); kind != "derp" || label != "private/lab-relay" {
		t.Fatalf("private transport missing from Full counters %q %q", kind, label)
	}
	// Withdraw consent while a real TCP stream is in flight. The relay
	// stays up. The reader must observe the local change immediately,
	// the other end must drop its preference, and a fresh mutual choice
	// must not depend on the old session's keys or probe scores.
	ca, err := p.a.LocalClient()
	if err != nil {
		t.Fatal("missing local client")
	}
	if s, err := fullpath.Apply(p.ctx, ca.DoLocalRequest, fullpath.Change{Self: p.src.id, Peer: p.dst.id, Mode: "off"}); err != nil || len(s.Paths) != 0 {
		t.Fatal("could not remove an active choice")
	}
	if _, name := p.selected(); name == "private/lab-relay" {
		t.Fatal("withdrawal still reports a private relay")
	}
	p.wait(8*time.Second, "other end to stop following", func() bool { return p.view(p.b).Relay == "" })
	p.reviewManual(preset)
	p.echo()
	next := p.request(p.a, "manual", 200, p.site.id)
	if len(next) != 1 || next[0].Relay != "" || next[0].Sent != 0 || next[0].Received != 0 {
		t.Fatal("stale private session resurrected")
	}
	p.waitManual(32*time.Second, "new mutual session")
	p.verifyFrames()
	p.closeRelay()
	p.wait(8*time.Second, "relay failure fallback", func() bool { return p.view(p.a).Relay == "" && p.view(p.b).Relay == "" })
	p.echo()
	for _, node := range []*tsnet.Server{p.a, p.b} {
		if len(p.request(node, "off", 200)) != 0 {
			t.Fatal("revoked path retained")
		}
	}
	p.echo()
}

// natlab supplies the physical UDP sockets only. Discovery, WireGuard,
// PeerAPI, both netstacks, the private DERP service, the TLS bootstrap and
// the application TCP stream are real. No socket can reach a LAN or WAN.
type testFabric struct {
	fault     atomic.Pointer[pathFault]
	failed    atomic.Bool
	lost      atomic.Uint64
	nodes     [4]pathListener
	congested atomic.Bool
	siteDelay atomic.Int64
}
type pathFault struct {
	kind  string
	start time.Time
}

// A stable six-millisecond hop becomes slow, bursty, or loses a block
// of traffic. The entire client-client link is shaped, not just probes.
// The two site-to-client legs have their own independent delay.
func (f *testFabric) directDelay() time.Duration {
	if fault := f.fault.Load(); fault != nil {
		age := time.Since(fault.start)
		if age >= 0 {
			switch fault.kind {
			case "slower_site":
				return 65 * time.Millisecond
			case "over_budget":
				return 163 * time.Millisecond
			case "latency":
				return 125 * time.Millisecond
			case "jitter":
				if age%(4*time.Second) < 2*time.Second {
					return 48 * time.Millisecond
				}
			case "loss":
				if age%(6*time.Second) < 1400*time.Millisecond {
					return -1
				}
			}
		}
	}
	return 6 * time.Millisecond
}

type pathListener struct {
	node         *natlab.Machine
	other, extra netip.Addr
	site, backup bool
	fabric       *testFabric
}

func loopbackFabric(t *testing.T, ctrl *testcontrol.Server) *testFabric {
	t.Helper()
	lan := &natlab.Network{Name: "lab", Prefix4: netip.MustParsePrefix("192.0.2.0/24")}
	st := &natlab.Machine{Name: "stun"}
	ip := st.Attach("lab", lan).V4()
	addr, closeSTUN := stuntest.ServeWithPacketListener(t, st)
	t.Cleanup(closeSTUN)
	t.Cleanup(func() { magicsock.ObserverLabNextListener(nil) })
	n := ctrl.DERPMap.Regions[1].Nodes[0]
	n.STUNPort, n.STUNTestIP = addr.Port, ip.String()
	f := new(testFabric)
	var ips [4]netip.Addr
	for i, name := range []string{"site", "alice", "bob", "backup"} {
		m := &natlab.Machine{Name: name}
		ips[i] = m.Attach("lab", lan).V4()
		f.nodes[i] = pathListener{node: m, fabric: f}
	}
	f.nodes[0].other, f.nodes[0].extra, f.nodes[0].site = ips[1], ips[2], true
	f.nodes[3].other, f.nodes[3].extra, f.nodes[3].site, f.nodes[3].backup = ips[1], ips[2], true, true
	f.nodes[1].other = ips[2]
	f.nodes[2].other = ips[1]
	return f
}
func (f *testFabric) prepare(i int) {
	if f != nil {
		magicsock.ObserverLabNextListener(f.nodes[i])
	}
}

type fabricSocket interface {
	net.PacketConn
	nettype.PacketConn
}
type delayedConn struct {
	fabricSocket
	owner  pathListener
	queue  chan datagram
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}
type datagram struct {
	data []byte
	dst  netip.AddrPort
	at   time.Time
}

func (l pathListener) ListenPacket(ctx context.Context, network, addr string) (net.PacketConn, error) {
	c, err := l.node.ListenPacket(ctx, network, addr)
	if err != nil || network != "udp4" {
		return c, err
	}
	live, cancel := context.WithCancel(context.Background())
	d := &delayedConn{fabricSocket: c.(fabricSocket), owner: l, queue: make(chan datagram, 256), ctx: live, cancel: cancel, done: make(chan struct{})}
	go d.run()
	return d, nil
}
func (d *delayedConn) Close() error {
	d.cancel()
	err := d.fabricSocket.Close()
	<-d.done
	return err
}
func (d *delayedConn) WriteToUDPAddrPort(b []byte, a netip.AddrPort) (int, error) {
	if a.Addr() != d.owner.other && a.Addr() != d.owner.extra {
		return d.fabricSocket.WriteToUDPAddrPort(b, a)
	}
	delay := 18 * time.Millisecond
	if siteDelay := d.owner.fabric.siteDelay.Load(); d.owner.site && siteDelay > 0 {
		delay = time.Duration(siteDelay)
	} else if d.owner.backup {
		delay = 36 * time.Millisecond
	} else if d.owner.site && d.owner.fabric.congested.Load() {
		delay = 76 * time.Millisecond
	} else if !d.owner.site {
		delay = d.owner.fabric.directDelay()
		if delay < 0 {
			d.owner.fabric.lost.Add(1)
			return len(b), nil
		}
	}
	select {
	case <-d.ctx.Done():
		return 0, net.ErrClosed
	case d.queue <- datagram{bytes.Clone(b), a, time.Now().Add(delay)}:
		return len(b), nil
	default:
		d.owner.fabric.failed.Store(true)
		return 0, io.ErrShortWrite
	}
}
func (d *delayedConn) run() {
	defer close(d.done)
	for {
		select {
		case <-d.ctx.Done():
			return
		case m := <-d.queue:
			if delay := time.Until(m.at); delay > 0 {
				select {
				case <-d.ctx.Done():
					return
				case <-time.After(delay):
				}
			}
			if n, err := d.fabricSocket.WriteToUDPAddrPort(m.data, m.dst); err != nil || n != len(m.data) {
				if d.ctx.Err() == nil {
					d.owner.fabric.failed.Store(true)
				}
				return
			}
		}
	}
}

func (p *pathLab) selected() (string, string) {
	p.t.Helper()
	c, err := p.a.LocalClient()
	if err != nil {
		p.t.Fatal(err)
	}
	frame, err := full.ReadLocalFrame(p.ctx, c.DoLocalRequest, p.src.id, "android")
	if err != nil {
		p.t.Fatal("client rejected Full path snapshot")
	}
	peer := frame.Peers[p.dst.id]
	if peer.RelayName == "private/lab-relay" || peer.RelayName == "private/lab-backup" {
		counts := peer.Paths[protocol.PathTypeDERP]
		if counts.TxPackets == 0 || counts.RxPackets == 0 {
			p.t.Fatal("private frames missing from Full counters")
		}
	}
	return string(peer.Selected), peer.RelayName
}

// Both sites stay alive throughout the transfer. The two sides list
// candidates in opposite orders so the decision must refer to the same
// verified site, not to the ordinal position of a local candidate.
func TestObserverPathMultipleSites(t *testing.T) {
	p := newPathLab(t, true)
	p.fabric.prepare(3)
	host, second := laboratoryNode(t, p.ctx, p.url, "lab-backup")
	p.wait(12*time.Second, "second site's verified members", func() bool {
		for _, client := range []identity{p.src, p.dst} {
			id, err := host.member(p.ctx, second, netip.AddrPortFrom(client.address, 44444).String())
			if err != nil || id != client.id {
				return false
			}
		}
		return true
	})
	ln, err := host.open(p.ctx, second, DefaultPort)
	if err != nil {
		t.Fatal("second private relay listener failed")
	}
	backup := startPlane(p.ctx, ln, func(ctx context.Context, remote string) (string, error) {
		return host.member(ctx, second, remote)
	}, recheck)
	t.Cleanup(func() {
		if err := backup.close(); err != nil {
			t.Error("second private relay shutdown failed")
		}
	})
	p.request(p.a, "auto", 200, second.id, p.site.id)
	p.request(p.b, "assist", 200, p.site.id, second.id)
	p.wait(32*time.Second, "independent candidate measurements", func() bool {
		p.transfer(128)
		v := p.expectSites(p.a, 2)
		if v.Relay != "" {
			t.Fatal("selected a relay before impairment")
		}
		return v.Direct.Replies >= 6 && v.Relays[0].Quality.Replies >= 6 && v.Relays[1].Quality.Replies >= 6
	})
	p.fabric.fault.Store(&pathFault{"latency", time.Now()})
	for i, want := range []identity{p.site, second} {
		p.wait(41*time.Second, "selection of faster site", func() bool {
			p.transfer(128)
			v, w := p.expectSites(p.a, 2), p.expectSites(p.b, 2)
			if i == 0 && v.Relay != "" && v.Relay != want.id {
				t.Fatal("picked the first candidate instead of the faster one")
			}
			if i == 1 && (v.Relay == "" || v.Relays[1].State != "ready") {
				t.Fatal("lost first relay instead of changing sites by quality")
			}
			return v.Relay == want.id && w.Relay == want.id
		})
		v := p.expectSites(p.a, 2)
		fast, slow := v.Relays[1-i], v.Relays[i]
		if fast.ID != want.id || fast.Quality.RTT == nil || slow.Quality.RTT == nil || *fast.Quality.RTT >= *slow.Quality.RTT {
			t.Fatal("selected site lacked measured superiority")
		}
		t.Logf("site %d selected at %.1f ms over %.1f ms", i+1, *fast.Quality.RTT, *slow.Quality.RTT)
		name, plane := "private/lab-relay", p.relay
		if i == 1 {
			name, plane = "private/lab-backup", backup
		}
		p.verifySite(want, plane, 2)
		if kind, label := p.selected(); kind != "derp" || label != name {
			t.Fatalf("wrong selected site %q %q", kind, label)
		}
		p.fabric.congested.Store(true)
	}
	if p.fabric.failed.Load() {
		t.Fatal("synthetic datagram failure")
	}
	for _, node := range []*tsnet.Server{p.a, p.b} {
		p.request(node, "off", 200)
	}
	p.fabric.fault.Store(nil)
	p.echo()
}

// A slow direct path does not by itself authorize a change. Observe
// complete, distinct rounds with a real, responsive private site and real
// application data. A UI poll is not another decision.
func TestObserverPathNoUsableImprovement(t *testing.T) {
	for _, tc := range []struct {
		name      string
		siteDelay time.Duration
		eligible  int
		reason    string
	}{
		{"slower_site", 76 * time.Millisecond, 1, "no_advantage"},
		{"over_budget", 102 * time.Millisecond, 0, "relay_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPathLab(t, true)
			p.fabric.siteDelay.Store(int64(tc.siteDelay))
			p.wait(15*time.Second, "initial direct transfer", func() bool {
				p.transfer(128)
				kind, _ := p.selected()
				return kind == "direct_ipv4"
			})
			p.request(p.a, "auto", 200, p.site.id)
			p.request(p.b, "assist", 200, p.site.id)
			client, err := p.a.LocalClient()
			if err != nil {
				t.Fatal("local API unavailable")
			}
			read := func() fullpath.Path {
				t.Helper()
				p.transfer(128)
				s, e := fullpath.Read(p.ctx, client.DoLocalRequest, p.src.id)
				if e != nil || len(s.Paths) != 1 || len(s.Paths[0].Relays) != 1 {
					t.Fatal("expected one measured link")
				}
				v := s.Paths[0]
				b := p.view(p.b)
				if v.Relay != "" || b.Relay != "" || v.Sent != 0 || b.Sent != 0 || v.Received != 0 || b.Received != 0 {
					t.Fatal("moved traffic onto an unsuitable private site")
				}
				return v
			}
			p.wait(38*time.Second, "replies on both paths", func() bool {
				v := read()
				q := v.Relays[0].Quality
				return v.Direct.Replies >= 6 && q.Replies >= 6 && v.Relays[0].State == "ready" && q.RTT != nil && v.Progress != nil && v.Progress.Eligible == tc.eligible
			})
			p.fabric.fault.Store(&pathFault{tc.name, time.Now()})
			var previous int64
			var rounds int
			var last fullpath.Path
			p.wait(47*time.Second, "four distinct rejected comparisons", func() bool {
				v := read()
				if previous >= v.Updated {
					return false
				}
				previous = v.Updated
				q := v.Relays[0].Quality
				if v.Direct.RTT == nil || *v.Direct.RTT < 120 || v.Progress == nil || v.Progress.Slow < 3 ||
					q.Sent < 6 || q.Sent != q.Replies || q.RTT == nil || q.Jitter == nil || *q.Jitter > 30 || v.Relays[0].State != "ready" {
					rounds = 0
					return false
				}
				// Distinguish a slower, eligible site from one that would
				// improve latency but breaches the absolute 180 ms limit.
				if tc.eligible == 1 && *q.RTT <= *v.Direct.RTT || tc.eligible == 0 && *q.RTT >= 0.8*(*v.Direct.RTT) {
					rounds = 0
					return false
				}
				if v.Progress.Eligible != tc.eligible || v.Progress.Votes != 0 || v.Reason != tc.reason ||
					(tc.eligible == 0) != (*q.RTT > 180) {
					t.Fatalf("unexpected refusal reason %s, eligible mask %d", v.Reason, v.Progress.Eligible)
				}
				last = v
				rounds++
				return rounds >= 4
			})
			t.Logf("%s: direct %.1f ms, relay %.1f ms, %d/%d replies, %d measured rounds", last.Reason, *last.Direct.RTT, *last.Relays[0].Quality.RTT, last.Relays[0].Quality.Replies, last.Relays[0].Quality.Sent, rounds)
			p.echo()
			if kind, relay := p.selected(); kind != "direct_ipv4" || relay != "" || p.fabric.failed.Load() {
				t.Fatal("direct path not verified")
			}
			p.fabric.fault.Store(nil)
			p.request(p.a, "off", 200)
			p.request(p.b, "off", 200)
			p.echo()
		})
	}
}

func TestObserverPathAutomatic(t *testing.T) {
	for _, kind := range []string{"latency", "loss", "jitter"} {
		t.Run(kind, func(t *testing.T) { testAutomatic(t, kind) })
	}
}

func testAutomatic(t *testing.T, fault string) {
	p := newPathLab(t, true)
	p.wait(15*time.Second, "verified direct choice", func() bool {
		p.transfer(128)
		kind, _ := p.selected()
		return kind == "direct_ipv4"
	})
	p.request(p.a, "auto", 200, p.site.id)
	p.request(p.b, "assist", 200, p.site.id)

	t.Cleanup(func() {
		if t.Failed() {
			for _, n := range []*tsnet.Server{p.a, p.b} {
				for _, v := range p.request(n, "", 200) {
					t.Logf("state: %s/%s direct=%d/%d relay=%d/%d", v.Reason, v.Relays[0].State, v.Direct.Replies, v.Direct.Sent, v.Relays[0].Quality.Replies, v.Relays[0].Quality.Sent)
				}
			}
		}
	})
	p.wait(32*time.Second, "healthy paired samples", func() bool {
		p.transfer(128)
		v := p.view(p.a)
		if v.Relay != "" {
			t.Fatal("premature failover")
		}
		return v.Direct.Replies >= 6 && v.Relays[0].Quality.Replies >= 6
	})
	start := time.Now()
	if fault != "latency" {
		start = start.Add(time.Second)
	}
	p.fabric.fault.Store(&pathFault{fault, start})
	votedRelay := false
	p.wait(44*time.Second, "measured failover", func() bool {
		p.transfer(128)
		if !votedRelay {
			votedRelay = p.pendingEvidence("checking_relay", 1)
		}
		return p.bothRelayed()
	})
	if !votedRelay {
		t.Fatal("missed pending relay selection")
	}
	v := p.view(p.a)
	r := v.Relays[0].Quality
	d := v.Direct
	if d.RTT == nil || d.Jitter == nil || d.Loss == nil || r.RTT == nil || r.Jitter == nil || r.Loss == nil {
		t.Fatal("missing measured advantage")
	}
	if v.Reason != "holding" && v.Reason != "better_relay" && v.Reason != "relaying" {
		t.Fatalf("unexpected activation %s", v.Reason)
	}
	if fault == "latency" && (*d.RTT < 120 || *r.RTT >= *d.RTT) ||
		fault == "jitter" && (*d.Jitter < 25 || *r.Jitter >= *d.Jitter || *d.RTT >= 120 || *d.Loss != 0) ||
		fault == "loss" && (p.fabric.lost.Load() == 0 || *d.Loss <= *r.Loss || *d.RTT >= 120 || *d.Jitter >= 25) {
		t.Fatalf("missing measured advantage in %s: direct %.1f/%.1f/%.1f relay %.1f/%.1f/%.1f", fault, *d.RTT, *d.Loss, *d.Jitter, *r.RTT, *r.Loss, *r.Jitter)
	}
	t.Logf("impaired %s RTT/loss/jitter %.1f/%.1f/%.1f; private %.1f/%.1f/%.1f", fault, *d.RTT, *d.Loss, *d.Jitter, *r.RTT, *r.Loss, *r.Jitter)
	p.verifyFrames()
	p.checkAdvantage(fault)
	if kind, label := p.selected(); kind != "derp" || label != "private/lab-relay" {
		t.Fatalf("wrong private projection %q %q", kind, label)
	}
	p.fabric.fault.Store(nil)
	votedDirect := false
	witness := false
	p.wait(50*time.Second, "direct recovery", func() bool {
		p.transfer(128)
		if !votedDirect {
			votedDirect = p.pendingEvidence("checking_direct", 0)
		}
		current := p.view(p.a)
		switch current.Reason {
		case "direct_recovered", "direct_better":
			witness = true
		case "session_changed", "relay_unavailable":
			t.Fatal("lost relay instead of measuring direct recovery")
		}
		return current.Relay == "" && p.view(p.b).Relay == "" && witness
	})
	if !votedDirect {
		t.Fatal("missed pending direct recovery")
	}
	after := p.view(p.a)
	if _, client := p.clientPath(); client.Relay != "" || client.Delta != nil {
		t.Fatal("direct recovery retained a comparison with the old relay")
	}
	p.echo()
	if kind, label := p.selected(); kind != "direct_ipv4" || label != "" || p.view(p.a).Sent != after.Sent || after.Direct.RTT == nil || *after.Direct.RTT > 90 {
		raw, err := json.Marshal(after.Direct)
		t.Fatalf("failed to restore direct transport kind=%s label=%q sent=%d prev=%d direct=%s err=%v", kind, label, p.view(p.a).Sent, after.Sent, raw, err)
	}
	if p.fabric.failed.Load() {
		t.Fatal("synthetic datagram failure")
	}
	t.Logf("recovered direct %.1f ms; same TCP stream", *after.Direct.RTT)
	for _, node := range []*tsnet.Server{p.a, p.b} {
		p.request(node, "off", 200)
	}
}
