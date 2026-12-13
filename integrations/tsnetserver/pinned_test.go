package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
)

type pinnedFake struct {
	*fakeClient
	want   string
	checks int
}

func (f *pinnedFake) WhoIs(ctx context.Context, addr string) (*apitype.WhoIsResponse, error) {
	if addr != f.want {
		return nil, errIdentity
	}
	f.checks++
	return f.peer, ctx.Err()
}

func pinnedFixture(t *testing.T) (sdk.DialPolicyConfig, *pinnedDialer, *pinnedFake) {
	t.Helper()
	f, cfg := fixture()
	ns := cfg.Namespace
	ns.ServerURL, ns.LocalNodeID, ns.ServerNodeID = "http://100.64.0.3:8080", "srv", "reader"
	p, err := livePolicy(new(local.Client), ns, f.self.TailscaleIPs[0], netip.MustParseAddr("100.64.0.3"))
	if err != nil {
		t.Fatal(err)
	}
	d := p.TailnetDialer.(*pinnedDialer)
	fake := &pinnedFake{fakeClient: f, want: "100.64.0.3:8080"}
	d.self.client = fake
	d.open = func(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error) {
		t.Fatal("unexpected transport access")
		return nil, nil
	}
	return p, d, fake
}

func TestPinnedDestination(t *testing.T) {
	p, d, f := pinnedFixture(t)
	c, err := sdk.NewVerifiedHTTPClient(p)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseIdleConnections()
	for _, addr := range []string{"100.64.0.3:8081", "100.64.0.1:8080", "example.invalid:8080"} {
		if _, err := d.DialContext(t.Context(), "tcp", addr); !errors.Is(err, sdk.ErrUntrustedTransport) {
			t.Error("accepted unexpected destination")
		}
	}
	if err := p.VerifyTailnetPeer(t.Context(), d.target.Addr(), "other"); err == nil {
		t.Error("accepted unexpected server")
	}
	if f.checks != 0 {
		t.Fatal("looked up an unapproved destination")
	}
	f.self.CurrentTailnet.StableID = "changed"
	if _, err := d.DialContext(t.Context(), "tcp", d.target.String()); !errors.Is(err, sdk.ErrPeerVerificationFailed) {
		t.Fatal("accepted changed local tailnet")
	}
}

func TestPinnedRejectsInvalidPolicy(t *testing.T) {
	f, cfg := fixture()
	src, dst := netip.MustParseAddr("100.64.0.3"), f.self.TailscaleIPs[0]
	for _, change := range []func(*protocol.NamespaceBinding){
		func(ns *protocol.NamespaceBinding) { ns.ServerURL = "http://100.64.0.2:8080" },
		func(ns *protocol.NamespaceBinding) { ns.ServerURL = "http://100.64.0.1:8081" },
		func(ns *protocol.NamespaceBinding) { ns.LocalNodeID = ns.ServerNodeID },
		func(ns *protocol.NamespaceBinding) { ns.Channel = protocol.TransportModeSchemeCPublicDomainHTTPS },
	} {
		ns := cfg.Namespace
		change(&ns)
		if _, err := livePolicy(new(local.Client), ns, src, dst); !errors.Is(err, sdk.ErrInvalidDialPolicy) {
			t.Error("accepted invalid binding")
		}
	}
}

