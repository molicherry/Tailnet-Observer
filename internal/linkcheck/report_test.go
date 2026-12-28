package linkcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestReportIdentityFreeAndEvidenceBound(t *testing.T) {
	r := Report{Method: Version, Status: Complete, Started: 100, Ended: 2131, Path: protocol.PathTypeDERP,
		Echoes: []Echo{{Small, Reply, 3200}, {Large, Timeout, 0}, {Small, Reply, 1211}},
		DNS:    DNS{Resolved, Fake, Missing}}
	a, b := r.Clues()
	if !a || !b || !r.Valid(true) || r.Valid(false) {
		t.Fatal(r)
	}
	raw, e := json.Marshal(r)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := Parse(append(raw, '\n'), true); !ok {
		t.Fatal("round trip")
	}
	if _, ok := Parse(raw, false); ok {
		t.Fatal("unsolicited DNS")
	}
	for _, s := range [][]byte{append(raw, raw...), bytes.Replace(raw, []byte(`"dns":`), []byte(`"extra":1,"dns":`), 1),
		bytes.Replace(raw, []byte(`"dns":`), []byte(`"status":"complete","dns":`), 1),
		raw[:14], bytes.Repeat([]byte{' '}, MaxBytes+1)} {
		if _, ok := Parse(s, true); ok {
			t.Fatal("unrecognized payload")
		}
	}
	for i, edit := range []func(*Report){
		func(q *Report) { q.Status = Expired }, func(q *Report) { q.Method = "other" },
		func(q *Report) { q.Ended = 90 }, func(q *Report) { q.Ended = 10000 },
		func(q *Report) { q.Ended = 101 }, func(q *Report) { q.Echoes[1].RTTUS = 2 },
		func(q *Report) { q.Echoes[2].RTTUS = 0 }, func(q *Report) { q.Echoes[1].Outcome = "error" },
		func(q *Report) { q.Echoes[0].Bytes = Large }, func(q *Report) { q.Echoes = q.Echoes[:2] },
		func(q *Report) { q.Path = protocol.PathTypeMixed }, func(q *Report) { q.DNS.IPv6 = "invalid" },
		func(q *Report) { q.DNS.IPv4 = Missing },
	} {
		x := r
		x.Echoes = slices.Clone(r.Echoes)
		edit(&x)
		if a, b := x.Clues(); a || b || x.Valid(true) {
			t.Errorf("invalid evidence %d", i)
		}
	}
	r.Echoes[1].Outcome = PacketTooBig
	if a, b := r.Clues(); a || !b {
		t.Fatal("OS feedback is not a timeout")
	}
	r.Echoes[1].Outcome = Timeout
	r.Path = protocol.PathTypeUnknown
	if a, b := r.Clues(); a || !b {
		t.Fatal("changed path")
	}
	r.DNS.IPv6 = Exact
	if _, b := r.Clues(); b {
		t.Fatal("valid address also returned")
	}
	for _, s := range []string{Budget, Expired, Unavailable, Disabled, Canceled} {
		if !Refused(s).Valid(true) || !Refused(s).Valid(false) {
			t.Fatal(s)
		}
	}
}

