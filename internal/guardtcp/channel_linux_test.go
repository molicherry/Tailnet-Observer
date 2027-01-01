package guardtcp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func testPair(t *testing.T) (*net.UnixConn, *Client) {
	t.Helper()
	parent, f, err := Pair()
	if err != nil {
		t.Fatal(err)
	}
	child, err := packet(f)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, c := range []*net.UnixConn{parent, child} {
			if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				t.Error(err)
			}
		}
	})
	return parent, &Client{child, make(chan struct{}, 1)}
}

func testPeer() unix.Ucred {
	return unix.Ucred{Pid: int32(os.Getpid()), Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid())}
}

func testPin(t *testing.T) string {
	t.Helper()
	r := privateRoute()
	pin, err := Pin(r.src, r.dst.Addr())
	if err != nil {
		t.Fatal(err)
	}
	return pin
}

// Exercise the actual packet and descriptor transit entirely inside the
// test process' network namespace. Loopback must fail production checks.
func TestPrivateSocketExchange(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	guard, writer := testPair(t)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := listener.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	pin := testPin(t)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, guard, testPeer(), pin, func(ctx context.Context, r route) (*net.TCPConn, error) {
			if r != privateRoute() {
				return nil, ErrRefused
			}
			c, e := new(net.Dialer).DialContext(ctx, "tcp4", listener.Addr().String())
			if e != nil {
				return nil, e
			}
			return c.(*net.TCPConn), nil
		})
	}()
	tcp, e := writer.exchange(ctx, privateRoute())
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := tcp.Close(); err != nil {
			t.Error(err)
		}
	}()
	remote, e := listener.AcceptTCP()
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := remote.Close(); err != nil {
			t.Error(err)
		}
	}()
	if e := remote.SetDeadline(time.Now().Add(2 * time.Second)); e != nil {
		t.Fatal(e)
	}
	if privateRoute().check(tcp, 1) == nil {
		t.Fatal("loopback confused with private tunnel")
	}
	if n, e := tcp.Write([]byte{42}); e != nil || n != 1 {
		t.Fatal("unusable transferred socket")
	}
	var b [1]byte
	if _, e := io.ReadFull(remote, b[:]); e != nil || b[0] != 42 {
		t.Fatal("lost socket")
	}
	if e := writer.Close(); e != nil {
		t.Fatal(e)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestGuardRejectsRequestsBeforeDial(t *testing.T) {
	for _, test := range []string{"pid", "uid", "gid", "target", "source", "oversized", "short", "ancillary"} {
		t.Run(test, func(t *testing.T) {
			guard, writer := testPair(t)
			sender := testPeer()
			r := privateRoute()
			pin := testPin(t)
			b := r.request()
			data := b[:]
			var oob []byte
			switch test {
			case "pid":
				sender.Pid++
			case "uid":
				sender.Uid++
			case "gid":
				sender.Gid++
			case "target":
				data[32]++
			case "source":
				data[16]++
			case "oversized":
				data = append(data, 0)
			case "short":
				data = data[:12]
			case "ancillary":
				oob = unix.UnixRights(1)
			}
			if _, _, err := writer.ch.WriteMsgUnix(data, oob, nil); err != nil {
				t.Fatal(err)
			}
			if e := guard.SetReadDeadline(time.Now().Add(2 * time.Second)); e != nil {
				t.Fatal(e)
			}
			if _, err := request(guard, sender, pin); !errors.Is(err, ErrRefused) {
				t.Fatal("bad request accepted")
			}
		})
	}
}

func TestGuardRejectsMalformedRepliesAndClosesRights(t *testing.T) {
	guard, writer := testPair(t)
	reader, pipe, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if e := reader.Close(); e != nil {
			t.Error(e)
		}
	}()
	fd := int(pipe.Fd())
	for _, f := range []struct{ data, rights []byte }{
		{[]byte{connected}, nil},
		{[]byte{connected}, unix.UnixRights(fd)},
		{[]byte{connected}, unix.UnixRights(fd, fd)},
		{[]byte{connected}, unix.UnixRights(fd, fd, fd, fd, fd)},
		{[]byte{unreachable}, unix.UnixRights(fd)},
		{[]byte{connected, 1}, unix.UnixRights(fd)},
	} {
		if _, _, e := guard.WriteMsgUnix(f.data, f.rights, nil); e != nil {
			t.Fatal(e)
		}
		if e := writer.ch.SetReadDeadline(time.Now().Add(2 * time.Second)); e != nil {
			t.Fatal(e)
		}
		if tcp, e := receive(writer.ch); tcp != nil || !errors.Is(e, ErrRefused) {
			t.Fatal("bad reply accepted")
		}
	}
	if e := pipe.Close(); e != nil {
		t.Fatal(e)
	}
	if e := reader.SetReadDeadline(time.Now().Add(time.Second)); e != nil {
		t.Fatal(e)
	}
	if _, e := reader.Read(make([]byte, 1)); !errors.Is(e, io.EOF) {
		t.Fatal("descriptor leak")
	}
}

func TestGuardConcurrentTimeoutsAndShutdown(t *testing.T) {
	guard, writer := testPair(t)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	pin := testPin(t)
	done := make(chan error, 1)
	n := 0
	go func() {
		done <- serve(ctx, guard, testPeer(), pin, func(context.Context, route) (*net.TCPConn, error) {
			n++
			return nil, ErrUnreachable
		})
	}()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if c, e := writer.exchange(ctx, privateRoute()); c != nil || !errors.Is(e, ErrUnreachable) {
				t.Error("incorrect delivery")
			}
		})
	}
	wg.Wait()
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) || n != 8 {
		t.Fatal("failed to cancel idle server or serialize requests")
	}
}

func TestGuardCancelDuringRequest(t *testing.T) {
	guard, writer := testPair(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := writer.exchange(ctx, privateRoute()); done <- e }()
	if err := guard.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := request(guard, testPeer(), testPin(t)); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled request succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stalled")
	}
	if c, e := writer.exchange(t.Context(), privateRoute()); c != nil || e == nil {
		t.Fatal("contaminated channel reused")
	}
}

func TestGuardRejectsNonTunnel(t *testing.T) {
	guard, writer := testPair(t)
	r := privateRoute()
	if c, e := writer.Open(t.Context(), r.src, netip.AddrPortFrom(r.dst.Addr(), 9000)); e == nil || c != nil {
		t.Fatal("arbitrary port")
	}
	for _, who := range []unix.Ucred{{Pid: 123, Uid: 0, Gid: 10}, {Pid: 123, Uid: 10, Gid: 0}, {Pid: 1, Uid: 100, Gid: 100}, {Pid: 500, Uid: 65534, Gid: 65534}} {
		if e := Serve(t.Context(), guard, int(who.Pid), who.Uid, who.Gid, testPin(t)); !errors.Is(e, ErrRefused) {
			t.Fatal("invalid account")
		}
	}
}
