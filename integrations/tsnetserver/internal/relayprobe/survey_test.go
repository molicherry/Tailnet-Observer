package relayprobe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
	"tailscale.com/derp/derpserver"
	"tailscale.com/types/key"
)

func allow(context.Context) bool             { return true }
func member(context.Context, Candidate) bool { return true }
func plan(n int) Plan {
	p := Plan{Network: "test-network", Self: "local-node", Sites: []Candidate{
		{"relay-a", netip.MustParseAddr("100.64.0.50")},
		{"relay-b", netip.MustParseAddr("100.64.0.51")},
	}}
	p.Sites = p.Sites[:n]
	return p
}

// Add real scheduling delay in the positive-timing fixture. net.Pipe can
// otherwise complete both verified exchanges within a single Windows tick.
type timedPipe struct{ net.Conn }

func (c timedPipe) Write(b []byte) (int, error) {
	time.Sleep(12 * time.Millisecond)
	return c.Conn.Write(b)
}

func TestBelowClockResolution(t *testing.T) {
	r := relaysurvey.Refused(relaysurvey.Complete)
	s := relaysurvey.Observation{Position: 1, Outcome: relaysurvey.Complete, Attempts: relaysurvey.Rounds, Samples: []time.Duration{}}
	for i := 0; i < relaysurvey.Rounds; i++ {
		s.Record(0)
	}
	if s.Verified() != relaysurvey.Rounds || s.BelowResolution != relaysurvey.Rounds || len(s.Samples) != 0 {
		t.Fatal(s)
	}
	r.Sites = []relaysurvey.Observation{s}
	checked(t, r, 1)
}

func memoryRelay(t *testing.T) (Connector, *atomic.Int32) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	server := derpserver.New(key.NewNode(), func(string, ...any) {})
	var group sync.WaitGroup
	var calls atomic.Int32
	t.Cleanup(func() {
		cancel()
		if e := server.Close(); e != nil {
			t.Error(e)
		}
		group.Wait()
	})
	return func(context.Context, Candidate) (net.Conn, error) {
		c, s := net.Pipe()
		calls.Add(1)
		group.Go(func() {
			server.Accept(ctx, s, bufio.NewReadWriter(bufio.NewReader(s), bufio.NewWriter(s)), "127.0.0.1:11000")
		})
		return timedPipe{c}, nil
	}, &calls
}

func checked(t *testing.T, r relaysurvey.Report, n int) []byte {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := relaysurvey.ParseReport(b, n); !ok {
		t.Fatalf("invalid receipt %s", b)
	}
	for _, s := range []string{"100.64.", "test-network", "relay-a", "relay-b", "local-node", "private-error"} {
		if bytes.Contains(b, []byte(s)) {
			t.Fatal("revealed a private value")
		}
	}
	return b
}

func TestBoundPair(t *testing.T) {
	dial, _ := memoryRelay(t)
	start, stop := context.WithTimeout(t.Context(), 3*time.Second)
	p, n, e := Open(start, func(c context.Context) (net.Conn, error) { return dial(c, plan(1).Sites[0]) })
	stop()
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	defer func() {
		if e := p.Close(); e != nil {
			t.Error(e)
		}
	}()
	for i := 0; i < relaysurvey.Rounds; i++ {
		task, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		res, e := p.Round(task)
		cancel()
		if e != nil || res.Bytes != 2*Payload || res.Packets != 2 || res.Sessions != 2 || res.RoundTrip <= 0 {
			t.Fatal(i, res, e)
		}
	}
}

func TestSurveyTwoSites(t *testing.T) {
	first, n1 := memoryRelay(t)
	second, n2 := memoryRelay(t)
	p := plan(2)
	r := Run(t.Context(), p, time.Now().Add(5*time.Second), allow, member, func(ctx context.Context, c Candidate) (net.Conn, error) {
		if c == p.Sites[0] {
			return first(ctx, c)
		}
		return second(ctx, c)
	})
	checked(t, r, 2)
	if r.Status != relaysurvey.Complete || n1.Load() != 2 || n2.Load() != 2 {
		t.Fatalf("failed to reuse confirmed sessions %+v %d %d", r, n1.Load(), n2.Load())
	}
	for i, v := range r.Sites {
		if v.Outcome != relaysurvey.Complete || v.Position != i+1 || len(v.Samples) != relaysurvey.Rounds || v.Attempts != relaysurvey.Rounds {
			t.Fatal(v)
		}
	}
}

