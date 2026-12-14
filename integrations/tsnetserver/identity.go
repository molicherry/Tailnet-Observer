package main

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
)

type localIdentity interface {
	StatusWithoutPeers(context.Context) (*ipnstate.Status, error)
	WhoIs(context.Context, string) (*apitype.WhoIsResponse, error)
}

type verifier struct {
	client   localIdentity
	ns       protocol.NamespaceBinding
	serverIP netip.Addr // Pinned for Scheme A and both sides of each field check.
}

func (v *verifier) validSelf(st *ipnstate.Status) bool {
	return v.validSelfFor(st, false)
}

// The old installed Linux daemon can omit the stable Tailnet ID. Only
// writer-only enrollment pins may require a second, server-side check.
// An explicitly different ID is always a hard failure.
func (v *verifier) validSelfFor(st *ipnstate.Status, requireServerProof bool) bool {
	if st == nil || st.BackendState != "Running" || st.Self == nil || !st.Self.InNetworkMap ||
		st.Self.Expired || (st.Self.KeyExpiry != nil && !time.Now().Before(*st.Self.KeyExpiry)) ||
		st.Self.ID == "" || string(st.Self.ID) != v.ns.ServerNodeID ||
		st.CurrentTailnet == nil || v.ns.TailnetID == "" {
		return false
	}
	id := string(st.CurrentTailnet.StableID)
	if id != v.ns.TailnetID && (id != "" || !requireServerProof) {
		return false
	}
	// Only the general Scheme C service can listen on all its Tailnet IPs.
	anySelfIP := !v.serverIP.IsValid() && v.ns.Channel == protocol.TransportModeSchemeCPublicDomainHTTPS
	for _, addr := range st.TailscaleIPs {
		if protocol.IsTailnetIP(addr) && (anySelfIP || addr.Unmap() == v.serverIP) {
			return true
		}
	}
	return false
}

var errIdentity = errors.New("unable to confirm private peer")

func (v *verifier) whoIs(ctx context.Context, remote string) (string, error) {
	return v.whoIsFor(ctx, remote, false)
}

func (v *verifier) whoIsFor(ctx context.Context, remote string, requireServerProof bool) (string, error) {
	src, err := netip.ParseAddrPort(remote)
	if err != nil || src.Port() == 0 || !protocol.IsTailnetIP(src.Addr()) || v.client == nil {
		return "", errIdentity
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	st, err := v.client.StatusWithoutPeers(ctx)
	if err != nil || !v.validSelfFor(st, requireServerProof) {
		return "", errIdentity
	}
	resp, err := v.client.WhoIs(ctx, remote)
	if err != nil || ctx.Err() != nil || resp == nil || resp.Node == nil || resp.UserProfile == nil {
		return "", errIdentity
	}
	n := resp.Node
	// v1.106.4 normally supplies StableTailnetID only for self. Reject
	// both forms of node sharing and pin each peer by its approved stable ID.
	if !ingest.ValidID(string(n.StableID)) || string(n.StableID) == v.ns.ServerNodeID ||
		n.Sharer != 0 || !n.Hostinfo.Valid() || n.Hostinfo.ShareeNode() || n.Expired ||
		n.IsJailed || n.IsWireGuardOnly || (!n.KeyExpiry.IsZero() && !time.Now().Before(n.KeyExpiry)) ||
		(n.StableTailnetID != "" && string(n.StableTailnetID) != v.ns.TailnetID) {
		return "", errIdentity
	}
	// WhoIs can also resolve a subnet router. Only an address assigned
	// directly to the peer may establish the identity for this request.
	for _, p := range n.Addresses {
		if p.IsSingleIP() && p.Addr().Unmap() == src.Addr().Unmap() {
			return string(n.StableID), nil
		}
	}
	return "", errIdentity
}
