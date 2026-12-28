package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"golang.org/x/sys/unix"
)

// Only support an installed kernel-mode Tailscale client. No route lookup
// through a proxy, userspace fallback or change to the host's VPN settings.
const linuxDevice = "tailscale0"

func linuxInterface(src netip.Addr) (int, error) {
	if !validFieldIP(src) {
		return 0, errPinnedRoute
	}
	dev, err := net.InterfaceByName(linuxDevice)
	if err != nil || dev.Index <= 0 || dev.Flags&net.FlagUp == 0 || dev.Flags&net.FlagPointToPoint == 0 {
		return 0, errPinnedRoute
	}
	addrs, err := dev.Addrs()
	if err != nil {
		return 0, errPinnedRoute
	}
	for _, addr := range addrs {
		if p, err := netip.ParsePrefix(addr.String()); err == nil && p.Addr() == src && p.IsSingleIP() {
			return dev.Index, nil
		}
	}
	return 0, errPinnedRoute
}

func checkLiveInterface(src netip.Addr) error {
	_, err := linuxInterface(src)
	return err
}

func openPinned(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
	if dst.Port() != fieldPort {
		return nil, errPinnedRoute
	}
	return openPrivateTCP(ctx, src, dst)
}

// Both call sites pin their own fixed port. This helper never accepts a
// hostname, alternate interface, proxy or route outside the kernel tunnel.
func openPrivateTCP(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
	index, err := linuxInterface(src)
	if err != nil || !validFieldIP(dst.Addr()) || src == dst.Addr() || dst.Addr().BitLen() != src.BitLen() || (dst.Port() != fieldPort && (dst.Port() != relayprobe.Port || !dst.Addr().Is4())) {
		return nil, errPinnedRoute
	}
	family := fieldNetwork(src)
	dial := net.Dialer{
		Timeout: 10 * time.Second, LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(src, 0)),
		Control: func(network, addr string, raw syscall.RawConn) error {
			if network != family || addr != dst.String() {
				return errPinnedRoute
			}
			var bound bool
			err := raw.Control(func(fd uintptr) {
				if unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, linuxDevice) != nil {
					return
				}
				name, err := unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
				bound = err == nil && name == linuxDevice
				if bound && dst.Port() == relayprobe.Port {
					actual, e := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_BINDTOIFINDEX)
					bound = e == nil && actual == index
				}
			})
			if err != nil || !bound {
				return errPinnedRoute
			}
			return nil
		},
	}
	conn, err := dial.DialContext(ctx, family, dst.String())
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, errPinnedRoute) && (errors.Is(err, unix.ENETUNREACH) || errors.Is(err, unix.EHOSTUNREACH) || errors.Is(err, unix.ETIMEDOUT) || isConnectTimeout(err)) {
			return nil, sdk.ErrTailnetUnreachable
		}
		return nil, errPinnedRoute
	}
	local, okLocal := conn.LocalAddr().(*net.TCPAddr)
	remote, okRemote := conn.RemoteAddr().(*net.TCPAddr)
	after, err := linuxInterface(src)
	if err != nil || after != index || !okLocal || !okRemote || local.AddrPort().Addr() != src || remote.AddrPort() != dst {
		if conn.Close() != nil {
			return nil, errors.Join(errPinnedRoute, errors.New("failed to close unverified connection"))
		}
		return nil, errPinnedRoute
	}
	return conn, nil
}
