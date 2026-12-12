package main

import (
	"context"
	"errors"
	"math/bits"
	"net"
	"net/netip"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"tailscale.com/tsconst"
)

// Require the route selected by Windows to belong to the same official
// Wintun adapter whose source address we bind. Never change system routes.
func pinnedIndex(src, dst netip.Addr) (uint32, error) {
	var index uint32
	if err := windows.GetBestInterfaceEx(&windows.SockaddrInet4{Addr: dst.As4()}, &index); err != nil || index == 0 || index >= 1<<24 {
		return 0, errPinnedRoute
	}
	return index, checkAdapter(index, src)
}

func checkLiveInterface(src netip.Addr) error {
	ifaces, err := net.Interfaces()
	if err != nil || !src.Is4() {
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

func openPinned(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
	index, err := pinnedIndex(src, dst.Addr())
	if err != nil {
		return nil, err
	}
	// Winsock IP_UNICAST_IF requires the IPv4 index in network byte order.
	const ipUnicastIF = 31
	dialer := net.Dialer{
		Timeout:   10 * time.Second,
		LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(src, 0)),
		Control: func(network, addr string, raw syscall.RawConn) error {
			if network != "tcp4" || addr != dst.String() {
				return errPinnedRoute
			}
			var bindErr error
			if err := raw.Control(func(fd uintptr) {
				bindErr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, ipUnicastIF, int(bits.ReverseBytes32(index)))
			}); err != nil || bindErr != nil {
				return errPinnedRoute
			}
			return nil
		},
	}
	conn, err := dialer.DialContext(ctx, "tcp4", dst.String())
	if err != nil {
		if errors.Is(err, errPinnedRoute) {
			return nil, errPinnedRoute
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
