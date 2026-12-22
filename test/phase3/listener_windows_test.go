//go:build windows && integration && loopbacklab && soaklab && !resourcelab

package phase3_test

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Keep listener lifetime separate from connection reuse. Every sample dials
// once, even on a fixed port. Only loopback listeners created here are used.
type listenerTrial struct {
	family     string
	fixed      *net.TCPListener
	concurrent bool
}

func listenForTrial(ctx context.Context, family string) (*net.TCPListener, error) {
	addr := "127.0.0.1:0"
	if family == "tcp6" {
		addr = "[::1]:0"
	} else if family != "tcp4" {
		return nil, errors.New("unknown loopback family")
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, family, addr)
	if err != nil {
		return nil, err
	}
	ln, ok := l.(*net.TCPListener)
	if !ok {
		return nil, errors.Join(errors.New("unexpected listener type"), l.Close())
	}
	return ln, nil
}

type listenerResult struct {
	stage    string
	dial     time.Duration
	accepted bool
	err      error
}

func (lane listenerTrial) exchange(ctx context.Context, serial byte) (r listenerResult) {
	r.stage, r.dial = "listen", -1
	ln := lane.fixed
	if ln == nil {
		ln, r.err = listenForTrial(ctx, lane.family)
		if r.err != nil {
			return
		}
		defer func() { r.err = errors.Join(r.err, ln.Close()) }()
	}
	end, ok := ctx.Deadline()
	if !ok {
		r.err = errors.New("missing listener deadline")
		return
	}
	if r.err = ln.SetDeadline(end); r.err != nil {
		return
	}
	var server net.Conn
	var acceptErr error
	var wait sync.WaitGroup
	if lane.concurrent {
		// Only the Go goroutine's start is observable. No claim about
		// the relative ordering of the two system calls.
		started := make(chan struct{})
		wait.Go(func() {
			close(started)
			server, acceptErr = ln.Accept()
		})
		<-started
	}
	r.stage = "connect"
	start := time.Now()
	client, err := (&net.Dialer{}).DialContext(ctx, lane.family, ln.Addr().String())
	r.dial = time.Since(start)
	if err != nil {
		r.err = err
		if lane.concurrent {
			// Stop this sample's accept before the next round. Its
			// intentional timeout must not classify the dial as expired.
			r.err = errors.Join(r.err, ln.SetDeadline(time.Now()))
			wait.Wait()
			if server != nil {
				r.accepted = true
				r.err = errors.Join(r.err, server.Close())
			}
			if !errors.Is(acceptErr, os.ErrDeadlineExceeded) {
				r.err = errors.Join(r.err, acceptErr)
			}
		}
		return
	}
	defer func() { r.err = errors.Join(r.err, client.Close()) }()
	r.stage = "accept"
	if lane.concurrent {
		wait.Wait()
	} else {
		server, acceptErr = ln.Accept()
	}
	if acceptErr != nil {
		r.err = acceptErr
		return
	}
	r.accepted = true
	defer func() { r.err = errors.Join(r.err, server.Close()) }()
	if client.LocalAddr().String() != server.RemoteAddr().String() ||
		client.RemoteAddr().String() != server.LocalAddr().String() {
		r.err = errors.New("unmatched test sockets")
		return
	}
	m := (localPair{client, server}).measure(ctx, start, "", serial)
	r.stage, r.err = m.stage, m.err
	return
}

func TestListenerLifetime(t *testing.T) {
	var lanes []listenerTrial
	for _, family := range []string{"tcp4", "tcp6"} {
		for _, concurrent := range []bool{false, true} {
			for range 2 {
				ln, err := listenForTrial(t.Context(), family)
				if err != nil {
					t.Fatal("fixed listener setup", family)
				}
				t.Cleanup(func() {
					if err := ln.Close(); err != nil {
						t.Error("fixed listener cleanup")
					}
				})
				lanes = append(lanes, listenerTrial{family, ln, concurrent}, listenerTrial{family, nil, concurrent})
			}
		}
	}
	origin := time.Now()
	for tick := range 20 {
		select {
		case <-t.Context().Done():
			t.Fatal("listener comparison canceled")
		case <-time.After(time.Until(origin.Add(time.Duration(tick) * 4 * time.Second))):
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		rows := make([]listenerResult, len(lanes))
		var group sync.WaitGroup
		start := make(chan struct{})
		for j := range lanes {
			i := (tick + j) % len(lanes)
			group.Go(func() {
				<-start
				rows[i] = lanes[i].exchange(ctx, byte(tick+1))
			})
		}
		close(start)
		group.Wait()
		cancel()
		for i, r := range rows {
			lane := lanes[i]
			us := int64(-1)
			if r.dial >= 0 {
				us = r.dial.Microseconds()
			}
			t.Logf("tick=%d lane=%d family=%s fixed=%t concurrent=%t dial_us=%d stage=%s accepted=%t os_timeout=%t deadline=%t",
				tick, i, lane.family, lane.fixed != nil, lane.concurrent, us, r.stage, r.accepted, errors.Is(r.err, syscall.Errno(10060)),
				errors.Is(r.err, os.ErrDeadlineExceeded) || errors.Is(r.err, context.DeadlineExceeded))
			if r.err != nil || r.stage != "complete" || !r.accepted {
				t.Errorf("tick=%d lane=%d failed", tick, i)
			}
		}
	}
}
