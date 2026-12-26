package androidfull

import (
	"context"
	"errors"
	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"net/netip"
	"testing"
	"time"
)

func TestReplayMinuteGapsAndFreshGeneration(t *testing.T) {
	now := time.Now().Truncate(time.Minute).Add(40 * time.Second)
	f := sampleFrame()
	d, r := protocol.PathTypeDirectIPv4, protocol.PathTypeDERP
	f.Cursor = 4
	f.Events = []full.Change{
		{Sequence: 1, Peer: "srv", Initial: true, At: now.Add(-4 * time.Minute), Previous: protocol.PathTypeUnknown, Current: r, CurrentRelay: "relay"},
		{Sequence: 2, Peer: "srv", At: now.Add(-3 * time.Minute), Previous: r, PreviousRelay: "relay", Current: d},
		{Sequence: 3, Peer: "srv", At: now.Add(-time.Minute), Previous: d, Current: r, CurrentRelay: "other"},
		{Sequence: 4, Peer: "srv", At: now.Add(-30 * time.Second), Previous: r, PreviousRelay: "other", Current: d},
	}
	for i := range f.Events {
		f.Events[i].AgeNS = now.Sub(f.Events[i].At).Nanoseconds()
	}
	s := fakeStatus(t)
	var m measurements
	for i := 0; i < 3; i++ {
		p := m.project(s, f, now.Add(time.Duration(i)*time.Second))[0]
		if len(p.Timeline) != 4 || len(p.Recent) != 4 || p.Recent[0].Direct != "restored" || p.Recent[2].Direct != "first" || p.Recent[0].PreviousRelay != "other" {
			t.Fatalf("lost or duplicated transitions: %+v", p.Recent)
		}
		if p.Timeline[0].Relay != "relay" || p.Timeline[1].Path != "mixed" || p.Timeline[1].Switches != 1 {
			t.Fatal("minute evidence", p.Timeline)
		}
	}
	f.Events = nil
	p := m.project(s, f, now.Add(time.Minute*3))[0]
	if len(p.Timeline) != 5 || p.Interval != nil || len(p.Recent) != 4 {
		t.Fatal("filled an unobserved gap or lost the journal")
	}
	c := f.Peers["srv"]
	c.Generation++
	f.Peers["srv"] = c
	p = m.project(s, f, now.Add(time.Minute*3+time.Second))[0]
	if len(p.Timeline) != 1 || p.Recent != nil || p.Interval != nil {
		t.Fatal("crossed generation")
	}
	f.Events = []full.Change{{Sequence: 9, Peer: "srv", At: now, Previous: r, Current: d}}
	f.Cursor = 9
	m = measurements{}
	p = m.project(s, f, now)[0]
	if len(p.Recent) != 1 || p.Recent[0].Direct != "" {
		t.Fatal("guessed a first or recovery without evidence")
	}
	s.Owner++
	f.Events = nil
	p = m.project(s, f, now.Add(10*time.Minute))[0]
	if len(p.Timeline) != 1 || len(p.Recent) != 0 {
		t.Fatal("crossed accounts")
	}
}

type testEcho struct {
	*fakeCore
	timeout  bool
	duration time.Duration
	err      error
	change   bool
	calls    int
}

func (f *testEcho) echo(ctx context.Context, p echoPair) (time.Duration, bool, error) {
	f.calls++
	if f.change {
		f.s.Owner++
	}
	if !p.src.Is4() || p.dst != netip.MustParseAddr("100.64.0.1") || ctx.Err() != nil {
		return 0, false, errUnavailable
	}
	return f.duration, f.timeout, f.err
}
func TestEchoAuthorizationTimeoutAndRetarget(t *testing.T) {
	f := &testEcho{fakeCore: &fakeCore{s: optionStatus(t)}, duration: 12 * time.Millisecond}
	receiver := target{Origin: f.s.identity, Node: "collector", Address: "100.64.0.8"}
	chosen := &sampling{focus: []string{"srv"}, events: make(chan lite.EchoSample, 1)}
	cfg := chosen.diagnostics(t.TempDir(), bound{f, receiver})
	if _, _, err := cfg.Ping(t.Context(), "srv"); err == nil || f.calls != 0 {
		t.Fatal("no grant")
	}
	chosen.permit(true)
	for _, bad := range []string{"unlisted", "collector", "second", "offline", "100.64.0.1"} {
		if _, _, err := cfg.Ping(t.Context(), bad); err == nil || f.calls != 0 {
			t.Fatal("bad target")
		}
	}
	if path, rtt, err := cfg.Ping(t.Context(), "srv"); err != nil || path != protocol.PathTypeUnknown || rtt != 12*time.Millisecond {
		t.Fatal("reply", err)
	}
	f.duration = 0
	f.err = context.DeadlineExceeded
	if _, _, err := cfg.Ping(t.Context(), "srv"); err == nil || errors.Is(err, lite.ErrEchoTimeout) {
		t.Fatal("API deadline is not packet loss")
	}
	f.timeout, f.err = true, nil
	if _, _, err := cfg.Ping(t.Context(), "srv"); !errors.Is(err, lite.ErrEchoTimeout) {
		t.Fatal("unaccounted accepted timeout")
	}
	f.change = true
	if _, _, err := cfg.Ping(t.Context(), "srv"); err == nil || errors.Is(err, lite.ErrEchoTimeout) {
		t.Fatal("accepted response after account change")
	}
	chosen.permit(false)
	if _, ok := echoDestination(f.s, receiver, "srv"); ok {
		t.Fatal("stale account")
	}
	receiver.Origin = f.s.identity
	receiver.Node = "srv"
	if _, ok := echoDestination(f.s, receiver, "srv"); ok {
		t.Fatal("receiver cannot be a focus")
	}
}
func TestPairedEchoLocalProjection(t *testing.T) {
	chosen := &sampling{focus: []string{"a", "b"}}
	for i := 0; i < 16; i++ {
		chosen.record(lite.EchoSample{Outcome: ingest.ProbeUnavailable})
	}
	chosen.record(lite.EchoSample{Outcome: ingest.ProbeReceived, Second: true, RTT: 12 * time.Millisecond})
	chosen.record(lite.EchoSample{Outcome: ingest.ProbeTimeout, Second: true})
	chosen.record(lite.EchoSample{Outcome: ingest.ProbeCanceled, Second: true})
	p, q := probeView("one", "a", chosen.results[0]), probeView("two", "b", chosen.results[1])
	if len(p.Results) != 12 || p.Loss != nil || q.Loss == nil || *q.Loss != 50 || q.Timeout != 1 || q.Received != 1 || *q.Results[0].RTT != 12 || q.Results[1].RTT != nil {
		t.Fatal("invented echoes or invalid denominator")
	}
}
