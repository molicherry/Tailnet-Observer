//go:build linux && integration && observer_web

package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// runBridge belongs exclusively to the synthetic field check. No production
// state is mounted. The trusted router must first select the exact connector
// address using its socket peer, independently of any forwarded headers.
func runBridge(ctx context.Context, args []string) error {
	if len(args) != 5 && len(args) != 6 {
		return errCheck
	}
	d, err := endpoints(append(args[:4:4], "both"))
	if err != nil {
		return err
	}
	origin, inside := d.Web.Listen.Addr(), d.Web.Connector
	router, err := netip.ParseAddr(args[4])
	if err != nil || !router.Is4() || !router.IsPrivate() || !origin.Is4() || !origin.IsPrivate() ||
		!netip.PrefixFrom(origin, 29).Contains(inside) || netip.PrefixFrom(origin, 29).Contains(router) || inside == origin {
		return errCheck
	}
	// On an attachable Swarm overlay Docker may also add docker_gwbridge.
	// Require a supervisor-verified, disjoint prefix for that NIC. Never
	// listen, accept a proxy or select an upstream on the gateway interface.
	var gateway netip.Prefix
	if len(args) == 6 {
		gateway, err = netip.ParsePrefix(args[5])
		if err != nil || !gateway.Addr().Is4() || !gateway.Addr().IsPrivate() ||
			gateway.Bits() < 16 || gateway != gateway.Masked() ||
			gateway.Overlaps(netip.PrefixFrom(origin, 29)) || gateway.Contains(router) {
			return errCheck
		}
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return errCheck
	}
	var outside netip.Addr
	var nic string
	var isolated, egress string
	for _, n := range interfaces {
		if n.Flags&net.FlagUp == 0 || n.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := n.Addrs()
		if err != nil {
			return errCheck
		}
		for _, addr := range addresses {
			p, err := netip.ParsePrefix(addr.String())
			if err != nil || !p.Addr().Is4() {
				continue
			}
			switch {
			case p.Bits() == 29 && p.Addr() == inside && p.Contains(origin) && isolated == "":
				isolated = n.Name
			case p.Contains(router) && p.Addr() != router && p.Addr().IsPrivate() && !outside.IsValid() &&
				!p.Overlaps(netip.PrefixFrom(origin, 29)) && !p.Overlaps(gateway):
				outside, nic = p.Addr(), n.Name
			case gateway.IsValid() && p.Masked() == gateway && egress == "":
				egress = n.Name
			default:
				return errCheck
			}
		}
	}
	if isolated == "" || !outside.IsValid() || isolated == nic || gateway.IsValid() != (egress != "") ||
		egress == nic || egress == isolated {
		return errCheck
	}
	pins := net.ListenConfig{Control: bindTo(nic)}
	ln, err := pins.Listen(ctx, "tcp4", netip.AddrPortFrom(outside, 19080).String())
	if err != nil {
		return errCheck
	}
	dial := &net.Dialer{Timeout: 3 * time.Second, LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(inside, 0)), Control: bindTo(isolated)}
	transport := &http.Transport{DialContext: dial.DialContext, DisableCompression: true, MaxConnsPerHost: 4, ResponseHeaderTimeout: 8 * time.Second}
	defer transport.CloseIdleConnections()
	discard := log.New(io.Discard, "", 0)
	proxy := &httputil.ReverseProxy{Transport: transport, ErrorLog: discard, Rewrite: func(p *httputil.ProxyRequest) {
		dst := d.Web.Listen
		if p.In.Host == d.Telemetry.Host {
			dst = d.Telemetry.Listen
		}
		p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = "http", dst.String(), p.In.Host
		p.Out.Header = make(http.Header)
		for _, k := range []string{"Content-Type", "Content-Encoding", "X-CSRF-Token", "X-Observer-Web", "Origin", "Cookie", "Authorization"} {
			for _, v := range p.In.Header.Values(k) {
				p.Out.Header.Add(k, v)
			}
		}
		p.Out.Header.Set("X-Forwarded-Proto", "https")
	}}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		src, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || src.Addr() != router || r.URL.RawPath != "" || r.RequestURI != r.URL.Path || r.URL.IsAbs() ||
			len(r.Header.Values("X-Forwarded-Proto")) != 1 || r.Header.Get("X-Forwarded-Proto") != "https" ||
			len(r.Header.Values("Upgrade")) > 0 || r.ContentLength > 1<<20 {
			http.Error(w, "denied", 403)
			return
		}
		if r.Host == d.Web.Host {
			switch r.Method + " " + r.URL.Path {
			case "GET /", "GET /observer.svg", "GET /licenses.txt", "GET /notices.txt", "GET " + webPath + "session", "POST " + webPath + "login", "POST " + webPath + "logout", "GET " + webPath + "snapshot":
			default:
				if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/assets/") {
					http.NotFound(w, r)
					return
				}
			}
		} else if r.Host != d.Telemetry.Host || r.Method != http.MethodPost || r.URL.Path != batchPath {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		proxy.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: h, ErrorLog: discard, ReadTimeout: 12 * time.Second, ReadHeaderTimeout: 4 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 16 << 10, DisableGeneralOptionsHandler: true, BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		if err := srv.Close(); err != nil {
			return errCheck
		}
		if !errors.Is(<-done, http.ErrServerClosed) {
			return errCheck
		}
		return nil
	case <-done:
		return errCheck
	}
}

func bindTo(nic string) func(string, string, syscall.RawConn) error {
	return func(_, _ string, raw syscall.RawConn) error {
		var problem error
		if err := raw.Control(func(fd uintptr) { problem = unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, nic) }); err != nil {
			return err
		}
		return problem
	}
}
