//go:build integration && ts_omit_logtail

// Run as a named test file in the pinned official caller module. All links
// live in memory. No operating system socket or device is used.
package peer_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/faketime"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/link/pipe"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/waiter"
)

var (
	testCaller = tcpip.AddrFrom4([4]byte{192, 0, 2, 1})
	testPeer   = tcpip.AddrFrom4([4]byte{192, 0, 2, 2})
)

func timerStack(t *testing.T, clock *faketime.ManualClock, link stack.LinkEndpoint, local, peer tcpip.Address) *stack.Stack {
	t.Helper()
	s := stack.New(stack.Options{
		Clock:              clock,
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol},
	})
	t.Cleanup(s.Destroy)
	if err := s.CreateNIC(1, link); err != nil {
		t.Fatal("test link unavailable")
	}
	address := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: local.WithPrefix()}
	if err := s.AddProtocolAddress(1, address, stack.AddressProperties{}); err != nil {
		t.Fatal("test address unavailable")
	}
	s.SetRouteTable([]tcpip.Route{{Destination: peer.WithPrefix().Subnet(), NIC: 1}})
	return s
}

// A virtual clock isolates the caller's retry schedule from overlay login,
// relays, connection tracking and host scheduling. Neither case can establish
// a connection or count towards the lab's first-connection acceptance.
func TestCallerTCPClock(t *testing.T) {
	for _, name := range []string{"cancel_at_12s", "timer_only"} {
		t.Run(name, func(t *testing.T) {
			clock := faketime.NewManualClock()
			link := channel.New(16, 1280, "")
			s := timerStack(t, clock, link, testCaller, testPeer)
			var wait waiter.Queue
			ep, err := s.NewEndpoint(tcp.ProtocolNumber, ipv4.ProtocolNumber, &wait)
			if err != nil {
				t.Fatal("test endpoint unavailable")
			}
			if _, ok := ep.Connect(tcpip.FullAddress{NIC: 1, Addr: testPeer, Port: 18081}).(*tcpip.ErrConnectStarted); !ok {
				t.Fatal("unexpected initial connection state")
			}
			stats := s.Stats().TCP
			previous := time.Duration(0)
			cancel := name == "cancel_at_12s"
			for _, item := range []struct {
				at   time.Duration
				want uint64
			}{
				{0, 1}, {time.Second - 1, 1}, {time.Second, 2},
				{3*time.Second - 1, 2}, {3 * time.Second, 3},
				{7*time.Second - 1, 3}, {7 * time.Second, 4},
				{12 * time.Second, 4}, {15*time.Second - 1, 4}, {15 * time.Second, 5},
			} {
				clock.Advance(item.at - previous)
				previous = item.at
				if cancel && item.at == 12*time.Second {
					ep.Close()
				}
				want := item.want
				if cancel && item.at > 12*time.Second {
					want = 4
				}
				tx, retrans := stats.SegmentsSent.Value(), stats.Retransmits.Value()
				if tx != want || retrans != want-1 || stats.ValidSegmentsReceived.Value() != 0 || link.NumQueued() != int(want) {
					t.Fatalf("virtual_ns=%d tx=%d retrans=%d queued=%d", item.at.Nanoseconds(), tx, retrans, link.NumQueued())
				}
				if item.at%time.Second == 0 {
					t.Logf("virtual_s=%d tx=%d retrans=%d rx=0", item.at/time.Second, tx, retrans)
				}
			}
			if !cancel {
				ep.Close()
			}
		})
	}
}

