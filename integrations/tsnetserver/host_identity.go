package main

import (
	"context"
	"net/netip"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
)

// This is the entire host API available to the private listener. Only the
// Linux adapter knows how to contact the system daemon.
type hostAPI interface {
	localIdentity
	GetPrefs(context.Context) (*ipn.Prefs, error)
}

type hostSnapshot struct {
	status *ipnstate.Status
	ip     netip.Addr
	index  int
}

type hostSystem struct {
	api   hostAPI
	index func(netip.Addr) (int, error)
}

func (s hostSystem) snapshot(ctx context.Context, ipv6 bool) (hostSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	prefs, err := s.api.GetPrefs(ctx)
	if err != nil || prefs == nil || !prefs.WantRunning || prefs.LoggedOut || prefs.ShieldsUp ||
		(prefs.ControlURL != "" && !ipn.IsLoginServerSynonym(prefs.ControlURL)) {
		return hostSnapshot{}, errHost
	}
	st, err := s.api.StatusWithoutPeers(ctx)
	if err != nil || st == nil || !st.TUN || !st.HaveNodeKey || st.CurrentTailnet == nil ||
		st.Self == nil || !st.Self.Online || !ingest.ValidID(string(st.Self.ID)) || st.BackendState != "Running" ||
		!st.Self.InNetworkMap || st.Self.Expired || (st.Self.KeyExpiry != nil && !time.Now().Before(*st.Self.KeyExpiry)) ||
		(st.CurrentTailnet.StableID != "" && !ingest.ValidID(string(st.CurrentTailnet.StableID))) {
		return hostSnapshot{}, errHost
	}
	for _, ip := range st.TailscaleIPs {
		if !validFieldIP(ip) || ip.Is6() != ipv6 {
			continue
		}
		idx, err := s.index(ip)
		if err != nil || idx <= 0 || ctx.Err() != nil {
			return hostSnapshot{}, errHost
		}
		return hostSnapshot{st, ip, idx}, nil
	}
	return hostSnapshot{}, errHost
}

// The network pin comes from the locally verified Windows reader over the
// trusted interactive exchange. Don't manufacture a Tailnet ID in Status.
func (s hostSnapshot) pairedNode(src liveNode) (liveNode, *hostPairing, error) {
	dst, err := boundIdentity(s.status, src.ip.Is6(), src.tailnet)
	if err != nil || dst.ip != s.ip || dst.id == src.id || dst.ip == src.ip || !validFieldIP(src.ip) ||
		!ingest.ValidID(src.id) || !ingest.ValidID(src.tailnet) {
		return liveNode{}, nil, errHost
	}
	return dst, &hostPairing{ReaderIP: src.ip.String(), RequirePairedNetwork: s.status.CurrentTailnet.StableID == ""}, nil
}

type hostGuard struct {
	sys                hostSystem
	v                  verifier
	reader             netip.AddrPort
	index              int
	allowPairedNetwork bool
}

func (s hostSystem) guard(ns protocol.NamespaceBinding, ip netip.Addr, pin *hostPairing, index int) (*hostGuard, error) {
	if pin == nil || !validFieldIP(ip) || index < 1 || !ingest.ValidID(ns.ServerNodeID) ||
		!ingest.ValidID(ns.LocalNodeID) || !ingest.ValidID(ns.TailnetID) || ns.LocalNodeID == ns.ServerNodeID {
		return nil, errHost
	}
	src, err := netip.ParseAddr(pin.ReaderIP)
	if err != nil || !validFieldIP(src) || src == ip || src.BitLen() != ip.BitLen() {
		return nil, errHost
	}
	return &hostGuard{sys: s, v: verifier{client: s.api, serverIP: ip, ns: ns}, reader: netip.AddrPortFrom(src, fieldPort),
		index: index, allowPairedNetwork: pin.RequirePairedNetwork}, nil
}

// Older daemons do not expose the stable network ID. In this case require
// the original, directly assigned and unshared reader to remain in the map.
// The reader does not need to be online. Its expiry/removal fails closed.
func (g *hostGuard) check(ctx context.Context, requireReader bool) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	now, err := g.sys.snapshot(ctx, g.v.serverIP.Is6())
	if err != nil || now.ip != g.v.serverIP || now.index != g.index || !g.v.validSelfFor(now.status, g.allowPairedNetwork) {
		return errHost
	}
	if requireReader || now.status.CurrentTailnet.StableID == "" {
		id, err := g.v.whoIsFor(ctx, g.reader.String(), g.allowPairedNetwork)
		if err != nil || id != g.v.ns.LocalNodeID {
			return errIdentity
		}
	}
	return ctx.Err()
}

func (g *hostGuard) whoIs(ctx context.Context, remote string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	id, err := g.v.whoIsFor(ctx, remote, g.allowPairedNetwork)
	if err != nil || g.check(ctx, false) != nil {
		return "", errIdentity
	}
	return id, nil
}
