package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"tailscale.com/client/local"
)

const hostSocket = "/run/tailscale/tailscaled.sock"

type hostTransport struct {
	inner   http.RoundTripper
	allowed func(*http.Request) bool
}

func localHostRead(r *http.Request) bool {
	u := r.URL
	if r.Method != http.MethodGet || u == nil || u.Scheme != "http" || u.Host != "local-tailscaled.sock" ||
		(r.Host != "" && r.Host != u.Host) || u.User != nil || u.RawPath != "" || u.Opaque != "" || u.Fragment != "" || u.ForceQuery ||
		r.Body != nil && r.Body != http.NoBody {
		return false
	}
	return true
}

func allowedHostRead(r *http.Request) bool {
	if !localHostRead(r) {
		return false
	}
	u := r.URL
	switch u.RequestURI() {
	case "/localapi/v0/prefs", "/localapi/v0/status?peers=false":
		return true
	}
	if u.Path != "/localapi/v0/whois" {
		return false
	}
	ap, err := netip.ParseAddrPort(u.Query().Get("addr"))
	return err == nil && validFieldIP(ap.Addr()) && ap.Port() != 0 && u.RawQuery == "addr="+url.QueryEscape(ap.String())
}

func (t hostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.allowed == nil || !t.allowed(r) {
		return nil, errHost
	}
	resp, err := t.inner.RoundTrip(r)
	if err != nil {
		return nil, errHost
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.Join(errHost, resp.Body.Close())
	}
	return resp, nil
}

// Check both the filesystem entry and the effective owner of the connected
// daemon. No fallback to a TCP LocalAPI, environment override or HTTP proxy.
func trustedHostSocket() bool {
	for _, path := range []string{"/run", "/run/tailscale", hostSocket} {
		var st unix.Stat_t
		if unix.Lstat(path, &st) != nil || st.Uid != 0 {
			return false
		}
		if path == hostSocket {
			return st.Mode&unix.S_IFMT == unix.S_IFSOCK
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0022 != 0 {
			return false
		}
	}
	return false
}

func dialHostAPI(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" || addr != "local-tailscaled.sock:80" || !trustedHostSocket() {
		return nil, errHost
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.DialContext(ctx, "unix", hostSocket)
	if err != nil {
		return nil, errHost
	}
	uc, ok := c.(*net.UnixConn)
	var peer *unix.Ucred
	if ok {
		raw, err := uc.SyscallConn()
		if err == nil {
			var inner error
			if e := raw.Control(func(fd uintptr) { peer, inner = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); e == nil && inner == nil &&
				peer != nil && peer.Uid == 0 && peer.Pid > 1 {
				return c, nil
			}
		}
	}
	return nil, errors.Join(errHost, c.Close())
}

func hostClient(allowed func(*http.Request) bool) *local.Client {
	tr := hostTransport{&http.Transport{DialContext: dialHostAPI, DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10}, allowed}
	return &local.Client{Transport: tr, UseSocketOnly: true, OmitAuth: true}
}

func linuxHost() hostSystem {
	return hostSystem{api: hostClient(allowedHostRead), index: linuxInterface}
}

// A prepared Full can be stopped or awaiting its first login. In that gap
// there is no interface or socket, but automatic enrollment must still use
// the host. A caller can explicitly choose standalone for isolation.
func detectServerMode() (serverMode, error) {
	return detectHostInstallation(os.Lstat, net.Interfaces)
}

func detectHostInstallation(stat func(string) (os.FileInfo, error), interfaces func() ([]net.Interface, error)) (serverMode, error) {
	// Service files and state can outlive a stopped daemon. Match the
	// standard Linux installer's conflict markers without opening state.
	for _, path := range []string{hostSocket, "/opt/observer-full", "/etc/systemd/system/observer-tailscaled.service",
		"/var/lib/observer-tailscaled", "/var/lib/observer-agent-full", "/var/lib/observer-migrate", "/var/lib/tailscale",
		"/etc/default/tailscaled", "/etc/tailscale", "/run/tailscale", "/usr/sbin/tailscaled", "/usr/local/sbin/tailscaled",
		"/usr/lib/systemd/system/tailscaled.service", "/etc/systemd/system/tailscaled.service",
		"/usr/lib/systemd/system/tailscaled.socket", "/etc/systemd/system/tailscaled.socket"} {
		if _, err := stat(path); err == nil {
			return modeHost, nil
		} else if !os.IsNotExist(err) {
			return "", errHost
		}
	}
	devices, err := interfaces()
	if err != nil {
		return "", errHost
	}
	for _, dev := range devices {
		if dev.Name == linuxDevice {
			return modeHost, nil
		}
	}
	return modeStandalone, nil
}

// Both filters are mandatory on Linux. Binding an IP alone can accept packets
// sent through a different interface. Never retry with an unbound listener.
func listenHost(ctx context.Context, ip netip.Addr, index int) (net.Listener, error) {
	if !validFieldIP(ip) || index <= 0 || ctx.Err() != nil {
		return nil, errHostListen
	}
	expected := netip.AddrPortFrom(ip, fieldPort)
	cfg := net.ListenConfig{Control: func(network, addr string, raw syscall.RawConn) error {
		if network != fieldNetwork(ip) || addr != expected.String() {
			return errHostListen
		}
		var bound bool
		err := raw.Control(func(fd uintptr) {
			if unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, linuxDevice) != nil {
				return
			}
			name, e := unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
			idx, e2 := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_BINDTOIFINDEX)
			bound = e == nil && name == linuxDevice && e2 == nil && idx == index
		})
		if err != nil || !bound {
			return errHostListen
		}
		return nil
	}}
	ln, err := cfg.Listen(ctx, fieldNetwork(ip), expected.String())
	if err != nil {
		return nil, errHostListen
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	after, err := linuxInterface(ip)
	if !ok || addr.AddrPort() != expected || err != nil || after != index || ctx.Err() != nil {
		return nil, errors.Join(errHostListen, ln.Close())
	}
	return ln, nil
}