func TestPinnedSchemeC(t *testing.T) {
	for _, tc := range []struct {
		src, dst, network, wrong string
	}{
		{"100.64.0.1", "100.64.0.3", "tcp4", "tcp6"},
		{"fd7a:115c:a1e0::1", "fd7a:115c:a1e0::3", "tcp6", "tcp4"},
	} {
		t.Run(tc.network, func(t *testing.T) {
			src, dst := netip.MustParseAddr(tc.src), netip.MustParseAddr(tc.dst)
			target := netip.AddrPortFrom(dst, 8080)
			f, cfg := fixture()
			f.self.TailscaleIPs = []netip.Addr{src, netip.MustParseAddr("100.64.0.4")}
			f.peer.Node.Addresses = []netip.Prefix{netip.PrefixFrom(dst, dst.BitLen())}
			ns := cfg.Namespace
			ns.LocalNodeID, ns.ServerNodeID = "srv", "reader"
			ns.Channel, ns.ServerURL = protocol.TransportModeSchemeCPublicDomainHTTPS, "https://observer.example.com:8080"
			p, err := livePolicy(new(local.Client), ns, src, dst)
			if err != nil {
				t.Fatal(err)
			}
			if p.ServerBaseURL != ns.ServerURL || p.ServerTailnetIP != tc.dst || p.RootCAs != nil ||
				p.AllowTailnetHTTP || p.TransportMode != ns.Channel || p.ExpectedServerNodeID != ns.ServerNodeID {
				t.Fatal("invalid HTTPS origin, trust policy or direct address")
			}
			c, err := sdk.NewVerifiedHTTPClient(p)
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseIdleConnections()
			if c.DirectDialIP == nil || *c.DirectDialIP != dst || c.BaseURL.String() != ns.ServerURL ||
				c.Channel != sdk.ChannelVerifiedTailnet {
				t.Fatal("expected a private direct dial with a domain origin")
			}

			d := p.TailnetDialer.(*pinnedDialer)
			fake := &pinnedFake{fakeClient: f, want: target.String()}
			d.self.client = fake
			d.open = func(_ context.Context, local netip.Addr, remote netip.AddrPort) (net.Conn, error) {
				if local != src || remote != target || fake.checks != 1 {
					t.Fatal("missing preflight or unexpected dedicated destination")
				}
				a, b := net.Pipe()
				if err := b.Close(); err != nil {
					t.Fatal(err)
				}
				return a, nil
			}
			for _, bad := range []struct{ network, addr string }{
				{tc.wrong, target.String()}, {"udp", target.String()},
				{"tcp", "observer.example.com:8080"}, {"tcp", netip.AddrPortFrom(dst, 443).String()},
			} {
				if _, err := d.DialContext(t.Context(), bad.network, bad.addr); !errors.Is(err, sdk.ErrUntrustedTransport) {
					t.Error("accepted a different family, protocol, host or port")
				}
			}
			if fake.checks != 0 {
				t.Fatal("unapproved destination reached identity lookup")
			}
			conn, err := d.DialContext(t.Context(), tc.network, target.String())
			if err != nil {
				t.Fatal(err)
			}
			if err := conn.Close(); err != nil || fake.checks != 2 {
				t.Fatal("missing post-connect check or close failed")
			}
			// A different valid address on the same local node must not be
			// enough after the bound address disappears.
			f.self.TailscaleIPs = f.self.TailscaleIPs[1:]
			if err := p.VerifyTailnetPeer(t.Context(), dst, ns.ServerNodeID); !errors.Is(err, sdk.ErrPeerVerificationFailed) {
				t.Fatal("Scheme C accepted loss of the pinned local address")
			}
		})
	}
}

func TestPinnedSchemeCRejectsAmbiguousAddresses(t *testing.T) {
	_, cfg := fixture()
	ns := cfg.Namespace
	ns.Channel, ns.ServerURL = protocol.TransportModeSchemeCPublicDomainHTTPS, "https://observer.example.com:8080"
	v4, v6 := netip.MustParseAddr("100.64.0.1"), netip.MustParseAddr("fd7a:115c:a1e0::2")
	mapped := netip.MustParseAddr("::ffff:100.64.0.3")
	zoned := netip.MustParseAddr("fd7a:115c:a1e0::3%test")
	fake := netip.MustParseAddr("198.18.0.3")
	for _, pair := range [][2]netip.Addr{
		{v4, v4}, {v6, v6}, {v4, v6}, {v6, v4}, {mapped, v6}, {v6, mapped},
		{v6, zoned}, {zoned, v6}, {v4, fake}, {fake, v4}, {{}, v4}, {v6, {}},
	} {
		if _, err := livePolicy(new(local.Client), ns, pair[0], pair[1]); !errors.Is(err, sdk.ErrInvalidDialPolicy) {
			t.Errorf("accepted invalid address pair %v", pair)
		}
	}
}

func TestPinnedVerifiesAfterConnect(t *testing.T) {
	for _, drift := range []string{"none", "sender", "server"} {
		t.Run(drift, func(t *testing.T) {
			_, d, f := pinnedFixture(t)
			a, b := net.Pipe()
			defer func() {
				if err := b.Close(); err != nil {
					t.Error(err)
				}
			}()
			d.open = func(_ context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
				if f.checks != 1 || src != f.self.TailscaleIPs[0] || dst != d.target {
					t.Fatal("missing preflight or incorrect address")
				}
				switch drift {
				case "sender":
					f.self.Self.ID = "different"
				case "server":
					f.peer.Node.StableID = "different"
				}
				return a, nil
			}
			if err := b.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			conn, err := d.DialContext(t.Context(), "tcp", d.target.String())
			if drift == "none" {
				if err != nil || conn == nil || f.checks != 2 {
					t.Fatal("valid path did not receive both identity checks")
				}
				if err := conn.Close(); err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, sdk.ErrPeerVerificationFailed) || conn != nil {
				t.Fatal("accepted identity change during connect")
			}
			if _, err := b.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
				t.Fatal("unclosed connection or premature write")
			}
		})
	}
}
