// Package guardtcp provides the fixed-purpose socket handoff for a
// supervised BusyBox Full writer. It never handles HTTP or credentials.
package guardtcp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/netip"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	Port       = 8080
	device     = "tailscale0"
	requestLen = 33
)

var (
	ErrRefused     = errors.New("cannot verify the private collector connection")
	ErrUnreachable = errors.New("private collector endpoint unreachable")
)

type route struct {
	src netip.Addr
	dst netip.AddrPort
}

func (r route) valid() bool {
	d := r.dst.Addr()
	return r.dst.Port() == Port && r.src != d && r.src.BitLen() == d.BitLen() &&
		protocol.IsTailnetIP(r.src) && protocol.IsTailnetIP(d) &&
		!r.src.Is4In6() && !d.Is4In6() && r.src.Zone() == "" && d.Zone() == ""
}

// Both endpoints are fixed at the attended join. No port, interface,
// hostname, protocol, token or arbitrary command can travel in a request.
func (r route) request() [requestLen]byte {
	var b [requestLen]byte
	b[0] = 1
	a, d := r.src.As16(), r.dst.Addr().As16()
	copy(b[1:17], a[:])
	copy(b[17:], d[:])
	return b
}

func Pin(src, dst netip.Addr) (string, error) {
	r := route{src, netip.AddrPortFrom(dst, Port)}
	if !r.valid() {
		return "", ErrRefused
	}
	b := r.request()
	sum := sha256.Sum256(b[:])
	return hex.EncodeToString(sum[:]), nil
}

func accept(b []byte, pin string) (route, error) {
	if len(b) != requestLen || b[0] != 1 {
		return route{}, ErrRefused
	}
	src := netip.AddrFrom16([16]byte(b[1:17])).Unmap()
	dst := netip.AddrFrom16([16]byte(b[17:])).Unmap()
	expected, err := Pin(src, dst)
	if err != nil || expected != pin {
		return route{}, ErrRefused
	}
	return route{src, netip.AddrPortFrom(dst, Port)}, nil
}
