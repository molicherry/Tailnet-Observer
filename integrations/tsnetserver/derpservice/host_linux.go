//go:build linux && !android

package derpservice

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"tailscale.com/client/local"
	"tailscale.com/types/key"
)

const device = "tailscale0"
const socket = "/run/tailscale/tailscaled.sock"

type readAPI struct{ transport *http.Transport }

func (t readAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	u := r.URL
	if r.Method != "GET" || u == nil || u.Host != "local-tailscaled.sock" || r.Host != "" && r.Host != u.Host || u.Scheme != "http" || u.User != nil || u.RawPath != "" || u.Opaque != "" || u.Fragment != "" || u.ForceQuery || r.Body != nil && r.Body != http.NoBody {
		return nil, errNotMember
	}
	switch u.RequestURI() {
	case "/localapi/v0/prefs", "/localapi/v0/status?peers=false":
	default:
		q := u.Query().Get("addr")
		if u.Path != "/localapi/v0/whois" || u.RawQuery != "addr="+url.QueryEscape(q) {
			return nil, errNotMember
		}
		var k key.NodePublic
		if _, err := netip.ParseAddrPort(q); err != nil && k.UnmarshalText([]byte(q)) != nil {
			return nil, errNotMember
		}
	}
	return t.transport.RoundTrip(r)
}

func dialLocal(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" || addr != "local-tailscaled.sock:80" {
		return nil, errNotMember
	}
	for _, path := range []string{"/run", "/run/tailscale", socket} {
		var st unix.Stat_t
		if unix.Lstat(path, &st) != nil || st.Uid != 0 {
			return nil, errNotMember
		}
		if path == socket {
			if st.Mode&unix.S_IFMT != unix.S_IFSOCK {
				return nil, errNotMember
			}
		} else if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0022 != 0 {
			return nil, errNotMember
		}
	}
	c, e := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
	if e != nil {
		return nil, errNotMember
	}
	raw, e := c.(*net.UnixConn).SyscallConn()
	if e == nil {
		var trusted bool
		e = raw.Control(func(fd uintptr) {
			p, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
			trusted = err == nil && p != nil && p.Uid == 0 && p.Pid > 1
		})
		if e == nil && trusted {
			return c, nil
		}
	}
	return nil, errors.Join(errNotMember, c.Close())
}
func deviceIndex(ip netip.Addr) (int, error) {
	iface, e := net.InterfaceByName(device)
	if e != nil || iface.Index <= 0 || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
		return 0, errNotMember
	}
	a, e := iface.Addrs()
	if e != nil {
		return 0, errNotMember
	}
	for _, item := range a {
		prefix, e := netip.ParsePrefix(item.String())
		if e == nil && prefix.Addr() == ip && prefix.IsSingleIP() {
			return iface.Index, nil
		}
	}
	return 0, errNotMember
}

func bind(iface int) func(string, string, syscall.RawConn) error {
	return func(network, _ string, c syscall.RawConn) error {
		if network != "tcp4" || iface <= 0 {
			return errNotMember
		}
		var ok bool
		err := c.Control(func(fd uintptr) {
			s := int(fd)
			if unix.SetsockoptString(s, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, device) != nil {
				return
			}
			name, e := unix.GetsockoptString(s, unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
			index, e2 := unix.GetsockoptInt(s, unix.SOL_SOCKET, unix.SO_BINDTOIFINDEX)
			ok = e == nil && e2 == nil && name == device && index == iface
		})
		if err != nil || !ok {
			return errNotMember
		}
		return nil
	}
}

// Host never logs in, requests authentication or edits the system daemon.
func Host() *Endpoint {
	tr := &http.Transport{DialContext: dialLocal, DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16384}
	return &Endpoint{
		api:    &local.Client{Transport: readAPI{tr}, OmitAuth: true, UseSocketOnly: true},
		kernel: true, index: deviceIndex,
		listen: func(ctx context.Context, me identity, port uint16) (net.Listener, error) {
			l := net.ListenConfig{Control: bind(me.index)}
			return l.Listen(ctx, "tcp4", netip.AddrPortFrom(me.address, port).String())
		},
		dial: func(ctx context.Context, me identity, dst netip.AddrPort) (net.Conn, error) {
			d := net.Dialer{Control: bind(me.index), Timeout: 5 * time.Second, LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(me.address, 0))}
			return d.DialContext(ctx, "tcp4", dst.String())
		},
	}
}
