//go:build integration

package main

import (
	"context"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
)

// TestInstalledLocalWhoIs uses only the installed daemon's in-memory view.
// The port is synthetic. No peer is dialed and no server is started.
func TestInstalledLocalWhoIs(t *testing.T) {
	if os.Getenv("OBSERVER_CHECK_LOCAL_WHOIS") != "1" {
		t.Skip("requires opt-in to the installed Tailscale LocalAPI")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	lc := new(local.Client)
	st, err := lc.Status(ctx)
	if err != nil || st == nil || st.Self == nil || st.CurrentTailnet == nil || len(st.TailscaleIPs) == 0 {
		t.Fatal("local daemon did not provide a usable status")
	}
	v := verifier{
		client: lc,
		ns: protocol.NamespaceBinding{
			Channel:      protocol.TransportModeSchemeATailnetHTTP,
			ServerNodeID: string(st.Self.ID),
			TailnetID:    string(st.CurrentTailnet.StableID),
		},
		serverIP: st.TailscaleIPs[0].Unmap(),
	}
	self, err := lc.StatusWithoutPeers(ctx)
	if err != nil || !v.validSelf(self) {
		t.Fatal("local status without peers did not confirm the same active node and tailnet")
	}
	checked := make(map[bool]bool)
	for _, peer := range st.Peer {
		if peer == nil || !peer.Active || peer.CurAddr == "" || peer.ID == "" ||
			peer.Expired || peer.ShareeNode || peer.AltSharerUserID != 0 {
			continue
		}
		for _, ip := range peer.TailscaleIPs {
			ip = ip.Unmap()
			if checked[ip.Is4()] || !protocol.IsTailnetIP(ip) {
				continue
			}
			id, err := v.whoIs(ctx, netip.AddrPortFrom(ip, 12345).String())
			if err != nil || id != string(peer.ID) {
				t.Fatal("local WhoIs did not confirm an active peer's stable identity")
			}
			checked[ip.Is4()] = true
		}
		if len(checked) == 2 {
			break
		}
	}
	if len(checked) == 0 {
		t.Skip("no eligible active direct peer in local status")
	}
	t.Logf("local WhoIs matched the status ID for IPv4=%t IPv6=%t", checked[true], checked[false])
}
