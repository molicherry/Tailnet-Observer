//go:build integration && observer_derp_lab && ts_omit_logtail

package derpservice

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
	"tailscale.com/derp/derpserver"
	"tailscale.com/envknob"
	"tailscale.com/ipn"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

// Only this fixture may interpret its own ephemeral loopback test control as
// trusted. Status, WhoIs, WhoIsNodeKey, transport and packets are unmodified.
type localTestControl struct {
	identityAPI
	origin string
}

func (f localTestControl) GetPrefs(ctx context.Context) (*ipn.Prefs, error) {
	actual, e := f.identityAPI.GetPrefs(ctx)
	if e != nil || actual == nil || actual.ControlURL != f.origin || !strings.HasPrefix(f.origin, "http://127.0.0.1:") {
		return nil, errNotMember
	}
	cp := actual.Clone()
	cp.ControlURL = ""
	return cp, nil
}
func laboratoryNode(t *testing.T, ctx context.Context, url, name string) (*Endpoint, identity) {
	t.Helper()
	endpoint, me, _ := laboratoryServer(t, ctx, url, name)
	return endpoint, me
}

func laboratoryServer(t *testing.T, ctx context.Context, url, name string) (*Endpoint, identity, *tsnet.Server) {
	t.Helper()
	s := &tsnet.Server{Dir: t.TempDir(), ControlURL: url, Hostname: name,
		Store: new(mem.Store), Ephemeral: true, Logf: logger.Discard, UserLogf: logger.Discard}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error("test client shutdown failed")
		}
	})
	if _, err := s.Up(ctx); err != nil {
		t.Fatal("local test control enrollment failed")
	}
	c, err := s.LocalClient()
	if err != nil {
		t.Fatal("local test API unavailable")
	}
	e := &Endpoint{api: c}
	if _, err := e.self(ctx); err == nil {
		t.Fatal("production accepted an untrusted control URL")
	}
	e.api = localTestControl{c, url}
	me, err := e.self(ctx)
	if err != nil {
		t.Fatal("fresh test identity is not ready")
	}
	e.listen = func(ctx context.Context, i identity, port uint16) (net.Listener, error) {
		return s.Listen("tcp", netip.AddrPortFrom(i.address, port).String())
	}
	e.dial = func(ctx context.Context, _ identity, dst netip.AddrPort) (net.Conn, error) {
		d, ok := s.Sys().Dialer.GetOK()
		if !ok || d == nil || d.UseNetstackForIP == nil || !d.UseNetstackForIP(dst.Addr()) || d.NetstackDialTCP == nil {
			return nil, errNotMember
		}
		return d.NetstackDialTCP(ctx, dst)
	}
	return e, me, s
}

// Set the process-wide test controls once, before any client exists.
// Restoring registered envknobs in a per-case cleanup races background
// portmapper goroutines that can outlive an individual node's Close.
func TestMain(m *testing.M) {
	for _, k := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE", "TS_CONTROL_URL", "TS_DEBUG_USE_DERP_ADDR", "TSNET_FORCE_LOGIN"} {
		envknob.Setenv(k, "")
	}
	for _, k := range []string{"TS_PANIC_IF_HIT_MAIN_CONTROL", "TS_DISABLE_PORTMAPPER", "TS_DEBUG_OMIT_LOCAL_ADDRS"} {
		envknob.Setenv(k, "true")
	}
	netns.SetEnabled(false)
	os.Exit(m.Run())
}

func labController(t *testing.T, auth string, approval bool) *testcontrol.Server {
	return localController(t, auth, approval, false)
}

