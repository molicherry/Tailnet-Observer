//go:build integration

package main

import (
	"context"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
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

// This preflight queries only the local daemon and Windows routing table.
// No TCP connection, login, route change or test node is needed.
func TestPinnedWindowsRoutes(t *testing.T) {
	if os.Getenv("OBSERVER_CHECK_INTERFACE") != "1" || os.Getenv("OBSERVER_CHECK_LOCAL_WHOIS") != "1" {
		t.Skip("requires local interface and WhoIs opt-in")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	lc := new(local.Client)
	st, err := lc.Status(ctx)
	if err != nil || st == nil {
		t.Fatal("installed LocalAPI unavailable")
	}
	for _, v6 := range []bool{false, true} {
		name := "IPv4"
		if v6 {
			name = "IPv6"
		}
		t.Run(name, func(t *testing.T) {
			src, err := installedNode(ctx, lc, v6)
			if err != nil {
				t.Fatal(err)
			}
			for _, peer := range st.Peer {
				if peer == nil || !peer.Active || peer.CurAddr == "" || peer.ID == "" ||
					peer.Expired || peer.ShareeNode || peer.AltSharerUserID != 0 {
					continue
				}
				for _, dst := range peer.TailscaleIPs {
					if !validFieldIP(dst) || dst.Is6() != v6 {
						continue
					}
					ns := protocol.NamespaceBinding{
						ServerNodeID: string(peer.ID), LocalNodeID: src.id, TailnetID: src.tailnet,
						InstanceID: "local-preflight", Channel: protocol.TransportModeSchemeCPublicDomainHTTPS,
						ServerURL: "https://observer.example.com:8080",
					}
					p, err := livePolicy(lc, ns, src.ip, dst)
					if err != nil || p.VerifyTailnetPeer(ctx, dst, ns.ServerNodeID) != nil {
						t.Fatal("cannot confirm the active peer on the selected address family")
					}
					if _, err := pinnedIndex(src.ip, dst); err != nil {
						t.Fatal(err)
					}
					return
				}
			}
			t.Skip("no eligible active direct peer with this address family")
		})
	}
}
