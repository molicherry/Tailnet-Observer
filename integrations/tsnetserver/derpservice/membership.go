// Package derpservice hosts Observer's Tailnet-only DERP transport.
// Every socket is a private WireGuard stream. The application key used for
// the DERP session is deliberately independent of the device private key.
package derpservice

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

const DefaultPort = 33433

var errNotMember = errors.New("private Tailnet identity unavailable")
var errNeedsLogin = errors.New("private Tailnet login required")

type identityAPI interface {
	StatusWithoutPeers(context.Context) (*ipnstate.Status, error)
	GetPrefs(context.Context) (*ipn.Prefs, error)
	WhoIs(context.Context, string) (*apitype.WhoIsResponse, error)
	WhoIsNodeKey(context.Context, key.NodePublic) (*apitype.WhoIsResponse, error)
}
type identity struct {
	address netip.Addr
	id      string
	network string
	scope   string
	index   int
}

type Endpoint struct {
	api    identityAPI
	kernel bool
	index  func(netip.Addr) (int, error)
	listen func(context.Context, identity, uint16) (net.Listener, error)
	dial   func(context.Context, identity, netip.AddrPort) (net.Conn, error)
	close  func() error
}

func (e *Endpoint) Close() error {
	if e.close == nil {
		return nil
	}
	return e.close()
}

func (e *Endpoint) self(parent context.Context) (identity, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	st, err := e.api.StatusWithoutPeers(ctx)
	if err != nil || st == nil {
		return identity{}, errNotMember
	}
	if st.BackendState == "NeedsLogin" || st.BackendState == "NeedsMachineAuth" || st.BackendState == "NoState" {
		return identity{}, errNeedsLogin
	}
	if st.BackendState != "Running" || !st.HaveNodeKey || st.Self == nil || !st.Self.InNetworkMap || !st.Self.Online || st.Self.ID == "" || st.Self.PublicKey.IsZero() || st.Self.Expired ||
		st.Self.KeyExpiry != nil && !time.Now().Before(*st.Self.KeyExpiry) || st.CurrentTailnet == nil || e.kernel && !st.TUN {
		return identity{}, errNotMember
	}
	p, err := e.api.GetPrefs(ctx)
	if err != nil || p == nil || !p.WantRunning || p.LoggedOut || p.ShieldsUp || p.ControlURL != "" && !ipn.IsLoginServerSynonym(p.ControlURL) {
		return identity{}, errNotMember
	}
	network := string(st.CurrentTailnet.StableID)
	if network == "" && st.CurrentTailnet.Name == "" {
		return identity{}, errNotMember
	}
	for _, addr := range st.TailscaleIPs {
		if !addr.Is4() || !protocol.IsTailnetIP(addr) || !slices.Contains(st.Self.TailscaleIPs, addr) {
			continue
		}
		i := identity{address: addr, id: string(st.Self.ID), network: network}
		// Older daemons lack StableID. Pin the exact local node + current
		// control profile. Admission below still requires two LocalAPI proofs.
		i.scope = d.Hash([]string{i.id, i.network, st.CurrentTailnet.Name, addr.String()})
		if e.kernel {
			i.index, err = e.index(addr)
			if err != nil || i.index < 1 {
				return identity{}, errNotMember
			}
		}
		if err := ctx.Err(); err != nil {
			return identity{}, err
		}
		return i, nil
	}
	return identity{}, errNotMember
}

func validProof(w *apitype.WhoIsResponse, addr netip.Addr, me identity) bool {
	if w == nil || w.Node == nil || w.UserProfile == nil {
		return false
	}
	n := w.Node
	if n.StableID == "" || string(n.StableID) == me.id || n.Key.IsZero() || w.UserProfile.ID != n.User || n.Sharer != 0 || !n.Hostinfo.Valid() || n.Hostinfo.ShareeNode() || n.Expired || n.IsJailed || n.IsWireGuardOnly ||
		!n.KeyExpiry.IsZero() && !time.Now().Before(n.KeyExpiry) || n.StableTailnetID != "" && string(n.StableTailnetID) != me.network {
		return false
	}
	for _, p := range n.Addresses {
		if p.IsSingleIP() && p.Addr() == addr {
			return true
		}
	}
	return false
}

func (e *Endpoint) member(parent context.Context, pin identity, remote string) (string, error) {
	src, err := netip.ParseAddrPort(remote)
	if err != nil || !src.Addr().Is4() || !protocol.IsTailnetIP(src.Addr()) || src.Addr() == pin.address || src.Port() == 0 {
		return "", errNotMember
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	me, err := e.self(ctx)
	if err != nil || me != pin {
		return "", errNotMember
	}
	w, err := e.api.WhoIs(ctx, src.String())
	if err != nil || !validProof(w, src.Addr(), me) {
		return "", errNotMember
	}
	k, err := e.api.WhoIsNodeKey(ctx, w.Node.Key)
	if err != nil || !validProof(k, src.Addr(), me) || k.Node.StableID != w.Node.StableID || k.Node.User != w.Node.User || k.Node.Key != w.Node.Key || ctx.Err() != nil {
		return "", errNotMember
	}
	return string(w.Node.StableID), nil
}

// Only callers with a current private endpoint can expose a listener.
func (e *Endpoint) open(ctx context.Context, me identity, port uint16) (net.Listener, error) {
	if e.listen == nil || port == 0 || !protocol.IsTailnetIP(me.address) {
		return nil, errNotMember
	}
	ln, err := e.listen(ctx, me, port)
	if err != nil {
		return nil, err
	}
	latest, err := e.self(ctx)
	if err != nil || latest != me || ln.Addr().String() != netip.AddrPortFrom(me.address, port).String() {
		return nil, errors.Join(errNotMember, ln.Close())
	}
	return ln, nil
}
func (e *Endpoint) connect(ctx context.Context, dst netip.AddrPort, known string) (net.Conn, error) {
	if !protocol.IsTailnetIP(dst.Addr()) || !dst.Addr().Is4() || dst.Port() == 0 || e.dial == nil {
		return nil, errNotMember
	}
	me, err := e.self(ctx)
	if err != nil {
		return nil, err
	}
	before, err := e.member(ctx, me, dst.String())
	if err != nil || known != "" && before != known {
		return nil, errNotMember
	}
	c, err := e.dial(ctx, me, dst)
	if err != nil {
		return nil, err
	}
	after, err := e.member(ctx, me, c.RemoteAddr().String())
	local, parse := netip.ParseAddrPort(c.LocalAddr().String())
	if err != nil || before != after || c.RemoteAddr().String() != dst.String() || parse != nil || local.Addr() != me.address {
		return nil, errors.Join(errNotMember, c.Close())
	}
	return c, nil
}
