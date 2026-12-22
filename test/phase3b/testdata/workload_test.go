//go:build linux && integration

// The builder compiles the same workload description into both test
// processes. No part of this fixture is linked into a shipping binary.
package peer_test

import (
	"context"
	"errors"
	"expvar"
	"fmt"
	"io"
	"os"
	"runtime"
	"testing"
	"time"
)

type labPlan struct {
	mode        string
	receiver    string
	rounds      int
	quiet       time.Duration
	beforeClose time.Duration
	receipt     bool
	early       bool
	churn       bool
	timing      bool
	online      bool
	profile     bool
	idleChecks  []int
}

func planFor(t *testing.T, mode string) labPlan {
	t.Helper()
	p := labPlan{mode: mode, receiver: "inbound", rounds: 2}
	switch mode {
	case "immediate", "both", "traffic", "wait-0", "on-off", "off-on", "on-on":
	case "steady", "steady-on":
		p.rounds = 1
	case "wait-3":
		p.quiet = 3 * time.Second
	case "wait-5":
		p.quiet = 5 * time.Second
	case "wait-10":
		p.quiet = 10 * time.Second
	case "wait-15":
		p.quiet = 15 * time.Second
	case "wait-30":
		p.quiet = 30 * time.Second
	case "ack", "held", "next-port", "next-reverse", "next-same":
		p.receipt = true
	case "profile", "profile-held", "profile-target", "profile-switch", "profile-repeat":
		p.profile, p.receipt = true, true
		switch mode {
		case "profile-switch":
			p.rounds = 4
		case "profile-repeat":
			p.rounds = 51
		}
	case "timing", "timing-online", "timing-1", "timing-3", "timing-5":
		// Independent controls. Never change the baseline, its dial budget
		// or the original first-failure assertion.
		p.timing, p.receipt = true, true
		p.online = mode == "timing-online"
		switch mode {
		case "timing-1":
			p.quiet = time.Second
		case "timing-3":
			p.quiet = 3 * time.Second
		case "timing-5":
			p.quiet = 5 * time.Second
		}
	case "grace":
		p.receipt, p.beforeClose = true, 3*time.Second
	case "cycle", "cycle-used", "cycle-switch":
		p.rounds, p.churn, p.receipt = 51, true, true
	case "settle", "settle-switch", "settle-long", "meta-settle", "hook-settle", "stock-settle":
		p.rounds, p.churn, p.receipt = 51, true, true
		p.idleChecks = []int{1, 3, 5, 8, 12, 20}
		switch mode {
		case "settle-long":
			p.rounds = 201
		case "meta-settle", "hook-settle", "stock-settle":
			p.receiver, p.early = mode[:len(mode)-len("-settle")], true
		}
	case "stock", "meta", "hook":
		p.receiver, p.receipt = mode, true
	case "stock-start", "meta-start", "hook-start":
		p.receiver, p.receipt, p.early = mode[:len(mode)-len("-start")], true, true
	default:
		t.Fatal("unknown lab workload")
	}
	return p
}

// One pair is one independent 4 KiB exchange on each port. A lifecycle
// pass without TCP deliberately has zero connects, not a successful echo.
func (p labPlan) pairs(round int) int {
	switch {
	case p.mode == "steady" || p.mode == "steady-on":
		return 50
	case p.churn && round < p.rounds-1 && !(p.mode == "cycle-used" && round == 0):
		return 0
	default:
		return 1
	}
}

func (p labPlan) enabled(round int) bool {
	switch p.mode {
	case "steady-on", "on-on":
		return true
	case "on-off":
		return round == 0
	case "off-on":
		return round == 1
	case "profile-switch":
		return round == 1
	case "cycle-switch", "settle-switch", "profile-repeat":
		return round%2 == 1
	default:
		return false
	}
}

// The first round always uses the original order. Use the configured
// rule number on the wire, for the payload and for the receiver counters.
func (p labPlan) portIndex(round, position int) int {
	if p.mode == "next-reverse" && round == 1 {
		return 1 - position
	}
	return position
}

func (p labPlan) follow(round int) bool {
	return round == 1 && (p.timing || p.mode == "next-port" || p.mode == "next-reverse" || p.mode == "next-same")
}

// Both pinned test cores expose the same three monotonic counters through
// their own netstack. Read only these fields, never packets or metric dumps.
type stackCounts struct{ tx, rx, retrans int64 }

func labCounters(t *testing.T, stack any) func() stackCounts {
	t.Helper()
	v, ok := stack.(interface{ ExpVar() expvar.Var })
	if !ok {
		t.Fatal("missing test stack")
	}
	m, ok := v.ExpVar().(interface{ Get(string) expvar.Var })
	if !ok {
		t.Fatal("missing test counter set")
	}
	field := func(name string) func() int64 {
		f, ok := m.Get("counter_tcp_" + name).(expvar.Func)
		if !ok {
			t.Fatal("missing TCP test counter")
		}
		if _, ok := f().(int64); !ok {
			t.Fatal("unexpected TCP counter type")
		}
		return func() int64 { return f().(int64) }
	}
	tx, rx, retrans := field("segments_sent"), field("valid_segments_received"), field("retransmits")
	initial := stackCounts{tx(), rx(), retrans()}
	return func() stackCounts {
		return stackCounts{tx() - initial.tx, rx() - initial.rx, retrans() - initial.retrans}
	}
}

func (p labPlan) holding(round int) bool {
	return (p.mode == "held" || p.mode == "profile-target") && round == 0
}

func labDelay(t *testing.T, ctx context.Context, delay time.Duration) {
	t.Helper()
	if delay == 0 {
		return
	}
	select {
	case <-ctx.Done():
		t.Fatal("lab wait interrupted")
	case <-time.After(delay):
	}
}

// The receipt travels over the test process's stdin. No additional
// packet is sent between the nodes before the next dial.
func awaitLabReceipt(t *testing.T, ctx context.Context, round int) {
	t.Helper()
	if labSignal(t, ctx) != byte(round+1) {
		t.Fatal("receipt mismatch")
	}
}

func labSignal(t *testing.T, ctx context.Context) byte {
	t.Helper()
	var ack [1]byte
	stop := context.AfterFunc(ctx, func() {
		if err := os.Stdin.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error("receipt cancellation")
		}
	})
	_, err := io.ReadFull(os.Stdin, ack[:])
	stop()
	if err != nil {
		t.Fatal("receipt unavailable")
	}
	return ack[0]
}

// Keep the process alive after the last real Close. No new node or
// traffic is generated while the fixture observes delayed reclamation.
func (p labPlan) measureIdle(t *testing.T, ctx context.Context) {
	t.Helper()
	if len(p.idleChecks) == 0 {
		return
	}
	start := time.Now()
	for _, seconds := range p.idleChecks {
		until := start.Add(time.Duration(seconds) * time.Second)
		labDelay(t, ctx, time.Until(until))
		reportLabResource(t, "OBSERVER_IDLE", int(time.Since(start).Milliseconds()))
	}
}

// All heap measurements are after explicit collection in the test child.
// Emit no profile, command line, file name, address, or identity.
func reportLabResource(t *testing.T, event string, number int) {
	t.Helper()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal("descriptor snapshot")
	}
	if _, err := fmt.Println(event, number, len(fds), runtime.NumGoroutine(), m.HeapAlloc); err != nil {
		t.Fatal("resource output")
	}
}
