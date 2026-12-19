package embedded

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

// ProtectedUnderlay snapshots the active host VPN and its underlying DNS.
// The returned control must protect the socket synchronously or refuse it,
// including when the VPN instance or underlying network has changed.
type ProtectedUnderlay func(context.Context) (netip.Addr, func(syscall.RawConn) error)

var errProtection = errors.New("protected network unavailable")

func fallbackHost(c Config) (string, error) {
	if !c.PublicFallbackEnabled && c.PublicFallbackURL == "" {
		return "", nil
	}
	host, ok := strings.CutPrefix(c.PublicFallbackURL, "https://")
	primary, err := url.Parse(c.Server)
	if !c.PublicFallbackEnabled || !ok || !protocol.ValidTunnelHost(host) || err != nil || primary.Hostname() == "" || strings.EqualFold(host, primary.Hostname()) {
		return "", ingest.ErrEmbeddedBinding
	}
	return host, nil
}

// All network operations remain deferred until the private controller has
// selected this authorized fallback. No ordinary dialer, proxy or global
// resolver may be substituted if the host cannot protect a socket.
func (u ProtectedUnderlay) network(ctx context.Context) (sdk.Dialer, sdk.HostResolver, error) {
	if u == nil || ctx.Err() != nil {
		return nil, nil, errProtection
	}
	dns, protect := u(ctx)
	if protect == nil || ctx.Err() != nil || !dns.IsGlobalUnicast() || dns.Is4In6() || dns.Zone() != "" ||
		protocol.IsTailnetIP(dns) || protocol.IsFakeIP(dns) {
		return nil, nil, errProtection
	}
	dialer := protectedDialer{protect: protect}
	lookup := func(ctx context.Context, host string) ([]netip.Addr, error) {
		if !protocol.ValidTunnelHost(host) || ctx.Err() != nil {
			return nil, errProtection
		}
		var used atomic.Bool
		resolver := net.Resolver{PreferGo: true, StrictErrors: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			if network != "udp" && network != "tcp" {
				return nil, errProtection
			}
			// Resolve only via the current host DNS, with no search suffixes.
			conn, err := dialer.connect(ctx, network, netip.AddrPortFrom(dns, 53))
			if err == nil {
				used.Store(true)
			}
			return conn, err
		}}
		ips, err := resolver.LookupNetIP(ctx, "ip", host+".")
		if err != nil || !used.Load() || len(ips) == 0 || ctx.Err() != nil {
			return nil, errProtection
		}
		// The SDK validates every answer before selecting a literal address.
		return ips, nil
	}
	return dialer, lookup, nil
}

type protectedDialer struct{ protect func(syscall.RawConn) error }

func (d protectedDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	dst, err := netip.ParseAddrPort(addr)
	if err != nil || network != "tcp" || dst.Port() != 443 || dst.Addr().Is4In6() || !sdk.ValidPublicDestination(dst.Addr()) {
		return nil, errProtection
	}
	return d.connect(ctx, network, dst)
}

func (d protectedDialer) connect(ctx context.Context, network string, dst netip.AddrPort) (net.Conn, error) {
	if ctx.Err() != nil || d.protect == nil {
		return nil, errProtection
	}
	dialer := net.Dialer{Timeout: 10 * time.Second, ControlContext: func(check context.Context, _, _ string, raw syscall.RawConn) error {
		if check.Err() != nil || d.protect(raw) != nil || check.Err() != nil {
			return errProtection
		}
		return nil
	}}
	c, err := dialer.DialContext(ctx, network, dst.String())
	if err != nil {
		return nil, errProtection
	}
	return c, nil
}
