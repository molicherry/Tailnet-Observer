package derpservice

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// Keep the entire path inside the test bubble. These addresses come from
// identities(), not from the system network, a real VPN, or a DNS lookup.
type memoryListener struct {
	addr     net.Addr
	accepted chan net.Conn
	done     chan struct{}
	once     sync.Once
}
type memberConn struct{ net.Conn }

func (memberConn) RemoteAddr() net.Addr {
	return net.TCPAddrFromAddrPort(netip.MustParseAddrPort("100.64.0.11:23456"))
}
func memoryEndpoint() (*Endpoint, *membershipFixture) {
	e, m := identities()
	e.listen = func(ctx context.Context, me identity, port uint16) (net.Listener, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &memoryListener{
			addr:     net.TCPAddrFromAddrPort(netip.AddrPortFrom(me.address, port)),
			accepted: make(chan net.Conn), done: make(chan struct{}),
		}, nil
	}
	return e, m
}
func (l *memoryListener) Addr() net.Addr { return l.addr }
func (l *memoryListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.accepted:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *memoryListener) Close() error { l.once.Do(func() { close(l.done) }); return nil }
func (l *memoryListener) dial(ctx context.Context) (net.Conn, error) {
	a, b := net.Pipe()
	select {
	case l.accepted <- memberConn{a}:
		return b, nil
	case <-l.done:
	case <-ctx.Done():
	}
	a.Close()
	b.Close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, net.ErrClosed
}
func checkMemoryProbe(t *testing.T, p *plane) {
	t.Helper()
	if p == nil {
		t.Fatal("missing private listener")
	}
	res, err := ProbePair(t.Context(), p.listener.(*memoryListener).dial)
	if err != nil || res.Sessions != 2 || res.Packets != 2 || res.Bytes != 2048 {
		t.Fatalf("private frame verification %+v %v", res, err)
	}
	synctest.Wait()
	c := p.counters()
	if c == nil || c.In != 2048 || c.Out != 2048 || c.Sent != 2 || c.Received != 2 || c.Clients != 0 {
		t.Fatalf("private relay counters %+v", c)
	}
}
func TestPrivateFrameRoundTripWithScopedMember(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		e, fixture := memoryEndpoint()
		me, err := e.self(ctx)
		if err != nil {
			t.Fatal(err)
		}
		l, err := e.open(ctx, me, 33433)
		if err != nil {
			t.Fatal(err)
		}
		p := startPlane(ctx, l, func(c context.Context, a string) (string, error) { return e.member(c, me, a) }, recheck)
		defer func() {
			if err := p.close(); err != nil {
				t.Fatal(err)
			}
		}()
		checkMemoryProbe(t, p)
		fixture.address.Sharer = 8
		c, err := l.(*memoryListener).dial(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		synctest.Wait()
		if err := c.SetDeadline(time.Now().Add(time.Second)); err == nil {
			if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil {
				t.Fatal("shared device entered the handshake")
			}
		}
		if p.counters().Denied != 1 {
			t.Fatal("missing rejected connection")
		}
	})
}