func localController(t *testing.T, auth string, approval, browser bool) *testcontrol.Server {
	t.Helper()
	// Bootstrap the synthetic peers on a pinned loopback TLS
	// listener. No external STUN service or real control-plane updates.
	base := derpserver.New(key.NewNode(), logger.Discard)
	underlay := httptest.NewTLSServer(derpserver.Handler(base))
	t.Cleanup(func() {
		if err := base.Close(); err != nil {
			t.Error("bootstrap shutdown failed")
		}
		underlay.Close()
	})
	local := underlay.Listener.Addr().(*net.TCPAddr)
	if local.IP.String() != "127.0.0.1" {
		t.Fatal("fixture must only listen on IPv4 loopback")
	}
	node := &tailcfg.DERPNode{
		Name: "lab1", RegionID: 1, HostName: local.IP.String(), IPv4: local.IP.String(), IPv6: "none",
		CertName: fmt.Sprintf("sha256-raw:%x", sha256.Sum256(underlay.Certificate().Raw)),
		STUNPort: -1, DERPPort: local.Port,
	}
	dm := &tailcfg.DERPMap{Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{1: {RegionID: 1, RegionCode: "lab", Nodes: []*tailcfg.DERPNode{node}}}}
	ctrl := &testcontrol.Server{DERPMap: dm, Logf: logger.Discard, AllOnline: true, RequireAuthKey: auth, RequireMachineAuth: approval, RequireAuth: browser}
	ctrl.HTTPTestServer = httptest.NewUnstartedServer(ctrl)
	ctrl.HTTPTestServer.Start()
	t.Cleanup(ctrl.HTTPTestServer.Close)
	if !strings.HasPrefix(ctrl.HTTPTestServer.URL, "http://127.0.0.1:") {
		t.Fatal("unexpected test control address")
	}
	return ctrl
}

func TestPrivateRelayOverLocalTailnet(t *testing.T) {
	ctrl := labController(t, "", false)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	receiver, pin := laboratoryNode(t, ctx, ctrl.HTTPTestServer.URL, "test-relay")
	client, peer := laboratoryNode(t, ctx, ctrl.HTTPTestServer.URL, "test-client")
	addr := netip.AddrPortFrom(pin.address, DefaultPort)
	origin := netip.AddrPortFrom(peer.address, 44444)
	// Wait for propagation only. There is exactly one application probe.
	for {
		id, e := receiver.member(ctx, pin, origin.String())
		id2, e2 := client.member(ctx, peer, addr.String())
		if e == nil && e2 == nil && id == peer.id && id2 == pin.id {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("timed out confirming both membership proofs")
		case <-time.After(50 * time.Millisecond):
		}
	}
	if c, err := client.connect(ctx, addr, "unexpected-node"); !errors.Is(err, errNotMember) || c != nil {
		t.Fatal("dialed the wrong peer")
	}
	ln, err := receiver.open(ctx, pin, DefaultPort)
	if err != nil {
		t.Fatal("tsnet listener was not bound to the verified address")
	}
	p := startPlane(ctx, ln, func(ctx context.Context, remote string) (string, error) {
		return receiver.member(ctx, pin, remote)
	}, recheck)
	defer func() {
		if err := p.close(); err != nil {
			t.Fatal("relay shutdown failed")
		}
	}()
	v, err := client.Probe(ctx, addr)
	if err != nil || v.Bytes != 2048 || v.Packets != 2 || v.Sessions != 2 {
		t.Fatalf("application probe failed after %d sessions (%T)", v.Sessions, err)
	}
	if c := p.counters(); c == nil || c.In != 2048 || c.Out != 2048 || c.Received != 2 || c.Sent != 2 || c.Denied != 0 {
		t.Fatal("mismatched relay counters")
	}

	// Use a third node for the second application session. One frame
	// travels in each direction via the dedicated relay.
	second, other := laboratoryNode(t, ctx, ctrl.HTTPTestServer.URL, "test-third")
	if other.id == peer.id || other.address == peer.address {
		t.Fatal("independent identity required")
	}
	for {
		fromOther := netip.AddrPortFrom(other.address, 44445)
		id, e := receiver.member(ctx, pin, fromOther.String())
		id2, e2 := second.member(ctx, other, addr.String())
		if e == nil && e2 == nil && id == other.id && id2 == pin.id {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("third peer did not propagate")
		case <-time.After(60 * time.Millisecond):
		}
	}
	next := []*Endpoint{client, second}
	pair, err := ProbePair(ctx, func(ctx context.Context) (net.Conn, error) {
		ep := next[0]
		next = next[1:]
		return ep.connect(ctx, addr, pin.id)
	})
	if err != nil || pair.Sessions != 2 || pair.Packets != 2 || pair.Bytes != 2048 || len(next) != 0 {
		t.Fatalf("dual-client round trip failed (%T)", err)
	}
	sample := p.counters()
	if sample == nil || sample.In != 4096 || sample.Out != 4096 || sample.Sent != 4 || sample.Received != 4 || sample.Denied != 0 {
		t.Fatal("independent client counts do not agree")
	}
	checkPrivatePull(t, ctx, client, peer, second, other, addr, p.since, sample)
	// This time the actual DERP listener and the signed management call
	// originate from the same verified node. Stop only the data plane.
	checkSharedPull(t, ctx, client, peer, receiver, pin, addr, p)
}

