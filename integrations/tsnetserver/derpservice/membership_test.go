package derpservice

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

type membershipFixture struct {
	status         ipnstate.Status
	prefs          ipn.Prefs
	address, byKey tailcfg.Node
}

func (m *membershipFixture) StatusWithoutPeers(ctx context.Context) (*ipnstate.Status, error) {
	return &m.status, ctx.Err()
}
func (m *membershipFixture) GetPrefs(ctx context.Context) (*ipn.Prefs, error) {
	return &m.prefs, ctx.Err()
}
func proof(n *tailcfg.Node) *apitype.WhoIsResponse {
	return &apitype.WhoIsResponse{Node: n, UserProfile: &tailcfg.UserProfile{ID: n.User}}
}
func (m *membershipFixture) WhoIs(ctx context.Context, _ string) (*apitype.WhoIsResponse, error) {
	return proof(&m.address), ctx.Err()
}
func (m *membershipFixture) WhoIsNodeKey(ctx context.Context, k key.NodePublic) (*apitype.WhoIsResponse, error) {
	if k != m.address.Key {
		return nil, errNotMember
	}
	return proof(&m.byKey), ctx.Err()
}
func identities() (*Endpoint, *membershipFixture) {
	ip := netip.MustParseAddr("100.64.0.10")
	peer := tailcfg.Node{StableID: "other", Key: key.NewNode().Public(), User: 2, Hostinfo: (&tailcfg.Hostinfo{}).View(), Addresses: []netip.Prefix{netip.MustParsePrefix("100.64.0.11/32")}}
	api := &membershipFixture{status: ipnstate.Status{BackendState: "Running", TUN: true, HaveNodeKey: true, TailscaleIPs: []netip.Addr{ip},
		Self:           &ipnstate.PeerStatus{ID: "me", InNetworkMap: true, Online: true, TailscaleIPs: []netip.Addr{ip}, PublicKey: key.NewNode().Public()},
		CurrentTailnet: &ipnstate.TailnetStatus{Name: "test", StableID: "lab"}}, prefs: ipn.Prefs{WantRunning: true}, address: peer, byKey: peer}
	return &Endpoint{api: api, kernel: true, index: func(netip.Addr) (int, error) { return 3, nil }}, api
}
func TestMemberNeedsCurrentLocalAndBothRemoteProofs(t *testing.T) {
	for _, mode := range []string{"member", "legacy", "login", "network", "index", "shields", "tun", "dns-only", "shared", "key", "foreign", "off-map", "expired", "new-id", "different-user", "broad", "jailed", "unknown-control", "self", "not-tailnet", "port", "no-peer-info", "key-time", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			ep, api := identities()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "legacy" {
				api.status.CurrentTailnet.StableID = ""
			}
			me, err := ep.self(ctx)
			if err != nil {
				t.Fatal(err)
			}
			addr := "100.64.0.11:54321"
			switch mode {
			case "login":
				api.status.BackendState = "NeedsLogin"
			case "network":
				api.status.CurrentTailnet.StableID = "other"
			case "index":
				ep.index = func(netip.Addr) (int, error) { return 5, nil }
			case "shields":
				api.prefs.ShieldsUp = true
			case "tun":
				api.status.TUN = false
			case "dns-only":
				api.status.Self.TailscaleIPs = nil
			case "shared":
				api.address.Sharer = 8
			case "key":
				api.byKey.Key = key.NewNode().Public()
			case "foreign":
				api.byKey.StableTailnetID = "different"
			case "off-map":
				api.status.Self.InNetworkMap = false
			case "expired":
				api.address.Expired = true
			case "different-user":
				api.byKey.User++
			case "new-id":
				api.byKey.StableID = "moved"
			case "broad":
				api.address.Addresses = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/24")}
			case "jailed":
				api.byKey.IsJailed = true
			case "unknown-control":
				api.prefs.ControlURL = "https://other.example.invalid"
			case "self":
				addr = "100.64.0.10:1000"
			case "not-tailnet":
				addr = "192.0.2.5:54321"
			case "port":
				addr = "100.64.0.11:0"
			case "no-peer-info":
				api.address.Hostinfo = tailcfg.HostinfoView{}
			case "key-time":
				api.byKey.KeyExpiry = time.Now().Add(-time.Minute)
			case "cancelled":
				cancel()
			}
			id, err := ep.member(ctx, me, addr)
			if mode == "member" || mode == "legacy" {
				if id != "other" || err != nil {
					t.Fatal("legitimate proof rejected", err)
				}
			} else if id != "" || err == nil {
				t.Fatal("untrusted membership")
			}
		})
	}
}
