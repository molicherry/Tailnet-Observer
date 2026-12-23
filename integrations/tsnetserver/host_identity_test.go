package main

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
)

type testHost struct {
	*fakeClient
	prefs ipn.Prefs
	idx   int
}

func (f *testHost) GetPrefs(ctx context.Context) (*ipn.Prefs, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errHost
	}
	return &f.prefs, ctx.Err()
}

func (f *testHost) WhoIs(ctx context.Context, address string) (*apitype.WhoIsResponse, error) {
	if address == "100.64.0.3:8080" || address == "[fd7a:115c:a1e0::3]:8080" {
		address = remote
	}
	return f.fakeClient.WhoIs(ctx, address)
}

func fakeHostIdentity(legacy bool) (*testHost, hostSystem, settings) {
	f, s := fixture()
	f.self.HaveNodeKey = true
	f.self.TUN = true
	f.self.Self.Online = true
	if legacy {
		f.self.CurrentTailnet.StableID = ""
	}
	s.Namespace.LocalNodeID = "reader"
	s.ServerIP = "100.64.0.1"
	s.Host = &hostPairing{ReaderIP: "100.64.0.3", RequirePairedNetwork: legacy}
	api := &testHost{f, ipn.Prefs{WantRunning: true, ControlURL: ipn.DefaultControlURL}, 11}
	return api, hostSystem{api: api, index: func(_ netip.Addr) (int, error) { return api.idx, nil }}, s
}

func TestHostPinConfig(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		_, _, s := fakeHostIdentity(legacy)
		cfg, err := loadConfig(writeConfig(t, s, ""))
		if err != nil || cfg.host == nil || !cfg.grant.HostServer || cfg.host.RequirePairedNetwork != legacy {
			t.Fatal("host pin missing")
		}
		for _, bad := range []func(*settings){
			func(s *settings) { s.ServerIP = "" },
			func(s *settings) { s.Host.ReaderIP = s.ServerIP },
			func(s *settings) { s.Host.ReaderIP = "::ffff:100.64.0.3" },
			func(s *settings) { s.Host.ReaderIP = "127.0.0.1" },
			func(s *settings) { s.ReaderNodeID = "other" },
			func(s *settings) { s.ReaderNodeID = s.Namespace.ServerNodeID; s.Namespace.LocalNodeID = s.ReaderNodeID },
		} {
			_, _, mut := fakeHostIdentity(legacy)
			bad(&mut)
			if _, e := loadConfig(writeConfig(t, mut, "")); e == nil {
				t.Fatal("accepted incomplete or inconsistent host proof")
			}
		}
	}
}

func TestHostGuardProofAndDrift(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		for name, mutate := range map[string]func(*testHost){
			"key":                  func(f *testHost) { f.self.HaveNodeKey = false },
			"tun":                  func(f *testHost) { f.self.TUN = false },
			"authority":            func(f *testHost) { f.prefs.ControlURL = "https://example.invalid" },
			"logged-out":           func(f *testHost) { f.prefs.LoggedOut = true },
			"stopped":              func(f *testHost) { f.prefs.WantRunning = false },
			"shields":              func(f *testHost) { f.prefs.ShieldsUp = true },
			"detached":             func(f *testHost) { f.self.Self.InNetworkMap = false },
			"ip":                   func(f *testHost) { f.self.TailscaleIPs = []netip.Addr{netip.MustParseAddr("100.64.0.5")} },
			"interface":            func(f *testHost) { f.idx++ },
			"expired":              func(f *testHost) { e := time.Now().Add(-time.Second); f.self.Self.KeyExpiry = &e },
			"self":                 func(f *testHost) { f.self.Self.ID = "replacement" },
			"other-net":            func(f *testHost) { f.self.CurrentTailnet = &ipnstate.TailnetStatus{StableID: "other"} },
			"no-net":               func(f *testHost) { f.self.CurrentTailnet = nil },
			"shared":               func(f *testHost) { f.peer.Node.Sharer = 1 },
			"other-reader-network": func(f *testHost) { f.peer.Node.StableTailnetID = "other" },
			"lost-reader":          func(f *testHost) { f.err = errors.New("private data") },
			"routed-address":       func(f *testHost) { f.peer.Node.Addresses = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10")} },
		} {
			t.Run(name, func(t *testing.T) {
				api, sys, s := fakeHostIdentity(legacy)
				snap, e := sys.snapshot(t.Context(), false)
				if e != nil {
					t.Fatal(e)
				}
				src := liveNode{"reader", "tn", netip.MustParseAddr(s.Host.ReaderIP)}
				dst, pin, e := snap.pairedNode(src)
				if e != nil || *pin != *s.Host || dst.id != s.Namespace.ServerNodeID || dst.tailnet != "tn" {
					t.Fatal("trusted pair rejected")
				}
				g, e := sys.guard(s.Namespace, snap.ip, pin, snap.index)
				if e != nil || g.check(t.Context(), true) != nil {
					t.Fatal("unexpected bind failure")
				}
				if id, e := g.whoIs(t.Context(), remote); e != nil || id != "reader" {
					t.Fatal("approved peer rejected")
				}
				mutate(api)
				if id, e := g.whoIs(t.Context(), remote); id != "" || e != errIdentity {
					t.Fatal("failed open or leaked upstream error")
				}
			})
		}
	}
}