func checkSharedPull(t *testing.T, ctx context.Context, hub *Endpoint, a identity, site *Endpoint, b identity, addr netip.AddrPort, plane *plane) {
	t.Helper()
	operator := newTestLink(t, "manager", a.address.String())
	operator.self.Node = d.Hash(a.id)
	app := newTestLink(t, "west", b.address.String())
	app.self.Node = d.Hash(b.id)
	listener, err := hub.open(ctx, a, BridgePort)
	if err != nil {
		t.Fatal("no bridge listener", err)
	}
	defer listener.Close()
	// A signed stop and its acknowledgement must traverse the same link
	// after the DERP socket closes. The control transport has its own lifetime.
	issued := time.Now().Unix()
	binding := d.Binding{
		Draft: d.Draft{Node: app.self.Name, Action: "stop", Revision: d.Hash("relay")},
		ID:    strings.Repeat("3", 32), Version: d.Version, Issued: issued,
		Expires: issued + int64(d.ApprovalWindow/time.Second),
	}
	plan := d.Plan{Binding: binding, Digest: d.Hash(binding), Phase: "approved", Approved: issued,
		Deadline: issued + int64(d.ConfirmationWindow/time.Second)}
	ack := plan.Result("awaiting_commit")
	for _, phase := range []string{"observe", "approve", "acknowledge"} {
		state := "running"
		if phase == "acknowledge" {
			state = "stopped"
		}
		report := d.Report{Node: "west", Version: d.Version, Revision: d.Hash("relay"), Endpoint: addr.String(), State: state, Checked: time.Now().Unix()}
		if state == "running" {
			report.Since = plane.since
			report.Counters = plane.counters()
		} else if err := plane.close(); err != nil {
			t.Fatal("stop relay before checking management", err)
		}
		input := d.Poll{Report: report}
		if phase == "acknowledge" {
			input.Last = &ack
		}
		localDone, hubDone := make(chan error, 1), make(chan error, 1)
		local := localLink{name: app.self.Name, hub: operator.self, dial: func(ctx context.Context) (net.Conn, error) {
			u, v := net.Pipe()
			go func() {
				defer u.Close()
				localDone <- site.share(ctx, u, b, app.self.Name, operator.self)
			}()
			return v, nil
		}}
		go func() {
			c, e := listener.Accept()
			if e != nil {
				hubDone <- e
				return
			}
			defer c.Close()
			id, e := hub.member(ctx, a, c.RemoteAddr().String())
			src, bad := netip.ParseAddrPort(c.RemoteAddr().String())
			if e != nil || bad != nil || !app.self.matches(src.Addr(), id) {
				hubDone <- errNotMember
				return
			}
			hubDone <- operator.exchange(ctx, c, app.self, func(_ context.Context, r d.Poll) (d.Task, error) {
				if !r.Report.Valid() || d.Hash(r) != d.Hash(input) {
					return d.Task{}, errNotMember
				}
				if phase == "approve" {
					return d.Task{Plan: &plan}, nil
				}
				return d.Task{}, nil
			})
		}()
		v, e := local.pull(b.describe(app.self.Name), app)(ctx, input)
		if e != nil {
			listener.Close()
		}
		if e != nil || <-localDone != nil || <-hubDone != nil {
			t.Fatalf("shared node could not complete %s (%T)", phase, e)
		}
		if phase == "approve" {
			if v.Plan == nil || *v.Plan != plan || !v.Plan.Live(time.Now().Unix()) {
				t.Fatal("expected the exact approved task")
			}
		} else if v.Plan != nil {
			t.Fatal("unexpected task or replayed stop")
		}
	}
}

