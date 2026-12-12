//go:build integration

package main

import (
	"net"
	"net/netip"
	"os"
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// This integration preflight inspects only local Windows interface metadata.
func TestPinnedWindowsInterface(t *testing.T) {
	if os.Getenv("OBSERVER_CHECK_INTERFACE") != "1" {
		t.Skip("requires opt-in to inspect the installed Windows Tailscale interface")
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal("cannot enumerate local interfaces")
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err == nil && p.Addr().Is4() && protocol.IsTailnetIP(p.Addr()) && checkLiveInterface(p.Addr()) == nil {
				return
			}
		}
	}
	t.Fatal(errPinnedRoute)
}
