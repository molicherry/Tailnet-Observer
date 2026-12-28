package main

import (
	"context"
	"errors"
	"math/bits"
	"net"
	"net/netip"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"golang.org/x/sys/windows"
	"tailscale.com/tsconst"
)

// Require the route selected by Windows to belong to the same official
// Wintun adapter whose source address we bind. Never change system routes.
func pinnedIndex(src, dst netip.Addr) (uint32, error) {
	if !validFieldIP(src) || !validFieldIP(dst) || src.BitLen() != dst.BitLen() || src == dst {
		return 0, errPinnedRoute
	}
	var sa windows.Sockaddr
	if dst.Is4() {
		sa = &windows.SockaddrInet4{Addr: dst.As4()}
	} else {
		sa = &windows.SockaddrInet6{Addr: dst.As16()}
	}
	var index uint32
	if err := windows.GetBestInterfaceEx(sa, &index); err != nil || index == 0 || (dst.Is4() && index >= 1<<24) {
		return 0, errPinnedRoute
	}
	return index, checkAdapter(index, src)
}

func checkLiveInterface(src netip.Addr) error {
	ifaces, err := net.Interfaces()
	if err != nil || !validFieldIP(src) {
		return errPinnedRoute
	}
	for _, iface := range ifaces {
		if checkAdapter(uint32(iface.Index), src) == nil {
			return nil
		}
	}
	return errPinnedRoute
}

func checkAdapter(index uint32, src netip.Addr) error {
	row := windows.MibIfRow2{InterfaceIndex: index}
	guid, err := windows.GUIDFromString(tsconst.WintunInterfaceGUID)
	if err != nil || windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row) != nil ||
		row.InterfaceGuid != guid || row.OperStatus != windows.IfOperStatusUp {
		return errPinnedRoute
	}
	iface, err := net.InterfaceByIndex(int(index))
	if err != nil {
		return errPinnedRoute
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return errPinnedRoute
	}
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Unmap() == src {
			return nil
		}
	}
	return errPinnedRoute
}

// IP_UNICAST_IF takes an IPv4 index in network order. IPV6_UNICAST_IF
// takes an IPv6 index in host order. Both have option number 31 on Windows.
func pinnedSocketOption(src netip.Addr, index uint32) (level, value int) {
	if src.Is4() {
		return windows.IPPROTO_IP, int(bits.ReverseBytes32(index))
	}
	return windows.IPPROTO_IPV6, int(index)
}

func openPrivateTCP(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
	if dst.Port() != relayprobe.Port || !relayprobe.CandidateIP(src) || !relayprobe.CandidateIP(dst.Addr()) || src == dst.Addr() {
		return nil, errPinnedRoute
	}
	return openPinned(ctx, src, dst)
}

func openPinned(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
	index, err := pinnedIndex(src, dst.Addr())
	if err != nil {
		return nil, err
	}
	const unicastIF = 31
	family := fieldNetwork(src)
	level, value := pinnedSocketOption(src, index)
	dialer := net.Dialer{
		Timeout:   10 * time.Second,
		LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(src, 0)),
		Control: func(network, addr string, raw syscall.RawConn) error {
			if network != family || addr != dst.String() {
				return errPinnedRoute
			}
			var bindErr error
			if err := raw.Control(func(fd uintptr) {
				bindErr = windows.SetsockoptInt(windows.Handle(fd), level, unicastIF, value)
			}); err != nil || bindErr != nil {
				return errPinnedRoute
			}
			return nil
		},
	}
	conn, err := dialer.DialContext(ctx, family, dst.String())
	if err != nil {
		if errors.Is(err, errPinnedRoute) {
			return nil, errPinnedRoute
		}
		if ctx.Err() == nil && (errors.Is(err, windows.WSAENETUNREACH) || errors.Is(err, windows.WSAEHOSTUNREACH) || errors.Is(err, windows.WSAETIMEDOUT) || isConnectTimeout(err)) {
			return nil, sdk.ErrTailnetUnreachable
		}
		return nil, errors.New("pinned Tailnet TCP connection failed")
	}
	local, okLocal := conn.LocalAddr().(*net.TCPAddr)
	remote, okRemote := conn.RemoteAddr().(*net.TCPAddr)
	after, err := pinnedIndex(src, dst.Addr())
	if err != nil || after != index || !okLocal || local.AddrPort().Addr().Unmap() != src ||
		!okRemote || remote.AddrPort().Addr().Unmap() != dst.Addr() || remote.Port != int(dst.Port()) {
		if conn.Close() != nil {
			return nil, errors.Join(errPinnedRoute, errors.New("failed to close unverified connection"))
		}
		return nil, errPinnedRoute
	}
	return conn, nil
}
