//go:build windows && amd64 && integration && initialrtolab

// Windows-only local control for first-connection timeouts. The sockets
// belong to this test, with no SDK, VPN, HTTP client or external address.
package phase3_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

type handshakeResult struct {
	stage string
	dial  time.Duration
	syn   int
	err   error
}

// mstcpip.h, TCP_INFO_v0 on amd64. Read only SynRetrans, never endpoint
// addresses. An unsuccessful connection has no usable TCP_INFO sample.
func handshakeSYN(s windows.Handle) (int, error) {
	const tcpInfo = windows.IOC_INOUT | windows.IOC_VENDOR | 39
	var v0 [4]byte
	var info [88]byte
	var n uint32
	err := windows.WSAIoctl(s, tcpInfo, &v0[0], uint32(len(v0)), &info[0], uint32(len(info)), &n, nil, 0)
	if err != nil {
		return -1, err
	}
	if n != uint32(len(info)) {
		return -1, errors.New("unexpected TCP_INFO_v0 size")
	}
	return int(info[84]), nil
}

// Submit exactly one ConnectEx and wait for completion before releasing
// the event. Only cancel this test's own outstanding operation.
func connectOnce(ctx context.Context, s windows.Handle, addr windows.Sockaddr, event windows.Handle) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	op := &windows.Overlapped{HEvent: event}
	var n, flags uint32
	err := windows.ConnectEx(s, addr, nil, 0, &n, op)
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return err
	}
	done := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() {
		err := windows.CancelIoEx(s, op)
		if errors.Is(err, windows.ERROR_NOT_FOUND) {
			err = nil // completion won the race with cancellation
		}
		done <- err
	})
	err = windows.WSAGetOverlappedResult(s, op, &n, true, &flags)
	if !stop() {
		return errors.Join(err, ctx.Err(), <-done)
	}
	return err
}

