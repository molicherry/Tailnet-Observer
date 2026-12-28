//go:build linux && !android

package relayprobe

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// The same local veto applies to one-shot relay checks and Linux Full focus
// echoes. Even an unreadable file (or a broken symlink) disables the probe.
const DisableFile = "/etc/tailnet-observer.no-probes"

func Allowed() bool {
	_, e := os.Lstat(DisableFile)
	return errors.Is(e, os.ErrNotExist)
}

// Authorize passes one plan on an unnamed packet socket created by the local
// administrator. No file, address, credential or command token is persisted.
// The other end is never inherited. Its lifetime bounds the worker's grant.
func Authorize(ctx context.Context, plan Plan, execute func(*os.File) error) (err error) {
	if os.Getuid() != 0 || os.Geteuid() != 0 || ctx.Err() != nil || !Allowed() || (!plan.Valid() && !plan.ValidCheck()) || execute == nil {
		return errProtocol
	}
	raw, e := json.Marshal(plan)
	if e != nil || len(raw) > 2048 {
		return errProtocol
	}
	s, e := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if e != nil {
		return errProtocol
	}
	child := os.NewFile(uintptr(s[1]), "one-shot-relay-grant")
	defer func() { err = errors.Join(err, child.Close(), unix.Close(s[0])) }()
	if unix.SetsockoptInt(s[1], unix.SOL_SOCKET, unix.SO_PASSCRED, 1) != nil ||
		unix.Send(s[0], raw, unix.MSG_NOSIGNAL|unix.MSG_DONTWAIT) != nil || ctx.Err() != nil {
		return errProtocol
	}
	// Shutting down the parent socket also cancels a worker whose runuser
	// process has already exited. Join the callback before the fd is reused.
	done := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { done <- unix.Shutdown(s[0], unix.SHUT_RDWR) })
	defer func() {
		if !stop() {
			err = errors.Join(err, <-done)
		}
	}()
	return execute(child)
}

// Receive accepts exactly one request from the root process, never from a
// pipe, a terminal, a request file, an environment variable or network RPC.
func Receive(ctx context.Context) (Plan, Permit, bool) {
	if ctx.Err() != nil || os.Geteuid() != os.Getuid() || os.Getuid() == 0 || os.Getuid() == 65534 {
		return Plan{}, nil, false
	}
	return receive(int(os.Stdin.Fd()))
}

func receive(fd int) (Plan, Permit, bool) {
	cred, e := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if e != nil || cred == nil || cred.Pid <= 1 || cred.Uid != 0 {
		return Plan{}, nil, false
	}
	return readPacket(fd, cred)
}

// SO_PEERCRED authenticates the socket creator. SCM_CREDENTIALS must also
// identify that same process as the writer of this particular grant.
func readPacket(fd int, creator *unix.Ucred) (Plan, Permit, bool) {
	k, e := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if e != nil || k != unix.SOCK_SEQPACKET {
		return Plan{}, nil, false
	}
	// x/sys renders a zero-length Unix path as "@" on Linux.
	addr, e := unix.Getpeername(fd)
	if a, ok := addr.(*unix.SockaddrUnix); e != nil || !ok || (a.Name != "" && a.Name != "@") {
		return Plan{}, nil, false
	}
	var raw [2049]byte
	oob := make([]byte, unix.CmsgSpace(unix.SizeofUcred))
	n, control, flags, _, e := unix.Recvmsg(fd, raw[:], oob, unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
	if e != nil || n < 1 || n > 2048 || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
		return Plan{}, nil, false
	}
	messages, e := unix.ParseSocketControlMessage(oob[:control])
	if e != nil || len(messages) != 1 {
		return Plan{}, nil, false
	}
	sender, e := unix.ParseUnixCredentials(&messages[0])
	if e != nil || sender == nil || creator == nil || *sender != *creator {
		return Plan{}, nil, false
	}
	plan, ok := ParsePlan(raw[:n])
	if !ok {
		return Plan{}, nil, false
	}
	permit := func(ctx context.Context) bool {
		if ctx.Err() != nil || !Allowed() {
			return false
		}
		var poll = [1]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN | unix.POLLRDHUP}}
		events, e := unix.Poll(poll[:], 0)
		return e == nil && events == 0
	}
	return plan, permit, true
}
