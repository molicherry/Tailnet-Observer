package derpservice

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func testRelayListener(t *testing.T) net.Listener {
	t.Helper()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	return l
}
func TestPrivateRelayProtocol(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	l := testRelayListener(t)
	var admission atomic.Bool
	admission.Store(true)
	p := startPlane(ctx, l, func(context.Context, string) (string, error) {
		if admission.Load() {
			return "test-member", nil
		}
		return "", errNotMember
	}, 20*time.Millisecond)
	defer func() {
		if err := p.close(); err != nil {
			t.Fatal(err)
		}
	}()
	dial := func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", l.Addr().String())
	}
	v, e := ProbePair(ctx, dial)
	if e != nil || v.Sessions != 2 || v.Bytes != 2048 || v.Packets != 2 {
		t.Fatalf("probe %+v %v", v, e)
	}
	if c := p.counters(); c == nil || c.In != 2048 || c.Out != 2048 || c.Sent != 2 || c.Received != 2 {
		t.Fatalf("unexpected counters %+v", c)
	}
	admission.Store(false)
	bad, e := ProbePair(ctx, dial)
	if e == nil || bad.Sessions > 0 || p.counters().Denied == 0 {
		t.Fatalf("accepted unverified device %+v", bad)
	}
}

func TestRevokedMembershipClosesConnection(t *testing.T) {
	l := testRelayListener(t)
	var count atomic.Int64
	p := startPlane(t.Context(), l, func(context.Context, string) (string, error) {
		if count.Add(1) == 1 {
			return "A", nil
		}
		return "B", nil
	}, 10*time.Millisecond)
	defer p.close()
	c, e := net.DialTimeout("tcp", l.Addr().String(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if e = c.SetReadDeadline(time.Now().Add(time.Second)); e != nil {
		t.Fatal(e)
	}
	buf := make([]byte, 512)
	for {
		if _, e = c.Read(buf); e != nil {
			break
		}
	}
	var timeout net.Error
	if errors.As(e, &timeout) && timeout.Timeout() || p.counters().Denied == 0 {
		t.Fatal("identity replacement kept an established session")
	}
}
func TestParentCancellationUnblocksHandshakes(t *testing.T) {
	l := testRelayListener(t)
	ctx, cancel := context.WithCancel(t.Context())
	p := startPlane(ctx, l, func(context.Context, string) (string, error) { return "A", nil }, time.Minute)
	c, e := net.DialTimeout("tcp", l.Addr().String(), time.Second)
	if e != nil {
		cancel()
		t.Fatal(e)
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(time.Second)); err != nil {
		cancel()
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	if _, e := c.Read(buf); e != nil {
		cancel()
		t.Fatal(e)
	}
	cancel()
	select {
	case <-time.After(time.Second):
		t.Fatal("shutdown waited for a session")
	case err := <-p.done:
		if err != nil {
			t.Fatal(err)
		}
	}
}