// All three variants connect to their own listener, never to a supplied
// host or port. The two native variants differ only by SIO_TCP_INITIAL_RTO.
func handshake(ctx context.Context, family, mode string) (r handshakeResult) {
	r.stage, r.syn, r.dial = "listen", -1, -1
	var af int32
	var bind, dest windows.Sockaddr
	var listen string
	switch family {
	case "tcp4":
		af, bind, listen = windows.AF_INET, &windows.SockaddrInet4{}, "127.0.0.1:0"
	case "tcp6":
		af, bind, listen = windows.AF_INET6, &windows.SockaddrInet6{}, "[::1]:0"
	default:
		r.err = errors.New("invalid test family")
		return r
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, family, listen)
	if err != nil {
		r.err = err
		return r
	}
	defer func() { r.err = errors.Join(r.err, ln.Close()) }()
	end, ok := ctx.Deadline()
	if !ok {
		r.err = errors.New("missing trial deadline")
		return r
	}
	if r.err = ln.(*net.TCPListener).SetDeadline(end); r.err != nil {
		return r
	}
	addr := ln.Addr().(*net.TCPAddr)
	if family == "tcp4" {
		dest = &windows.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}, Port: addr.Port}
	} else {
		dest = &windows.SockaddrInet6{Addr: [16]byte{15: 1}, Port: addr.Port}
	}
	var port int
	switch mode {
	case "go":
		r.stage = "connect"
		now := time.Now()
		conn, err := (&net.Dialer{}).DialContext(ctx, family, addr.String())
		r.dial = time.Since(now)
		if err != nil {
			r.err = err
			return r
		}
		defer func() { r.err = errors.Join(r.err, conn.Close()) }()
		port = conn.LocalAddr().(*net.TCPAddr).Port
		r.stage = "info"
		raw, err := conn.(*net.TCPConn).SyscallConn()
		if err != nil {
			r.err = err
			return r
		}
		var infoErr error
		err = raw.Control(func(fd uintptr) { r.syn, infoErr = handshakeSYN(windows.Handle(fd)) })
		if r.err = errors.Join(err, infoErr); r.err != nil {
			return r
		}
	case "native-fast", "native-default":
		r.stage = "socket"
		s, err := windows.WSASocket(af, windows.SOCK_STREAM, windows.IPPROTO_TCP, nil, 0, windows.WSA_FLAG_OVERLAPPED|windows.WSA_FLAG_NO_HANDLE_INHERIT)
		if err != nil {
			r.err = err
			return r
		}
		defer func() { r.err = errors.Join(r.err, windows.Closesocket(s)) }()
		ev, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			r.err = err
			return r
		}
		defer func() { r.err = errors.Join(r.err, windows.CloseHandle(ev)) }()
		r.stage = "bind"
		if r.err = windows.Bind(s, bind); r.err != nil {
			return r
		}
		if mode == "native-fast" {
			// Go net/fd_windows.go requests unspecified RTT (0xffff) and
			// TCP_INITIAL_RTO_NO_SYN_RETRANSMISSIONS (0xfe) on build 16299+.
			const initialRTO = windows.IOC_IN | windows.IOC_VENDOR | 17
			params := [4]byte{0xff, 0xff, 0xfe, 0}
			var n uint32
			r.stage = "option"
			if r.err = windows.WSAIoctl(s, initialRTO, &params[0], uint32(len(params)), nil, 0, &n, nil, 0); r.err != nil {
				return r
			}
		}
		r.stage = "connect"
		now := time.Now()
		r.err = connectOnce(ctx, s, dest, ev)
		r.dial = time.Since(now)
		if r.err != nil {
			return r
		}
		r.stage = "associate"
		if r.err = windows.Setsockopt(s, windows.SOL_SOCKET, windows.SO_UPDATE_CONNECT_CONTEXT, nil, 0); r.err != nil {
			return r
		}
		local, err := windows.Getsockname(s)
		if err != nil {
			r.err = err
			return r
		}
		switch v := local.(type) {
		case *windows.SockaddrInet4:
			port = v.Port
		case *windows.SockaddrInet6:
			port = v.Port
		}
		r.stage = "info"
		if r.syn, r.err = handshakeSYN(s); r.err != nil {
			return r
		}
	default:
		r.err = errors.New("invalid test mode")
		return r
	}
	r.stage = "accept"
	peer, err := ln.Accept()
	if err != nil {
		r.err = err
		return r
	}
	defer func() { r.err = errors.Join(r.err, peer.Close()) }()
	src := peer.RemoteAddr().(*net.TCPAddr)
	if port == 0 || port != src.Port || !src.IP.Equal(addr.IP) {
		r.err = errors.New("test socket mismatch")
		return r
	}
	r.stage = "complete"
	return r
}

func TestInitialRTO(t *testing.T) {
	if windows.RtlGetVersion().BuildNumber < 16299 {
		t.Fatal("requires Windows build 16299 or later")
	}
	type lane struct{ family, mode string }
	var lanes []lane
	for _, family := range []string{"tcp4", "tcp6"} {
		for range 2 {
			for _, mode := range []string{"go", "native-default", "native-fast"} {
				lanes = append(lanes, lane{family, mode})
			}
		}
	}
	start := time.Now()
	for tick := range 20 {
		select {
		case <-t.Context().Done():
			t.Fatal("test canceled")
		case <-time.After(time.Until(start.Add(time.Duration(tick) * 4 * time.Second))):
		}
		results := make([]handshakeResult, len(lanes))
		gate := make(chan struct{})
		var group sync.WaitGroup
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		for j := range lanes {
			i := (j + tick) % len(lanes)
			group.Go(func() {
				<-gate
				results[i] = handshake(ctx, lanes[i].family, lanes[i].mode)
			})
		}
		close(gate)
		group.Wait()
		cancel()
		for i, r := range results {
			var errno syscall.Errno
			errors.As(r.err, &errno)
			micros := int64(-1)
			if r.dial >= 0 {
				micros = r.dial.Microseconds()
			}
			t.Logf("tick=%d lane=%d family=%s mode=%s stage=%s dial_us=%d syn_retrans=%d errno=%d deadline=%t", tick, i, lanes[i].family, lanes[i].mode, r.stage, micros, r.syn, errno, errors.Is(r.err, context.DeadlineExceeded))
			if r.err != nil || r.stage != "complete" || r.syn < 0 {
				t.Errorf("tick=%d lane=%d failed", tick, i)
				if tick == 0 && r.stage != "connect" {
					t.Fatal("control setup failed")
				}
			}
		}
	}
}