func TestSurveyNoDialWithoutConsent(t *testing.T) {
	var calls atomic.Int32
	dial := func(context.Context, Candidate) (net.Conn, error) {
		calls.Add(1)
		return nil, errors.New("private-error")
	}
	p := plan(2)
	raw, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := ParsePlan(raw); !ok {
		t.Fatal("rejected plan")
	}
	bad := []string{string(raw) + " ", strings.Replace(string(raw), "100.64.0.51", "100.64.0.50", 1),
		strings.Replace(string(raw), "relay-a", "relay-b", 1), strings.Replace(string(raw), "relay-a", "local-node", 1),
		strings.Replace(string(raw), "100.64.0.50", "127.0.0.1", 1), strings.Replace(string(raw), "100.64.0.50", "192.0.2.1", 1),
		strings.Replace(string(raw), "100.64.0.50", "::ffff:100.64.0.50", 1), strings.Replace(string(raw), "100.64.0.50", "https://host.invalid/", 1),
		strings.Replace(string(raw), "100.64.0.50", "100.64.0.50:443", 1), strings.Replace(string(raw), "100.64.0.50", "169.254.0.1", 1),
		strings.Replace(string(raw), "{", `{"port":33433,`, 1)}
	for _, s := range bad {
		if _, ok := ParsePlan([]byte(s)); ok {
			t.Fatal("accepted unsafe or non-canonical plan")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, r := range []relaysurvey.Report{
		Run(t.Context(), p, time.Now().Add(time.Minute), allow, member, dial),
		Run(t.Context(), p, time.Now(), allow, member, dial),
		Run(t.Context(), p, time.Now().Add(time.Second), func(context.Context) bool { return false }, member, dial),
		Run(t.Context(), p, time.Now().Add(time.Second), allow, func(context.Context, Candidate) bool { return false }, dial),
		Run(ctx, p, time.Now().Add(time.Second), allow, member, dial),
	} {
		checked(t, r, 2)
		if r.Status == relaysurvey.Complete {
			t.Fatal("unconditional success")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("unauthorized traffic")
	}
}

func TestSurveyCancellationAndDeadline(t *testing.T) {
	for _, manual := range []bool{true, false} {
		parent, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		dial := func(ctx context.Context, c Candidate) (net.Conn, error) {
			a, b := net.Pipe()
			t.Cleanup(func() {
				if e := b.Close(); e != nil {
					t.Error(e)
				}
			})
			if manual {
				time.AfterFunc(20*time.Millisecond, cancel)
			}
			return a, nil
		}
		begin := time.Now()
		want := relaysurvey.Expired
		deadline := begin.Add(180 * time.Millisecond)
		if manual {
			want = relaysurvey.Canceled
			deadline = begin.Add(4 * time.Second)
		}
		r := Run(parent, plan(1), deadline, allow, member, dial)
		checked(t, r, 1)
		if time.Since(begin) > time.Second || r.Sites[0].Outcome != want || r.Sites[0].Attempts != 0 {
			t.Fatal("blocked handshake", r)
		}
	}
}

func TestSurveyRevocationAndSplitServers(t *testing.T) {
	dial, n := memoryRelay(t)
	var checks int
	verify := func(context.Context, Candidate) bool { checks++; return checks < 4 }
	r := Run(t.Context(), plan(1), time.Now().Add(3*time.Second), allow, verify, dial)
	checked(t, r, 1)
	if r.Sites[0].Outcome != relaysurvey.Unverified || r.Sites[0].Attempts != 1 || len(r.Sites[0].Samples) != 0 || n.Load() != 2 {
		t.Fatal(r)
	}
	other, n2 := memoryRelay(t)
	r = Run(t.Context(), plan(1), time.Now().Add(3*time.Second), allow, member, func(ctx context.Context, c Candidate) (net.Conn, error) {
		if n2.Load() == 0 {
			return other(ctx, c)
		}
		return dial(ctx, c)
	})
	checked(t, r, 1)
	if r.Sites[0].Outcome != relaysurvey.Unverified || r.Sites[0].Attempts != 0 || n2.Load() != 1 || n.Load() != 3 {
		t.Fatal(r)
	}
}

func TestReportRejectsUnknownOrFabricatedResults(t *testing.T) {
	r := relaysurvey.Refused(relaysurvey.Budget)
	raw := checked(t, r, 1)
	for _, invalid := range []string{
		strings.Replace(string(raw), "{", `{"host":"private-error",`, 1),
		strings.Replace(string(raw), relaysurvey.Budget, relaysurvey.Complete, 1), strings.Replace(string(raw), relaysurvey.Method, "icmp", 1), string(raw) + "\n",
	} {
		if _, ok := relaysurvey.ParseReport([]byte(invalid), 1); ok {
			t.Fatal("unexpected input")
		}
	}
	r.Status = relaysurvey.Complete
	r.Sites = []relaysurvey.Observation{{Position: 1, Outcome: relaysurvey.Complete, Attempts: 3, Samples: []time.Duration{1, 0, 1}}}
	if b, _ := json.Marshal(r); validReport(b) {
		t.Fatal("invented zero time")
	}
	r.Sites[0].Samples = []time.Duration{time.Second, time.Second, time.Second}
	if b, _ := json.Marshal(r); validReport(b) {
		t.Fatal("longer than elapsed window")
	}
	denied := func(ctx context.Context, c Candidate) (net.Conn, error) {
		return nil, errors.Join(io.EOF, errors.New("private-error"))
	}
	r = Run(t.Context(), plan(1), time.Now().Add(2*time.Second), allow, member, denied)
	checked(t, r, 1)
	if r.Status != "partial" || r.Sites[0].Attempts != 0 || len(r.Sites[0].Samples) != 0 {
		t.Fatal(r)
	}
}
func validReport(b []byte) bool { _, ok := relaysurvey.ParseReport(b, 1); return ok }
