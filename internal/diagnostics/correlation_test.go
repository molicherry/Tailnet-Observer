package diagnostics

import (
	"reflect"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
)

func TestCorrelationBoundedEvidence(t *testing.T) {
	at := time.Now().UTC()
	change := func(seconds int) CorrelatedLink {
		first := at.Add(-time.Duration(seconds) * time.Second)
		return CorrelatedLink{Until: at.Add(time.Minute), Signals: history.Signals{Fallback: &history.SustainedFallback{
			FirstRelay: first, Direct: first.Add(-30 * time.Second), LastRelay: at,
		}}}
	}
	a, b, c := change(95), change(65), change(35)
	b.Until = at.Add(10 * time.Second)
	check := func(peers map[string]CorrelatedLink) *Correlations {
		t.Helper()
		return Correlate("self", at, at.Add(time.Second), false, peers)
	}
	links := map[string]CorrelatedLink{"second": b, "third": c, "first": a, "self": a, "": b}
	report := check(links)
	if report == nil || report.State != "observed" || report.Version != CorrelationVersion || len(report.Findings) != 1 {
		t.Fatal(report)
	}
	r := report.Findings[0]
	if r.Rule != "R01" || r.Source != "self" || r.Start != a.Signals.Fallback.Direct || r.End != at || r.Until != b.Until ||
		len(r.Evidence) != 2 || r.Evidence[0].Target != "first" || r.Evidence[1].Target != "second" || r.Confidence != "medium" ||
		r.Action == "" || len(r.Missing) < 2 {
		t.Fatalf("unsubstantiated group %+v", r)
	}
	for i := 0; i < 10; i++ {
		if !reflect.DeepEqual(check(links), report) {
			t.Fatal("unstable grouping")
		}
	}
	for _, x := range []CorrelatedLink{change(64), change(29), change(299), {Signals: b.Signals, Until: at}, {Until: b.Until}} {
		if v := check(map[string]CorrelatedLink{"a": a, "x": x}); len(v.Findings) != 0 {
			t.Fatal("unsupported evidence", v)
		}
	}
	if v := Correlate("self", at, at, true, links); v == nil || v.State != "check_clock" || len(v.Findings) != 0 {
		t.Fatal("clock", v)
	}
	if Correlate("self", at, at.Add(-time.Nanosecond), false, links) != nil || Correlate("self", at, at.Add(history.Lifetime), false, links) != nil {
		t.Fatal("expired or future sample")
	}
}

func TestCorrelationSilenceNeedsLaterInbound(t *testing.T) {
	at := time.Now().UTC()
	start := at.Add(-15 * time.Second)
	x := CorrelatedLink{Until: at.Add(time.Minute), ReportingUntil: start.Add(-history.MaxLead - time.Second),
		Signals: history.Signals{Inbound: &history.IncomingProof{Start: start, End: at}}}
	check := func(d CorrelatedLink) *Correlations {
		return Correlate("a", at, at, false, map[string]CorrelatedLink{"b": d})
	}
	for _, heartbeat := range []bool{false, true} {
		x.Signals.Inbound.Heartbeat = heartbeat
		v := check(x)
		if v == nil || len(v.Findings) != 1 {
			t.Fatal(v)
		}
		r := v.Findings[0]
		want := "receive_sequence"
		if heartbeat {
			want = "receive_heartbeat"
		}
		if r.Start != x.ReportingUntil || r.End != at || r.Until != x.Until || r.Rule != "R10" || r.Confidence != "low" || len(r.Missing) < 2 || r.Action == "" ||
			len(r.Evidence) != 1 || r.Evidence[0].Target != "b" || r.Evidence[0].Field != want || r.Evidence[0].Start != start {
			t.Fatal(r)
		}
	}
	for _, deadline := range []time.Time{{}, start.Add(-history.MaxLead), start, at.Add(time.Second)} {
		changed := x
		changed.ReportingUntil = deadline
		if len(check(changed).Findings) != 0 {
			t.Fatal("ambiguous reporting deadline", deadline)
		}
	}
	x.ClockWarning = true
	if v := check(x); v.State != "check_clock" || len(v.Findings) != 0 {
		t.Fatal(v)
	}
}
