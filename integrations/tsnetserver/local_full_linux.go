//go:build observer_web

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"golang.org/x/sys/unix"
)

const offerDir = "/run/observer-full-install"

var errLocalInstall = errors.New("cannot confirm local Full preparation")

type linuxFullInstaller struct{}

func localState(s string) server.LocalFullStatus { return server.LocalFullStatus{State: s} }

// A private directory or an incomplete installation is a reason to stop,
// never permission to treat the host as empty. No VPN state file is opened.
func (linuxFullInstaller) Inspect(ctx context.Context) server.LocalFullStatus {
	if runtime.GOARCH != "amd64" || !serviceAccount() || os.Getpid() == 1 || !rootPath("/run/systemd/system", unix.S_IFDIR) {
		return localState("unsupported")
	}
	if ctx.Err() != nil || !rootPath("/run", unix.S_IFDIR) {
		return localState("review")
	}
	offer := stagedFull(offerDir, uint32(os.Getegid()), time.Now())
	if offer.State == "installing" || offer.State == "review" {
		return offer
	}
	if _, err := os.Lstat("/opt/observer-full"); err == nil {
		// Both public launchers are published last by setup.sh. Merely
		// finding the units is insufficient after an interrupted install.
		cli, cliErr := os.Readlink("/usr/local/bin/tailnet-observer")
		gui, guiErr := os.Readlink("/usr/local/share/applications/tailnet-observer.desktop")
		if rootPath("/opt", unix.S_IFDIR) && rootPath("/opt/observer-full", unix.S_IFDIR) &&
			rootPath("/opt/observer-full/bin", unix.S_IFDIR) && rootPath("/opt/observer-full/bin/tailscaled", unix.S_IFREG) &&
			rootPath("/opt/observer-full/bin/tailscale", unix.S_IFREG) && rootPath("/opt/observer-full/bin/observer-agent-full", unix.S_IFREG) &&
			cliErr == nil && cli == "/opt/observer-full/bin/tailnet-observer" && rootPath(cli, unix.S_IFREG) &&
			guiErr == nil && gui == "/opt/observer-full/tailnet-observer.desktop" && rootPath(gui, unix.S_IFREG) &&
			rootPath("/etc/systemd/system/observer-tailscaled.service", unix.S_IFREG) &&
			rootPath("/etc/systemd/system/observer-agent-full.service", unix.S_IFREG) {
			return localState("installed")
		}
		return localState("review")
	} else if !os.IsNotExist(err) || offer.State == "installed" {
		return localState("review")
	}
	m, err := detectServerMode()
	if err != nil || ctx.Err() != nil {
		return localState("review")
	}
	if m == modeHost {
		return localState("existing")
	}
	return offer
}

func rootPath(path string, kind uint32) bool {
	var st unix.Stat_t
	return unix.Lstat(path, &st) == nil && st.Uid == 0 && st.Mode&unix.S_IFMT == kind && st.Mode&0022 == 0
}

// The unit and all status markers live in a root-owned directory on /run.
// Only the one-time public offer identifier is readable by the service group.
func stagedFull(dir string, group uint32, now time.Time) server.LocalFullStatus {
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); errors.Is(err, unix.ENOENT) {
		return localState("unarmed")
	} else if err != nil || st.Uid != 0 || st.Gid != group || st.Mode != unix.S_IFDIR|0750 {
		return localState("review")
	}
	for _, name := range []string{"failed", "done", "claimed"} {
		err := unix.Lstat(dir+"/"+name, &st)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err == nil && st.Uid == 0 && st.Mode == unix.S_IFDIR|0700 {
			if name == "done" {
				return localState("installed")
			}
			age := now.Sub(time.Unix(int64(st.Mtim.Sec), int64(st.Mtim.Nsec)))
			if name == "claimed" && age >= 0 && age < 125*time.Second {
				return localState("installing")
			}
		}
		return localState("review")
	}
	if unix.Lstat(dir+"/request.sock", &st) != nil || st.Uid != 0 || st.Gid != group || st.Mode != unix.S_IFSOCK|0660 {
		return localState("review")
	}
	f, err := os.OpenFile(dir+"/offer", os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return localState("review")
	}
	var b [32]byte
	valid := unix.Fstat(int(f.Fd()), &st) == nil && st.Uid == 0 && st.Gid == group && st.Mode == unix.S_IFREG|0640 && st.Nlink == 1 && st.Size == int64(len(b))
	if valid {
		_, err = io.ReadFull(f, b[:])
	}
	if f.Close() != nil || !valid || err != nil {
		return localState("review")
	}
	return server.LocalFullStatus{State: "ready", Offer: string(b[:])}
}

func (i linuxFullInstaller) Prepare(ctx context.Context, offer string) (err error) {
	if v := i.Inspect(ctx); v.State != "ready" || len(offer) != 32 || v.Offer != offer {
		return errLocalInstall
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", offerDir+"/request.sock")
	if err != nil {
		return errLocalInstall
	}
	closeConn := sync.OnceValue(c.Close)
	defer func() { err = errors.Join(err, closeConn()) }()
	conn, ok := c.(*net.UnixConn)
	if !ok {
		return errLocalInstall
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return errLocalInstall
	}
	// The listening socket belongs to the system manager, never a daemon
	// running as the service account or an arbitrary peer.
	var peer *unix.Ucred
	var inner error
	if raw.Control(func(fd uintptr) {
		peer, inner = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}) != nil || inner != nil || peer == nil || peer.Uid != 0 || peer.Pid != 1 {
		return errLocalInstall
	}
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil || ctx.Err() != nil {
		return errLocalInstall
	}
	stop := context.AfterFunc(ctx, func() { closeConn() })
	defer stop()
	if n, err := conn.Write([]byte(offer)); err != nil || n != len(offer) || conn.CloseWrite() != nil {
		return errLocalInstall
	}
	var reply [9]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil || string(reply[:]) != "accepted\n" {
		return errLocalInstall
	}
	return nil
}