func checkPrivatePull(t *testing.T, ctx context.Context, hub *Endpoint, managerID identity, remote *Endpoint, runnerID identity, relay netip.AddrPort, since int64, sample *d.Counters) {
	t.Helper()
	a := newTestLink(t, "manager", managerID.address.String())
	b := newTestLink(t, "west", runnerID.address.String())
	a.self.Node = d.Hash(managerID.id)
	b.self.Node = d.Hash(runnerID.id)
	ln, err := hub.open(ctx, managerID, BridgePort)
	if err != nil {
		t.Fatal("private bridge unavailable")
	}
	defer ln.Close()
	dst := netip.AddrPortFrom(managerID.address, BridgePort)
	for {
		id, e := hub.member(ctx, managerID, netip.AddrPortFrom(runnerID.address, 45678).String())
		id2, e2 := remote.member(ctx, runnerID, dst.String())
		if e == nil && e2 == nil && b.self.matches(runnerID.address, id) && a.self.matches(managerID.address, id2) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("management identities unavailable")
		case <-time.After(50 * time.Millisecond):
		}
	}
	now := time.Now().Unix()
	in := d.Poll{Report: d.Report{Node: b.self.Name, Version: d.Version, Revision: d.Hash("lab"), Endpoint: relay.String(), Since: since, Checked: now, State: "running", Counters: sample}}
	bind := d.Binding{Draft: d.Draft{Node: b.self.Name, Action: "healthcheck", Revision: in.Report.Revision}, ID: strings.Repeat("2", 32), Issued: now, Expires: now + int64(d.ApprovalWindow/time.Second), Version: d.Version}
	plan := d.Plan{Binding: bind, Digest: d.Hash(bind), Phase: "approved", Approved: now, Deadline: now + int64(d.ConfirmationWindow/time.Second)}
	for _, mode := range []string{"wrong-application", "poll", "receipt"} {
		if mode == "receipt" {
			v := plan.Result("completed")
			in.Last = &v
		}
		expected := b.self
		if mode == "wrong-application" {
			expected.Public = newTestLink(t, "different", runnerID.address.String()).self.Public
		}
		result := make(chan error, 1)
		served := false
		go func() {
			conn, e := ln.Accept()
			if e != nil {
				result <- e
				return
			}
			defer conn.Close()
			src, e := netip.ParseAddrPort(conn.RemoteAddr().String())
			id, proofErr := hub.member(ctx, managerID, conn.RemoteAddr().String())
			if e != nil || proofErr != nil || !expected.matches(src.Addr(), id) {
				result <- errNotMember
				return
			}
			result <- a.exchange(ctx, conn, expected, func(_ context.Context, p d.Poll) (d.Task, error) {
				served = true
				if !p.Report.Valid() || d.Hash(p) != d.Hash(in) {
					return d.Task{}, errNotMember
				}
				if p.Last == nil {
					return d.Task{Plan: &plan}, nil
				}
				if !p.Last.Matches(plan) || p.Last.Phase != "completed" {
					return d.Task{}, errNotMember
				}
				return d.Task{}, nil
			})
		}()
		c, e := remote.connect(ctx, dst, managerID.id)
		if e != nil {
			ln.Close()
			<-result
			t.Fatal("authenticated link unavailable")
		}
		got, e := b.fetch(ctx, c, a.self, in)
		c.Close()
		serverErr := <-result
		if mode == "wrong-application" {
			if e == nil || serverErr == nil || served {
				t.Fatal("unknown application key reached manager")
			}
			continue
		}
		if e != nil || serverErr != nil || !served {
			t.Fatal("management exchange failed")
		}
		if mode == "poll" && (got.Plan == nil || !got.Plan.Live(time.Now().Unix()) || *got.Plan != plan) || mode == "receipt" && got.Plan != nil {
			t.Fatal("unexpected management response")
		}
	}
}
