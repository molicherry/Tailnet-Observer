package main

import (
	"net/netip"
	"tailscale.com/ipn/ipnstate"
	"testing"
)

func TestApprovalDestination(t *testing.T) {
	if !approvalURL.MatchString("https://login.tailscale.com/a/example-only") {
		t.Fatal("valid approval URL shape rejected")
	}
	for _, s := range []string{
		"http://login.tailscale.com/a/example", "https://login.tailscale.com.evil.invalid/a/example",
		"https://login.tailscale.com/a/", "https://login.tailscale.com/a/../",
		"https://login.tailscale.com/a/foo?next=https://example.invalid", "file:///local",
	} {
		if approvalURL.MatchString(s) {
			t.Fatal("unsafe destination accepted")
		}
	}
}

func TestLiveIdentity(t *testing.T) {
	st := &ipnstate.Status{
		BackendState: "Running", Self: &ipnstate.PeerStatus{InNetworkMap: true, ID: "sender"},
		CurrentTailnet: &ipnstate.TailnetStatus{StableID: "tailnet-example"},
		TailscaleIPs:   []netip.Addr{netip.MustParseAddr("100.64.0.1")},
	}
	if n, err := liveIdentity(st); err != nil || n.ip != st.TailscaleIPs[0] || n.id != "sender" || n.tailnet != "tailnet-example" {
		t.Fatal("did not bind running node")
	}
	st.Self.Expired = true
	if _, err := liveIdentity(st); err == nil {
		t.Fatal("expired node accepted")
	}
	st.Self.Expired = false
	st.TailscaleIPs = []netip.Addr{netip.MustParseAddr("192.0.2.1")}
	if _, err := liveIdentity(st); err == nil {
		t.Fatal("non-Tailnet address accepted")
	}
	if _, err := liveIdentity(nil); err == nil {
		t.Fatal("missing status accepted")
	}
}
