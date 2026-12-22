//go:build linux || windows

package main

import (
	"net/netip"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

func TestEchoBindsBothAddressesFromCurrentMap(t *testing.T) {
	src := netip.MustParseAddr("100.64.0.1")
	dst := netip.MustParseAddr("100.64.0.2")
	c := liteCredential{LocalIP: src, ServerIP: netip.MustParseAddr("100.64.0.3"), Namespace: protocol.NamespaceBinding{LocalNodeID: "sender", ServerNodeID: "srv", TailnetID: "tn"}}
	p := &ipnstate.PeerStatus{ID: "other", InNetworkMap: true, Online: true, TailscaleIPs: []netip.Addr{dst}}
	st := &ipnstate.Status{BackendState: "Running", Self: &ipnstate.PeerStatus{ID: "sender", InNetworkMap: true},
		CurrentTailnet: &ipnstate.TailnetStatus{StableID: "tn"}, TailscaleIPs: []netip.Addr{src}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{{}: p}}
	now := time.Now()
	if got, e := echoAddresses(st, c, "", "other", now); e != nil || got != (echoPair{src, dst}) {
		t.Fatal("verified peer rejected", e)
	}
	reject := func(id string) {
		t.Helper()
		if _, e := echoAddresses(st, c, "", id, now); e == nil {
			t.Fatal("unsafe peer accepted")
		}
	}
	for _, id := range []string{"sender", "srv", "unknown", "http://invalid.example"} {
		reject(id)
	}
	p.Online = false
	reject("other")
	p.Online = true
	p.KeyExpiry = &now
	reject("other")
	p.KeyExpiry = nil
	p.InNetworkMap = false
	reject("other")
	p.InNetworkMap = true
	for _, bad := range []netip.Addr{src, c.ServerIP, netip.MustParseAddr("192.0.2.7"), netip.MustParseAddr("127.0.0.1")} {
		p.TailscaleIPs = []netip.Addr{bad}
		reject("other")
	}
	p.TailscaleIPs = []netip.Addr{dst}
	st.CurrentTailnet.StableID = "elsewhere"
	reject("other")
	if _, err := sendPinnedEcho(t.Context(), echoPair{}); err == nil {
		t.Fatal("unbound echo")
	}
}
