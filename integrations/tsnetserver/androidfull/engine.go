package androidfull

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/client/local"
	"tailscale.com/tsnet"
)

type core struct {
	server *tsnet.Server
	client *local.Client
}

func privateDir(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return errUnavailable
	}
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return errUnavailable
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errUnavailable
	}
	return nil
}

func start(dir string, dev *Device) (*core, error) {
	home := filepath.Join(dir, "vpn")
	if err := privateDir(home); err != nil {
		return nil, err
	}
	silent := func(string, ...any) {}
	srv := &tsnet.Server{Dir: home, Hostname: "observer-android", Tun: dev, Logf: silent, UserLogf: silent}
	if err := srv.Start(); err != nil {
		return nil, errUnavailable
	}
	lc, err := srv.LocalClient()
	if err != nil {
		return nil, errors.Join(errUnavailable, srv.Close())
	}
	return &core{srv, lc}, nil
}
func (c *core) status(ctx context.Context) (status, error) {
	return readStatus(ctx, c.client.DoLocalRequest)
}
func (c *core) frame(ctx context.Context, node string) (full.Frame, error) {
	return full.ReadLocalFrame(ctx, c.client.DoLocalRequest, node, "android")
}
func (c *core) verify(ctx context.Context, t target) error {
	s, err := c.status(ctx)
	if err != nil {
		return sdk.ErrPeerVerificationFailed
	}
	actual, err := targetFor(s, t.Address)
	if err != nil || actual != t {
		return sdk.ErrPeerVerificationFailed
	}
	w, err := c.client.WhoIs(ctx, t.Address+":8080")
	if err != nil || ctx.Err() != nil || w == nil || w.Node == nil || w.UserProfile == nil {
		return sdk.ErrPeerVerificationFailed
	}
	n := w.Node
	if string(n.StableID) != t.Node || n.Sharer != 0 || !n.Hostinfo.Valid() || n.Hostinfo.ShareeNode() || n.IsJailed || n.IsWireGuardOnly || n.Expired ||
		(!n.KeyExpiry.IsZero() && !time.Now().Before(n.KeyExpiry)) ||
		(n.StableTailnetID != "" && string(n.StableTailnetID) != t.Origin.Network) {
		return sdk.ErrPeerVerificationFailed
	}
	for _, a := range n.Addresses {
		if a.IsSingleIP() && a.Addr().String() == t.Address {
			return nil
		}
	}
	return sdk.ErrPeerVerificationFailed
}
func (c *core) dial(ctx context.Context, dst netip.AddrPort) (net.Conn, error) {
	// Use the pinned core's netstack explicitly. UserDial can fall back to a
	// regular socket if a peer vanishes between netmap lookup and dial.
	d, ok := c.server.Sys().Dialer.GetOK()
	if !ok || d == nil || d.NetstackDialTCP == nil || d.UseNetstackForIP == nil || dst.Port() != 8080 ||
		!dst.Addr().Is4() || !privateAddress(dst.Addr().String()) || !d.UseNetstackForIP(dst.Addr()) {
		return nil, sdk.ErrPeerVerificationFailed
	}
	return d.NetstackDialTCP(ctx, dst)
}
func (c *core) changed() {
	if mon, ok := c.server.Sys().NetMon.GetOK(); ok && mon != nil {
		mon.InjectEvent()
	}
}
func (c *core) logout(ctx context.Context) error { return c.client.Logout(ctx) }
func (c *core) login(ctx context.Context) error  { return c.client.StartLoginInteractive(ctx) }

func (c *core) submitKey(ctx context.Context, page string, input []byte) error {
	defer clear(input)
	s, e := c.client.Status(ctx)
	if e != nil || s == nil || s.AuthURL != page {
		return errUnavailable
	}
	p, e := c.client.GetPrefs(ctx)
	if e != nil {
		return errUnavailable
	}
	return enroll.Begin(ctx, c.client, s, p, input)
}
func (c *core) close() error { return c.server.Close() }
