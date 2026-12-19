package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	kitrelease "github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/tailscale/go-winio"
	"golang.org/x/sys/windows"
)

const localWindowsPipe = `\\.\pipe\ProtectedPrefix\Administrators\Tailscale\tailscaled`

func windowsTransport(u winUnit) *http.Transport {
	return &http.Transport{
		DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !u.running || !u.valid() || network != "tcp" || addr != "local-tailscaled.sock:80" {
				return nil, errLocal
			}
			// Match the pinned upstream identification level, then bind the
			// accepted handle to the service before emitting any HTTP bytes.
			conn, err := winio.DialPipeAccessImpLevel(ctx, localWindowsPipe, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
			if err != nil {
				return nil, errLocal
			}
			handle, ok := conn.(interface{ Fd() uintptr })
			if !ok || !u.owner.OwnsPipe(ctx, windows.Handle(handle.Fd())) {
				return nil, errors.Join(errLocal, conn.Close())
			}
			return conn, nil
		},
	}
}

func windowsIPs() ([]netip.Addr, error) {
	nic, err := net.InterfaceByName("Tailscale")
	if err != nil || nic.Flags&net.FlagUp == 0 {
		return nil, errIdentity
	}
	addrs, err := nic.Addrs()
	if err != nil {
		return nil, errIdentity
	}
	var ips []netip.Addr
	for _, addr := range addrs {
		if prefix, e := netip.ParsePrefix(addr.String()); e == nil {
			ips = append(ips, prefix.Addr())
		}
	}
	return ips, nil
}

func observeWindows(ctx context.Context, rt http.RoundTripper, trial bool, addresses func() ([]netip.Addr, error)) (identity, string, error) {
	var st localStatus
	if err := readLocal(ctx, rt, "status?peers=false", &st); err != nil {
		return identity{}, "", err
	}
	version := st.Version
	if trial {
		if version != kitrelease.WindowsCoreLong {
			return identity{}, "", errVersion
		}
	} else {
		if !nativeVersion(version) {
			return identity{}, "", errVersion
		}
		version, _, _ = strings.Cut(version, "-")
	}
	switch st.BackendState {
	case "NoState", "Starting", "NeedsLogin", "NeedsMachineAuth":
		return identity{}, "", errPending
	}
	var p preferences
	if err := readLocal(ctx, rt, "prefs", &p); err != nil {
		return identity{}, "", err
	}
	if p.RunSSH {
		return identity{}, "", errCustom
	}
	kernel, err := addresses()
	if err != nil {
		return identity{}, "", errIdentity
	}
	id, err := identify(st, p, kernel, time.Now())
	if err != nil {
		return identity{}, "", err
	}
	if trial {
		var f full.Frame
		if readLocal(ctx, rt, "observer/full", &f) != nil || !f.Valid(st.Self.ID) {
			return identity{}, "", errIdentity
		}
	}
	var last localStatus
	var prefs preferences
	if readLocal(ctx, rt, "status?peers=false", &last) != nil || last.Version != st.Version ||
		readLocal(ctx, rt, "prefs", &prefs) != nil || prefs.ForceDaemon != p.ForceDaemon {
		return identity{}, "", errIdentity
	}
	ips, err := addresses()
	if err != nil {
		return identity{}, "", errIdentity
	}
	check, err := identify(last, prefs, ips, time.Now())
	if err != nil || check != id || ctx.Err() != nil {
		return identity{}, "", errIdentity
	}
	id.Policy.Unattended = p.ForceDaemon
	return id, version, nil
}

func (h nativeWindows) observe(ctx context.Context, u winUnit) (identity, string, error) {
	if !u.running || !u.valid() {
		return identity{}, "", errNative
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	rt := windowsTransport(u)
	defer rt.CloseIdleConnections()
	retry := time.NewTicker(300 * time.Millisecond)
	defer retry.Stop()
	for {
		id, v, err := observeWindows(ctx, rt, u.full, windowsIPs)
		// After restoring the original, allow its verified child a bounded
		// start-up interval. A trial's login remains an explicit pending state.
		if err == nil || !errors.Is(err, errLocal) && (u.full || !errors.Is(err, errPending)) {
			return id, v, err
		}
		select {
		case <-ctx.Done():
			return identity{}, "", errIdentity
		case <-retry.C:
			if current, e := h.unit(ctx); e != nil || current != u {
				return identity{}, "", errNative
			}
		}
	}
}
