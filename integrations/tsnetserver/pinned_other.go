//go:build !windows && !linux

package main

import (
	"context"
	"net"
	"net/netip"
)

func openPinned(context.Context, netip.Addr, netip.AddrPort) (net.Conn, error) {
	return nil, errPinnedRoute
}

func checkLiveInterface(netip.Addr) error { return errPinnedRoute }
