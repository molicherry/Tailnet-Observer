package derpservice

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"

	"tailscale.com/tsnet"
)

// Embedded creates the verifier in the same executable as the private
// listener. There is no host TUN, public net.Listener or userspace proxy.
func Embedded(path, name string) (*Endpoint, error) {
	info, e := os.Lstat(path)
	if !filepath.IsAbs(path) || e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errNotMember
	}
	quiet := func(string, ...any) {}
	s := &tsnet.Server{Dir: path, Hostname: name, Logf: quiet, UserLogf: quiet}
	lc, e := s.LocalClient()
	if e != nil {
		return nil, errNotMember
	}
	return &Endpoint{api: lc, close: s.Close,
		listen: func(ctx context.Context, me identity, port uint16) (net.Listener, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return s.Listen("tcp", netip.AddrPortFrom(me.address, port).String())
		},
		dial: func(ctx context.Context, me identity, dst netip.AddrPort) (net.Conn, error) {
			dialer, ok := s.Sys().Dialer.GetOK()
			if !ok || dialer == nil || dialer.UseNetstackForIP == nil || !dialer.UseNetstackForIP(dst.Addr()) || dialer.NetstackDialTCP == nil {
				return nil, errNotMember
			}
			return dialer.NetstackDialTCP(ctx, dst)
		},
	}, nil
}
