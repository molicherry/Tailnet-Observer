//go:build linux && (amd64 || arm64)

package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"golang.org/x/sys/unix"
)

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

func observe(parent context.Context, u unit, patched bool, port string, preserve bool) (identity, string, error) {
	return observeRelease(parent, u, patched, port, preserve, fullVersion)
}

func observeRelease(parent context.Context, u unit, patched bool, port string, preserve bool, want string) (identity, string, error) {
	return observeProcess(parent, u.pid, patched, preserve, want, func() error { return verifyProcess(u, patched, port) })
}

// Both service managers pin the actual process on each side of the two
// LocalAPI reads. Process ownership and argv have platform-specific rules.
func observeProcess(parent context.Context, pid int, patched, preserve bool, want string, verify func() error) (identity, string, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if err := verify(); err != nil {
		return identity{}, "", err
	}
	rt := &http.Transport{
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return daemonSocket(ctx, pid) },
	}
	defer rt.CloseIdleConnections()
	var st localStatus
	if err := readLocal(ctx, rt, "status?peers=false", &st); err != nil {
		return identity{}, "", err
	}
	if patched && (st.Version != want || want != fullVersion && want != legacyFullVersion) || !patched && !nativeVersion(st.Version) {
		return identity{}, "", errVersion
	}
	if preserve && !patched && !sameLinuxRelease(st.Version) && !currentLinuxRelease(st.Version) {
		return identity{}, "", errPreserve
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
		if readLocal(ctx, rt, "observer/full", &frame) != nil || !frame.Valid(st.Self.ID) || (want == fullVersion) != (frame.LinuxProfile != "") {
			return identity{}, "", errIdentity
		}
	}
	var after localStatus
	if readLocal(ctx, rt, "status?peers=false", &after) != nil || st.Version != after.Version {
		return identity{}, "", errIdentity
	}
	var again preferences
	if readLocal(ctx, rt, "prefs", &again) != nil {
		return identity{}, "", errIdentity
	}
	check, err := identify(after, again, kernel, time.Now())
	if err != nil || id != check || ctx.Err() != nil || verify() != nil {
		return identity{}, "", errIdentity
	}
	if preserve {
		id.Device = deviceDigest(st)
		id.Addresses, err = addressSet(st.TailscaleIPs)
		last, e := addressSet(after.TailscaleIPs)
		if id.Device == "" || id.Device != deviceDigest(after) || err != nil || e != nil || id.Addresses != last {
			return identity{}, "", errIdentity
		}
	}
	return id, st.Version, nil
}