func TestHostSchemeCIPv6Pin(t *testing.T) {
	ctx := t.Context()
	for _, legacy := range []bool{false, true} {
		api, sys, _ := fakeHostIdentity(legacy)
		dst := netip.MustParseAddr("fd7a:115c:a1e0::1")
		src := liveNode{"reader", "tn", netip.MustParseAddr("fd7a:115c:a1e0::3")}
		if _, err := sys.snapshot(ctx, true); err == nil {
			t.Fatal("IPv6 request accepted an IPv4-only interface")
		}
		api.self.TailscaleIPs = append(api.self.TailscaleIPs, dst)
		api.peer.Node.Addresses = append(api.peer.Node.Addresses, netip.PrefixFrom(src.ip, 128))
		host, err := sys.snapshot(ctx, true)
		if err != nil || host.ip != dst {
			t.Fatal("did not select the requested address family")
		}
		id, pin, err := host.pairedNode(src)
		if err != nil || pin.ReaderIP != src.ip.String() || pin.RequirePairedNetwork != legacy {
			t.Fatal("lost reader evidence on IPv6")
		}
		req, finish, err := servicePairing.start(src, "dashboard.example.invalid")
		if err != nil {
			t.Fatal(err)
		}
		line, pair, err := servicePairing.accept(req, id)
		if err != nil {
			t.Fatal(err)
		}
		client, err := finishServicePair(line+" "+serviceProof(pair, "server"), finish)
		if err != nil || client.ns.Channel != protocol.TransportModeSchemeCPublicDomainHTTPS ||
			client.ns.ServerURL != "https://dashboard.example.invalid:8080" || client.dst.ip != dst {
			t.Fatal("pairing lost HTTPS or used the wrong address")
		}
		guard, err := sys.guard(pair.ns, dst, pin, host.index)
		if err != nil || guard.check(ctx, true) != nil {
			t.Fatal("directly assigned reader rejected")
		}
		api.peer.Node.Addresses = api.peer.Node.Addresses[:1]
		if guard.check(ctx, true) == nil {
			t.Fatal("IPv4 address accepted as proof for the paired IPv6 reader")
		}
		cfg, err := serverGrant(pair, "TOP1OK."+serviceProof(client, "client"))
		if err != nil {
			t.Fatal(err)
		}
		cfg.Host = pin
		if _, err := loadConfig(writeConfig(t, cfg, "")); err == nil {
			t.Fatal("missing host certificate accepted")
		}
	}
}

func TestHostRequiresOriginalReaderAndNoDowngrade(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		f, sys, s := fakeHostIdentity(legacy)
		g, e := sys.guard(s.Namespace, f.self.TailscaleIPs[0], s.Host, f.idx)
		if e != nil {
			t.Fatal(e)
		}
		if legacy {
			f.peer.Node.StableID = "replacement"
		} else {
			f.self.CurrentTailnet.StableID = ""
		}
		if _, e := g.whoIs(t.Context(), remote); e == nil {
			t.Fatal("accepted changed reader or missing stable network")
		}
	}
}

func TestHostConcurrentIdentity(t *testing.T) {
	f, sys, s := fakeHostIdentity(true)
	g, err := sys.guard(s.Namespace, f.self.TailscaleIPs[0], s.Host, f.idx)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := g.whoIs(ctx, remote); e == nil {
		t.Fatal("ignored cancellation")
	}
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			address := remote
			if i%2 == 1 {
				address = "127.0.0.1:8080"
			}
			id, err := g.whoIs(t.Context(), address)
			if (id == "reader" && err == nil) != (i%2 == 0) {
				t.Error("unexpected parallel decision")
			}
		})
	}
	wg.Wait()
}