func TestCompareDNSKeepsOnlyAddressFamilies(t *testing.T) {
	v4 := netip.MustParseAddr("100.64.0.3")
	v6 := netip.MustParseAddr("fd7a:115c:a1e0::3")
	fake := netip.MustParseAddr("198.18.1.3")
	other := netip.MustParseAddr("192.0.2.10")
	for _, x := range []struct {
		in   []netip.Addr
		want DNS
	}{
		{nil, DNS{Status: NoAnswer}},
		{[]netip.Addr{{}}, DNS{Status: NoAnswer}},
		{[]netip.Addr{v6, v4, v4}, DNS{Resolved, Exact, Exact}},
		{[]netip.Addr{netip.MustParseAddr("::ffff:100.64.0.3")}, DNS{Resolved, Exact, Missing}},
		{[]netip.Addr{v4, fake, v6}, DNS{Resolved, Mixed, Exact}},
		{[]netip.Addr{other}, DNS{Resolved, Different, Missing}},
		{[]netip.Addr{fake}, DNS{Resolved, Fake, Missing}},
		{[]netip.Addr{fake, other, fake}, DNS{Resolved, Mixed, Missing}},
	} {
		r := Compare([]netip.Addr{v4, v6}, x.in)
		raw, err := json.Marshal(r)
		if err != nil || r != x.want || !r.Valid(true) || bytes.ContainsAny(raw, ".") {
			t.Fatal(r)
		}
	}
	for _, x := range [][]netip.Addr{nil, {v4, v4}, {v6}, {other}, {v4, v6, v6}} {
		if r := Compare(x, []netip.Addr{fake}); r.Status != NoAnswer {
			t.Error(r)
		}
	}
}

func TestRunBoundedAndCancellation(t *testing.T) {
	p := Selection{"internal-source", 1, 7, protocol.PathTypeDirectIPv4}
	for _, kind := range []string{"stable", "generation", "cursor", "no-selection", "new-peer", "disabled", "canceled", "invalid", "clock", "timeout", "no-dns"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			n, dns, checks := 0, 0, 0
			task := Task{
				Permit: func(c context.Context) bool { return kind != "disabled" || n == 0 },
				Verify: func(c context.Context) (Selection, bool) {
					checks++
					s := p
					if n == 2 {
						switch kind {
						case "generation":
							s.Generation++
						case "cursor":
							s.Cursor++
						case "new-peer":
							return Selection{}, false
						}
					}
					if kind == "no-selection" {
						return Selection{}, true
					}
					return s, true
				},
				Send: func(c context.Context, size int) Echo {
					deadline, ok := c.Deadline()
					if !ok || time.Until(deadline) > 3*time.Second || n >= Count || size != Size(n) {
						t.Fatal("unbounded request")
					}
					n++
					if kind == "canceled" {
						cancel()
					}
					if kind == "invalid" {
						return Echo{}
					}
					if n == 2 {
						return Echo{size, Timeout, 0}
					}
					return Echo{size, Reply, 1}
				},
				Lookup: func(c context.Context) DNS { dns++; return DNS{Resolved, Fake, Missing} },
			}
			if kind == "no-dns" {
				task.Lookup = nil
			}
			expiry := time.Now().Add(MaxRun)
			if kind == "clock" {
				expiry = expiry.Add(time.Minute)
			}
			if kind == "timeout" {
				expiry = time.Now().Add(-time.Millisecond)
			}
			got := Run(ctx, expiry, task)
			if !got.Valid(task.Lookup != nil) {
				t.Fatal(got)
			}
			switch kind {
			case "stable", "generation", "cursor", "no-selection", "no-dns":
				a, b := got.Clues()
				if got.Status != Complete || n != 3 || checks != 4+dns || a != (kind == "stable" || kind == "no-dns") || b != (kind != "no-dns") {
					t.Fatal(got, checks)
				}
			case "clock", "timeout":
				if n != 0 || got.Status == Complete {
					t.Fatal(got)
				}
			default:
				if dns != 0 || got.Status == Complete || len(got.Echoes) > 0 || n > 2 {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestCancelPairedWithReturn(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() { <-started; cancel() })
	task := Task{Permit: func(context.Context) bool { return true },
		Verify: func(context.Context) (Selection, bool) { return Selection{}, true },
		Send:   func(c context.Context, i int) Echo { close(started); <-c.Done(); return Echo{i, Timeout, 0} }}
	r := Run(ctx, time.Now().Add(MaxRun), task)
	wg.Wait()
	if r.Status != Canceled || len(r.Echoes) > 0 {
		t.Fatal(r)
	}
}
