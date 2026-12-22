//go:build windows && integration && loopbacklab && soaklab && !resourcelab

package phase3_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// This short control uses no HTTP client, SDK, DNS, proxy, VPN or external
// server. Every socket is one end of a pair owned by the test process.
type localPair struct {
	client, server net.Conn
}

func (p localPair) close() error {
	return errors.Join(p.client.Close(), p.server.Close())
}

func openLocalPair(ctx context.Context, family string, origin time.Time, times *pairTimes) (localPair, error) {
	var pair localPair
	var addr string
	switch family {
	case "tcp4":
		addr = "127.0.0.1:0"
	case "tcp6":
		addr = "[::1]:0"
	default:
		return pair, errors.New("invalid test family")
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, family, addr)
	if err != nil {
		return pair, err
	}
	// One socket only. Never wait for Accept after a failed dial.
	times.stage = "connect"
	begin := time.Now()
	times.dialAt = begin.Sub(origin)
	client, err := (&net.Dialer{}).DialContext(ctx, family, ln.Addr().String())
	times.dial = time.Since(begin)
	if err != nil {
		return pair, errors.Join(err, ln.Close())
	}
	times.stage = "accept"
	deadline, ok := ctx.Deadline()
	if !ok {
		return pair, errors.Join(errors.New("deadline required"), client.Close(), ln.Close())
	}
	if err := ln.(*net.TCPListener).SetDeadline(deadline); err != nil {
		return pair, errors.Join(err, client.Close(), ln.Close())
	}
	server, err := ln.Accept()
	if err != nil {
		return pair, errors.Join(err, client.Close(), ln.Close())
	}
	if err := ln.Close(); err != nil || server.RemoteAddr().String() != client.LocalAddr().String() {
		return pair, errors.Join(errors.New("unexpected test socket"), err, client.Close(), server.Close())
	}
	return localPair{client, server}, nil
}

type pairTimes struct {
	start, ready, written, read, done time.Duration
	dialAt, dial                      time.Duration
	stage                             string
	err                               error
}

// Record when the original byte arrives at the other end, separately from
// the round trip. A missing milestone is -1, distinct from sub-microsecond I/O.
func (p localPair) measure(ctx context.Context, origin time.Time, family string, serial byte) (r pairTimes) {
	r = pairTimes{start: time.Since(origin), ready: -1, written: -1, read: -1, dialAt: -1, dial: -1, stage: "setup"}
	defer func() { r.done = time.Since(origin) }()
	if family != "" {
		p, r.err = openLocalPair(ctx, family, origin, &r)
		if r.err != nil {
			return
		}
		defer func() { r.err = errors.Join(r.err, p.close()) }()
	}
	r.ready = time.Since(origin)
	until, ok := ctx.Deadline()
	if !ok {
		r.err = errors.New("missing deadline")
		return
	}
	if r.err = errors.Join(p.client.SetDeadline(until), p.server.SetDeadline(until)); r.err != nil {
		return
	}
	// net.Pipe has no kernel buffer, so the two ends must run concurrently.
	type receipt struct {
		at  time.Duration
		err error
	}
	ack := make(chan receipt, 1)
	go func() {
		var b [1]byte
		_, err := io.ReadFull(p.server, b[:])
		at := time.Duration(-1)
		if err == nil {
			at = time.Since(origin)
			if b[0] != serial {
				err = errors.New("request mismatch")
			} else {
				_, err = p.server.Write(b[:])
			}
		}
		ack <- receipt{at, err}
	}()
	r.stage = "write"
	if _, r.err = p.client.Write([]byte{serial}); r.err == nil {
		r.written = time.Since(origin)
		r.stage = "reply"
		var b [1]byte
		if _, r.err = io.ReadFull(p.client, b[:]); r.err == nil && b[0] != serial {
			r.err = errors.New("reply mismatch")
		}
	}
	response := <-ack
	r.read, r.err = response.at, errors.Join(r.err, response.err)
	if r.err == nil {
		r.stage = "complete"
	}
	return
}

func TestLocalFamilyTiming(t *testing.T) {
	runFamilyTiming(t, 31, 3*time.Second, 1)
}

func TestSpacedFamilyTiming(t *testing.T) {
	runFamilyTiming(t, 8, 30*time.Second, 1)
}

// The mixed workload and the standalone HTTP control each saw ten
// concurrent failures. Compare both socket families with the same width,
// each with a retained connection, and keep the in-process pipe as control.
func TestConcurrentFamilyBurst(t *testing.T) {
	runFamilyTiming(t, 10, 10*time.Second, 10)
}

func runFamilyTiming(t *testing.T, count int, interval time.Duration, width int) {
	type lane struct {
		name, family string
		pair         localPair
	}
	client, server := net.Pipe()
	lanes := []lane{{"pipe", "", localPair{client, server}}}
	for _, family := range []string{"tcp4", "tcp6"} {
		for i := range width {
			name := "new_" + family
			if width > 1 {
				name += "_" + strconv.Itoa(i)
			}
			lanes = append(lanes, lane{name, family, localPair{}})
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		var setup pairTimes
		pair, err := openLocalPair(ctx, family, time.Now(), &setup)
		cancel()
		if err != nil {
			t.Errorf("retained_setup=%s stage=%s os_timeout=%t", family, setup.stage, errors.Is(err, syscall.Errno(10060)))
			continue
		}
		lanes = append(lanes, lane{"held_" + family, "", pair})
	}
	for _, l := range lanes {
		if l.family == "" {
			t.Cleanup(func() {
				if err := l.pair.close(); err != nil {
					t.Error("retained pair cleanup")
				}
			})
		}
	}
	us := func(d time.Duration) int64 {
		if d < 0 {
			return -1
		}
		return d.Microseconds()
	}
	start := time.Now()
	t.Logf("family_origin_us=%d", start.UnixMicro())
	for tick := range count {
		target := start.Add(time.Duration(tick) * interval)
		select {
		case <-t.Context().Done():
			t.Fatal("family timing canceled")
		case <-time.After(time.Until(target)):
		}
		at := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		results := make([]chan pairTimes, len(lanes))
		for i, l := range lanes {
			results[i] = make(chan pairTimes, 1)
			go func() { results[i] <- l.pair.measure(ctx, at, l.family, byte(tick+1)) }()
		}
		for i, lane := range lanes {
			r := <-results[i]
			t.Logf("tick=%d lane=%s offset_us=%d start_us=%d dial_at_us=%d dial_us=%d ready_us=%d written_us=%d read_us=%d done_us=%d stage=%s os_timeout=%t deadline=%t",
				tick, lane.name, us(at.Sub(start)), us(r.start), us(r.dialAt), us(r.dial), us(r.ready), us(r.written), us(r.read), us(r.done), r.stage,
				errors.Is(r.err, syscall.Errno(10060)), errors.Is(r.err, os.ErrDeadlineExceeded) || errors.Is(r.err, context.DeadlineExceeded))
			if r.err != nil {
				t.Errorf("tick=%d lane=%s failed", tick, lane.name)
			}
		}
		cancel()
	}
}
