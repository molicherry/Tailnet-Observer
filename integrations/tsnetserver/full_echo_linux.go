package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"golang.org/x/sys/unix"
)

// Use a kernel datagram ping socket, never a raw socket or an external
// program. When ping_group_range excludes this UID, report unavailable.
func sendPinnedEcho(ctx context.Context, p echoPair) (rtt time.Duration, err error) {
	if !p.src.Is4() || !p.dst.Is4() || !validFieldIP(p.dst) || p.src == p.dst {
		return 0, errPinnedRoute
	}
	index, err := linuxInterface(p.src)
	if err != nil {
		return 0, errPinnedRoute
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.IPPROTO_ICMP)
	if err != nil {
		return 0, errPinnedRoute
	}
	defer func() {
		if unix.Close(fd) != nil {
			rtt, err = 0, errPinnedRoute
		}
	}()
	if unix.SetsockoptString(fd, unix.SOL_SOCKET, unix.SO_BINDTODEVICE, linuxDevice) != nil ||
		unix.Bind(fd, &unix.SockaddrInet4{Addr: p.src.As4()}) != nil {
		return 0, errPinnedRoute
	}
	name, err := unix.GetsockoptString(fd, unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
	if err != nil || name != linuxDevice {
		return 0, errPinnedRoute
	}
	// The kernel assigns the ping identifier and computes the checksum.
	var request [24]byte
	request[0], request[7] = 8, 1
	rand.Read(request[8:])
	dest := p.dst.As4()
	start := time.Now()
	if ctx.Err() != nil || unix.Sendto(fd, request[:], 0, &unix.SockaddrInet4{Addr: dest}) != nil {
		return 0, errPinnedRoute
	}
	var reply [128]byte
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for ctx.Err() == nil {
		left := echoWait - time.Since(start)
		if left <= 0 {
			if after, e := linuxInterface(p.src); e != nil || after != index {
				return 0, errPinnedRoute
			}
			return 0, lite.ErrEchoTimeout
		}
		count, e := unix.Poll(poll, min(50, int(left/time.Millisecond)+1))
		if errors.Is(e, unix.EINTR) {
			continue
		}
		if e != nil || poll[0].Revents&(unix.POLLNVAL|unix.POLLHUP|unix.POLLERR) != 0 {
			return 0, errPinnedRoute
		}
		if count == 0 {
			continue
		}
		n, addr, e := unix.Recvfrom(fd, reply[:], 0)
		elapsed := time.Since(start)
		if errors.Is(e, unix.EAGAIN) || errors.Is(e, unix.EINTR) {
			continue
		}
		from, ok := addr.(*unix.SockaddrInet4)
		if e != nil || !ok || from.Addr != dest || n != len(request) || reply[0] != 0 || reply[1] != 0 || !bytes.Equal(reply[6:n], request[6:]) {
			return 0, errPinnedRoute
		}
		if after, e := linuxInterface(p.src); e != nil || after != index {
			return 0, errPinnedRoute
		}
		return elapsed, nil
	}
	return 0, ctx.Err()
}
