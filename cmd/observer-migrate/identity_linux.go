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
	probe := linuxProbe{patched: patched, preserve: preserve, want: want}
	return probe.observe(parent, u.pid, func() error { return verifyProcess(u, patched, port) })
}

// Only the appliance operator supplies BusyBox installation evidence. Never
// widen the systemd release policy based on a stock LocalAPI version string.
type linuxProbe struct {
	patched, preserve bool
	want              string
	busyBox           *baseline
}

func (p linuxProbe) checkRelease(st localStatus) error {
	if p.patched {
		if st.Version != p.want || p.want != fullVersion && (p.busyBox != nil || p.want != legacyFullVersion) {
			return errVersion
		}
		switch st.BackendState {
		case "NeedsLogin", "NeedsMachineAuth":
			if p.busyBox != nil && p.preserve {
				return errIdentity
			}
			return errPending
		case "NoState", "Starting":
			return errPending
		}
		return nil
	}
	if !nativeVersion(st.Version) {
		return errVersion
	}
	if p.busyBox != nil {
		b := *p.busyBox
		if b.Version != "" && b.Version != st.Version {
			return errVersion
		}
		b.Version = st.Version
		if !b.bbSupports(p.preserve) {
			if p.preserve {
				return errPreserve
			}
			return errVersion
		}
	} else if p.preserve && !sameLinuxRelease(st.Version) && !currentLinuxRelease(st.Version) {
		return errPreserve
	}
	return nil
}

// Both service managers pin the actual process on each side of the two
// LocalAPI reads. Process ownership and argv have platform-specific rules.
func (p linuxProbe) observe(parent context.Context, pid int, verify func() error) (identity, string, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	rt := &http.Transport{
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return daemonSocket(ctx, pid) },
	}
	defer rt.CloseIdleConnections()
	return p.read(ctx, rt, verify, linuxAddresses)
}

func linuxAddresses() ([]netip.Addr, error) {
	iface, err := net.InterfaceByName("tailscale0")
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return nil, errIdentity
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return nil, errIdentity
	}
	var kernel []netip.Addr
	for _, addr := range addrs {
		if ip, err := netip.ParsePrefix(addr.String()); err == nil {
			kernel = append(kernel, ip.Addr())
		}
	}
	return kernel, nil
}

func (p linuxProbe) read(ctx context.Context, rt http.RoundTripper, verify func() error, addresses func() ([]netip.Addr, error)) (identity, string, error) {
	if err := verify(); err != nil {
		return identity{}, "", err
	}
	var st localStatus
	if err := readLocal(ctx, rt, "status?peers=false", &st); err != nil {
		return identity{}, "", err
	}
	if err := p.checkRelease(st); err != nil {
		return identity{}, "", err
	}
	var prefs preferences
	if err := readLocal(ctx, rt, "prefs", &prefs); err != nil {
		return identity{}, "", err
	}
	kernel, err := addresses()
	if err != nil {
		return identity{}, "", errIdentity
	}
	id, err := identify(st, prefs, kernel, time.Now())
	if err != nil {
		return identity{}, "", err
	}
	if p.patched {
		var frame full.Frame
		if readLocal(ctx, rt, "observer/full", &frame) != nil || !frame.Valid(st.Self.ID) || (p.want == fullVersion) != (frame.LinuxProfile != "") {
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
	if p.preserve {
		id.Device = deviceDigest(st)
		id.Addresses, err = addressSet(st.TailscaleIPs)
		last, e := addressSet(after.TailscaleIPs)
		if id.Device == "" || id.Device != deviceDigest(after) || err != nil || e != nil || id.Addresses != last {
			return identity{}, "", errIdentity
		}
	}
	return id, st.Version, nil
}
