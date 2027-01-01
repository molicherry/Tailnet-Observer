package guardtcp

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func deviceIndex(src netip.Addr) (int, error) {
	dev, err := net.InterfaceByName(device)
	const required = net.FlagUp | net.FlagPointToPoint
	if err != nil || dev.Index <= 0 || dev.Flags&required != required {
		return 0, ErrRefused
	}
	addrs, err := dev.Addrs()
	if err != nil {
		return 0, ErrRefused
	}
	for _, a := range addrs {
		p, e := netip.ParsePrefix(a.String())
		if e == nil && p.Addr() == src && p.IsSingleIP() {
			return dev.Index, nil
		}
	}
	return 0, ErrRefused
}

func bound(raw syscall.RawConn, set bool) error {
	var ok bool
	err := raw.Control(func(fd uintptr) {
		if set && unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, device) != nil {
			return
		}
		name, e := unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
		ok = e == nil && name == device
	})
	if err != nil || !ok {
		return ErrRefused
	}
	return nil
}

// Check both in the opener and independently in the receiving child.
// A named interface alone is insufficient if it disappeared during dial.
func (r route) check(c *net.TCPConn, before int) error {
	local, lok := c.LocalAddr().(*net.TCPAddr)
	peer, pok := c.RemoteAddr().(*net.TCPAddr)
	if !r.valid() || !lok || !pok || local.AddrPort().Addr() != r.src || local.Port == 0 || peer.AddrPort() != r.dst {
		return ErrRefused
	}
	raw, err := c.SyscallConn()
	if err != nil || bound(raw, false) != nil {
		return ErrRefused
	}
	after, err := deviceIndex(r.src)
	if err != nil || before != after {
		return ErrRefused
	}
	return nil
}

func dial(ctx context.Context, r route) (*net.TCPConn, error) {
	if !r.valid() || ctx.Err() != nil {
		return nil, ErrRefused
	}
	index, err := deviceIndex(r.src)
	if err != nil {
		return nil, ErrRefused
	}
	family := "tcp4"
	if r.src.Is6() {
		family = "tcp6"
	}
	d := net.Dialer{
		LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(r.src, 0)),
		Timeout:   10 * time.Second,
		Control: func(network, address string, raw syscall.RawConn) error {
			if network != family || address != r.dst.String() {
				return ErrRefused
			}
			return bound(raw, true)
		},
	}
	c, err := d.DialContext(ctx, family, r.dst.String())
	if err != nil {
		var op *net.OpError
		if ctx.Err() == nil && (errors.Is(err, unix.ENETUNREACH) || errors.Is(err, unix.EHOSTUNREACH) ||
			errors.Is(err, unix.ETIMEDOUT) || errors.As(err, &op) && op.Op == "dial" && op.Timeout()) {
			return nil, ErrUnreachable
		}
		return nil, ErrRefused
	}
	tcp, ok := c.(*net.TCPConn)
	if !ok || ctx.Err() != nil || r.check(tcp, index) != nil {
		return nil, errors.Join(ErrRefused, c.Close())
	}
	return tcp, nil
}
