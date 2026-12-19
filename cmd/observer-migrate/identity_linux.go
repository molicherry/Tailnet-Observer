//go:build linux && amd64

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"golang.org/x/sys/unix"
)

var errLocal = errors.New("the expected local daemon or its read-only API is unavailable")

func verifyProcess(u unit, patched bool, port string) error {
	path := oldBinary
	if patched {
		path = fullBinary
	}
	dir := "/proc/" + strconv.Itoa(u.pid)
	target, err := os.Stat(path)
	if err != nil || !trusted(target, false) {
		return errLocal
	}
	running, err := os.Stat(dir + "/exe")
	if err != nil || !os.SameFile(target, running) {
		return errLocal
	}
	args, err := os.ReadFile(dir + "/cmdline")
	defer clear(args)
	if err != nil || !bytes.Equal(args, expectedArgs(patched, port)) {
		return errCustom
	}
	return nil
}

func daemonSocket(ctx context.Context, pid int) (net.Conn, error) {
	if safeDir("/run/tailscale", false) != nil {
		return nil, errLocal
	}
	return connectLocal(ctx, socketPath, pid)
}

func connectLocal(ctx context.Context, path string, pid int) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, errLocal
	}
	raw, err := conn.(*net.UnixConn).SyscallConn()
	var peer *unix.Ucred
	if err == nil {
		var credErr error
		err = raw.Control(func(fd uintptr) {
			peer, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		})
		if credErr != nil {
			peer = nil
		}
	}
	if err != nil || peer == nil || peer.Uid != 0 || int(peer.Pid) != pid {
		if conn.Close() != nil {
			return nil, errLocal
		}
		return nil, errIdentity
	}
	return conn, nil
}

// RoundTrip never follows a redirect. The dial target is always the verified
// systemd process over the one fixed Unix socket. No environment proxies.
func readLocal(ctx context.Context, rt http.RoundTripper, path string, target any) error {
	switch path {
	case "status?peers=false", "prefs", "observer/full":
	default:
		return errLocal
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/"+path, nil)
	if err != nil {
		return errLocal
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		return errLocal
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, protocol.MaxUncompressedBatchBytes+1))
	defer clear(data)
	if resp.Body.Close() != nil || err != nil || resp.StatusCode != http.StatusOK ||
		len(data) > protocol.MaxUncompressedBatchBytes || ctx.Err() != nil || json.Unmarshal(data, target) != nil {
		return errLocal
	}
	return nil
}

func observe(parent context.Context, u unit, patched bool, port string) (identity, string, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if err := verifyProcess(u, patched, port); err != nil {
		return identity{}, "", err
	}
	rt := &http.Transport{
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return daemonSocket(ctx, u.pid) },
	}
	defer rt.CloseIdleConnections()
	var st localStatus
	if err := readLocal(ctx, rt, "status?peers=false", &st); err != nil {
		return identity{}, "", err
	}
	if patched && st.Version != fullVersion || !patched && !nativeVersion(st.Version) {
		return identity{}, "", errVersion
	}
	if patched {
		switch st.BackendState {
		case "NoState", "Starting", "NeedsLogin", "NeedsMachineAuth":
			return identity{}, "", errPending
		}
	}
	var prefs preferences
	if err := readLocal(ctx, rt, "prefs", &prefs); err != nil {
		return identity{}, "", err
	}
	iface, err := net.InterfaceByName("tailscale0")
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return identity{}, "", errIdentity
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return identity{}, "", errIdentity
	}
	var kernel []netip.Addr
	for _, addr := range addrs {
		if ip, err := netip.ParsePrefix(addr.String()); err == nil {
			kernel = append(kernel, ip.Addr())
		}
	}
	id, err := identify(st, prefs, kernel, time.Now())
	if err != nil {
		return identity{}, "", err
	}
	if patched {
		var frame full.Frame
		if readLocal(ctx, rt, "observer/full", &frame) != nil || !frame.Valid(st.Self.ID) {
			return identity{}, "", errIdentity
		}
	}
	var after localStatus
	if readLocal(ctx, rt, "status?peers=false", &after) != nil || st.Version != after.Version {
		return identity{}, "", errIdentity
	}
	check, err := identify(after, prefs, kernel, time.Now())
	if err != nil || id != check || ctx.Err() != nil {
		return identity{}, "", errIdentity
	}
	return id, st.Version, nil
}
