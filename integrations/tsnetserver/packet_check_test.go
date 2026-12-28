//go:build (linux && !android) || windows

package main

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

func TestPacketChecksSelectOnlyOnlineBusinessDevices(t *testing.T) {
	ns := protocol.NamespaceBinding{LocalNodeID: "self", TailnetID: "current", ServerNodeID: "receiver"}
	ip := netip.MustParseAddr("100.64.6.22")
	q := packetRequest{node: "test", ip: ip, dns: true}
	if !q.allowed(ns) || !allowedSize(44, false) || !allowedSize(44, true) || !allowedSize(1228, true) || allowedSize(1228, false) || allowedSize(1227, true) || allowedSize(0, true) {
		t.Fatal("size or target")
	}
	for _, id := range []string{"self", "receiver", "", "https://peer.invalid"} {
		other := q
		other.node = id
		if other.allowed(ns) {
			t.Fatal("accepted", id)
		}
	}
	for _, address := range []string{"0.0.0.0", "100.100.100.100", "100.115.92.3", "127.0.0.1", "10.0.0.2", "198.18.1.1", "fd7a:115c:a1e0::1", "::ffff:100.64.6.22"} {
		other := q
		other.ip = netip.MustParseAddr(address)
		if other.allowed(ns) {
			t.Fatal("accepted", address)
		}
	}
	peer := &ipnstate.PeerStatus{ID: "test", TailscaleIPs: []netip.Addr{ip}, Online: true, InNetworkMap: true, DNSName: "Fixture.Synthetic.ts.net."}
	status := &ipnstate.Status{CurrentTailnet: &ipnstate.TailnetStatus{StableID: "current", MagicDNSEnabled: true, MagicDNSSuffix: "synthetic.ts.net"}, Self: &ipnstate.PeerStatus{ID: "self"}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{{}: peer}}
	name, ips := boundMagicName(status, q, ns)
	if name != "fixture.synthetic.ts.net." || !slices.Equal(ips, peer.TailscaleIPs) {
		t.Fatal("missing eligible name")
	}
	for _, mutate := range []func(){
		func() { q.dns = false }, func() { status.CurrentTailnet.MagicDNSEnabled = false },
		func() { status.CurrentTailnet.StableID = "other" }, func() { status.Self.ID = "changed" },
		func() { peer.Online = false }, func() { peer.InNetworkMap = false }, func() { peer.Expired = true },
		func() { peer.ID = "changed" }, func() { peer.TailscaleIPs = []netip.Addr{ip, ip} }, func() { peer.TailscaleIPs = []netip.Addr{ip, netip.MustParseAddr("192.0.2.1")} },
		func() { peer.DNSName = "fixture.synthetic.ts.net" }, func() { peer.DNSName = "bad.name.synthetic.ts.net." }, func() { peer.DNSName = "fixture.wrong.ts.net." },
		func() { status.CurrentTailnet.MagicDNSSuffix = "other.invalid"; peer.DNSName = "device.other.invalid." },
		func() { status.CurrentTailnet.MagicDNSSuffix = "a.b.ts.net"; peer.DNSName = "device.a.b.ts.net." },
	} {
		p, self, current, copyQ := *peer, *status.Self, *status.CurrentTailnet, q
		mutate()
		if got, addresses := boundMagicName(status, q, ns); got != "" || addresses != nil {
			t.Fatal("accepted unverified lookup")
		}
		*peer, *status.Self, *status.CurrentTailnet, q = p, self, current, copyQ
	}
}

func TestPacketPeerKeyAndGrant(t *testing.T) {
	q := packetRequest{node: "remote", ip: netip.MustParseAddr("100.64.0.6")}
	first, second := key.NewNode().Public(), key.NewNode().Public()
	peer := &ipnstate.PeerStatus{Online: true, InNetworkMap: true, ID: "remote", PublicKey: first, TailscaleIPs: []netip.Addr{q.ip}}
	st := &ipnstate.Status{HaveNodeKey: true, TUN: true, Self: &ipnstate.PeerStatus{ID: "local"}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{first: peer}}
	if !q.matches(st) || !q.matches(st) || q.witness == [32]byte{} {
		t.Fatal("missing witness")
	}
	other := *peer
	other.PublicKey = second
	other.ID = "another"
	st.Peer[second] = &other
	if q.matches(st) {
		t.Fatal("duplicate IP")
	}
	delete(st.Peer, first)
	other.ID = "remote"
	if q.matches(st) {
		t.Fatal("changed public key")
	}
	st.Peer = map[key.NodePublic]*ipnstate.PeerStatus{first: peer}
	if !q.matches(st) {
		t.Fatal("lost binding")
	}
	peer.ShareeNode = true
	if q.matches(st) {
		t.Fatal("shared device")
	}
	peer.ShareeNode = false
	st.TUN = false
	if q.matches(st) {
		t.Fatal("tunnel disappeared")
	}
}

func TestSystemDNSLocalOnlyAndIdentityRecheck(t *testing.T) {
	name := "test.synthetic.ts.net."
	ips := []netip.Addr{netip.MustParseAddr("100.64.0.9")}
	read := func() (string, []netip.Addr) { return name, ips }
	calls := 0
	fake := func(ctx context.Context, n, host string) ([]netip.Addr, error) {
		if n != "ip" || host != name || ctx.Err() != nil {
			t.Fatal("unbound lookup")
		}
		calls++
		return []netip.Addr{netip.MustParseAddr("198.18.4.1")}, nil
	}
	if r := checkSystemDNS(t.Context(), read, fake); r.Status != linkcheck.Resolved || r.IPv4 != linkcheck.Fake || calls != 1 {
		t.Fatal(r)
	}
	count := 0
	changed := func() (string, []netip.Addr) {
		count++
		if count == 1 {
			return name, ips
		}
		return "changed.synthetic.ts.net.", ips
	}
	if r := checkSystemDNS(t.Context(), changed, fake); r.Status != linkcheck.Skipped || calls != 2 {
		t.Fatal(r)
	}
	c, stop := context.WithCancel(t.Context())
	stop()
	if r := checkSystemDNS(c, read, fake); r.Status != linkcheck.Skipped || calls != 2 {
		t.Fatal(r)
	}
	if r := checkSystemDNS(t.Context(), func() (string, []netip.Addr) { return "", nil }, fake); r.Status != linkcheck.Skipped || calls != 2 {
		t.Fatal(r)
	}
	if r := checkSystemDNS(t.Context(), read, func(context.Context, string, string) ([]netip.Addr, error) { return ips, errors.New("not disclosed") }); r.Status != linkcheck.NoAnswer {
		t.Fatal(r)
	}
}