// In this control the far end of a memory pipe is attached immediately
// before or after the caller's fourth send. Activity before attachment
// disappears. The second request is distinct and never replaces the first.
func TestCallerTCPArrival(t *testing.T) {
	for _, name := range []string{"before", "after"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			clock := faketime.NewManualClock()
			a, b := pipe.New("", "", 1280)
			caller := timerStack(t, clock, a, testCaller, testPeer)
			target := tcpip.FullAddress{NIC: 1, Addr: testPeer, Port: 18081}
			var wq waiter.Queue
			ep, err := caller.NewEndpoint(tcp.ProtocolNumber, ipv4.ProtocolNumber, &wq)
			if err != nil {
				t.Fatal("test endpoint unavailable")
			}
			entry, ready := waiter.NewChannelEntry(waiter.WritableEvents)
			wq.EventRegister(&entry)
			defer wq.EventUnregister(&entry)
			if _, ok := ep.Connect(target).(*tcpip.ErrConnectStarted); !ok {
				t.Fatal("unexpected initial connection state")
			}
			before := name == "before"
			at := 7*time.Second + time.Millisecond
			if before {
				at = 7*time.Second - time.Millisecond
			}
			clock.Advance(at)
			receiver := timerStack(t, clock, b, testPeer, testCaller)
			ln, listenErr := gonet.ListenTCP(receiver, target, ipv4.ProtocolNumber)
			if listenErr != nil {
				t.Fatal("test listen failed")
			}
			defer func() {
				if err := ln.Close(); err != nil {
					t.Error("test listener cleanup")
				}
			}()
			var client *gonet.TCPConn
			if before {
				clock.Advance(time.Millisecond)
				select {
				case <-ctx.Done():
					t.Fatal("earlier attachment did not recover")
				case <-ready:
				}
				if ep.LastError() != nil || caller.Stats().TCP.Retransmits.Value() != 3 || receiver.Stats().TCP.ValidSegmentsReceived.Value() == 0 {
					t.Fatal("fourth send failed to establish the first connection")
				}
				client = gonet.NewTCPConn(&wq, ep)
			} else {
				clock.Advance(12*time.Second - at)
				select {
				case <-ready:
					t.Fatal("unexpected original connection completion")
				default:
				}
				if caller.Stats().TCP.SegmentsSent.Value() != 4 || caller.Stats().TCP.Retransmits.Value() != 3 || receiver.Stats().TCP.ValidSegmentsReceived.Value() != 0 {
					t.Fatal("unexpected TCP activity after delayed attachment")
				}
				ep.Close()
				fresh, err := gonet.DialContextTCP(ctx, caller, target, ipv4.ProtocolNumber)
				if err != nil {
					t.Fatal("independent second connection failed")
				}
				client = fresh
			}
			verifyVirtualExchange(t, ctx, client, ln)
			t.Logf("attach_ms=%d first_completed=%t separate_request=%t verified=true", at.Milliseconds(), before, !before)
		})
	}
}

func verifyVirtualExchange(t *testing.T, ctx context.Context, c *gonet.TCPConn, ln *gonet.TCPListener) {
	t.Helper()
	defer func() {
		if err := c.Close(); err != nil {
			t.Error("test client cleanup")
		}
	}()
	wake := context.AfterFunc(ctx, ln.Shutdown)
	defer wake()
	peer, err := ln.Accept()
	if err != nil {
		t.Fatal("accept did not complete")
	}
	defer func() {
		if err := peer.Close(); err != nil {
			t.Error("test peer cleanup")
		}
	}()
	until, ok := ctx.Deadline()
	if !ok || errors.Join(peer.SetDeadline(until), c.SetDeadline(until)) != nil {
		t.Fatal("test deadlines")
	}
	var got [1]byte
	if n, err := c.Write([]byte{42}); err != nil || n != 1 {
		t.Fatal("test request")
	}
	if _, err := io.ReadFull(peer, got[:]); err != nil || got[0] != 42 {
		t.Fatal("test receipt")
	}
	if n, err := peer.Write(got[:]); err != nil || n != 1 {
		t.Fatal("test response")
	}
	got[0] = 0
	if _, err := io.ReadFull(c, got[:]); err != nil || got[0] != 42 {
		t.Fatal("test reply")
	}
}
