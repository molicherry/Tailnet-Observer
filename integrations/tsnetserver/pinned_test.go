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
	checks int
}

func (f *pinnedFake) WhoIs(ctx context.Context, addr string) (*apitype.WhoIsResponse, error) {
	if addr != "100.64.0.3:8080" {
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
	fake := &pinnedFake{fakeClient: f}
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
