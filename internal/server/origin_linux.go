//go:build linux

package server

import (
	"context"
	"net"
	"net/netip"
	"syscall"

	"golang.org/x/sys/unix"
)

func listenOrigin(ctx context.Context, e OriginEndpoint) (net.Listener, error) {
	nic, err := net.InterfaceByName(e.Interface)
	if err != nil || nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagLoopback != 0 {
		return nil, ErrOrigin
	}
	addresses, err := nic.Addrs()
	if err != nil {
		return nil, ErrOrigin
	}
	var found bool
	for _, addr := range addresses {
		p, err := netip.ParsePrefix(addr.String())
		if err != nil || !p.Addr().Is4() {
			continue
		}
		if found || p.Bits() != 29 || p.Addr() != e.Listen.Addr() || !p.Contains(e.Connector) {
			return nil, ErrOrigin
		}
		found = true
	}
	if !found {
		return nil, ErrOrigin
	}
	cfg := net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		var setErr error
		if err := raw.Control(func(fd uintptr) {
			setErr = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, e.Interface)
		}); err != nil {
			return err
		}
		return setErr
	}}
	return cfg.Listen(ctx, "tcp4", e.Listen.String())
}
