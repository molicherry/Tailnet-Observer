package diagnostics

import (
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/history"
)

func TestPresenceLimitedToCurrentEvidence(t *testing.T) {
	at := time.Unix(1000, 0).UTC()
	plus := func(d time.Duration) *time.Time { v := at.Add(d); return &v }
	s := Snapshot{Source: Presence{Node: "a"}, Captured: &at, Received: &at, FreshUntil: plus(time.Minute), ReportingUntil: plus(90 * time.Second), Peers: []Presence{{Node: "b"}, {Node: "c", Expired: true}, {Node: "monitor", Expired: true, Monitor: true}}}
	for _, tc := range []struct {
		d     time.Duration
		state string
		n     int
	}{
		{0, "observed", 2}, {time.Minute, "sample_stale", 0}, {90 * time.Second, "report_silent", 0}} {
		r := Evaluate(s, at.Add(tc.d))
		if r.State != tc.state || len(r.Findings) != tc.n || len(r.Missing) == 0 {
			t.Fatalf("unexpected classification %+v", r)
		}
		if tc.n > 0 {
			f := r.Findings[0]
			if f.Rule != "R15" || f.Source != "a" || f.Target != "c" || f.Action == "" || f.Confidence != "high" || len(f.Evidence) != 1 || f.Version != RuleVersion || f.Until != s.FreshUntil || !r.Findings[1].Monitor {
				t.Fatalf("unexpected evidence %+v", r)
			}
		}
	}
	if r := Evaluate(Snapshot{}, at); r.State != "waiting" || len(r.Findings) > 0 {
		t.Fatal("missing source is not an outage")
	}
	s.Captured = plus(time.Minute)
	if r := Evaluate(s, at); r.State != "check_clock" || len(r.Findings) > 0 {
		t.Fatal("future samples must not establish an expiry")
	}
	s.Captured = &at
	s.Source.Expired = true
	if r := Evaluate(s, at); r.Findings[0].Target != "a" {
		t.Fatal("source expiry was lost")
	}
}

func TestFallbackNeedsTwoIndependentChanges(t *testing.T) {
	at := time.Unix(10000, 0).UTC()
	c := history.Change{From: history.Direct4, To: history.PeerRelay, Previous: at, At: at.Add(time.Second)}
	h := history.Report{Start: at, End: at.Add(time.Hour), Changes: []history.Change{c, c, {From: history.Direct6, To: history.Unknown, Previous: at.Add(2 * time.Second), At: at.Add(3 * time.Second)}, {From: history.Direct6, To: history.DERP, Previous: at.Add(time.Minute), At: at.Add(2 * time.Minute)}}}
	if RepeatedFallback("a", "b", false, h) != nil {
		t.Fatal("duplicate/unknown/gap counted")
	}
	h.Changes = append(h.Changes, history.Change{From: history.Direct6, To: history.DERP, Previous: at.Add(3 * time.Minute), At: at.Add(3*time.Minute + time.Second)})
	h.Limited = true
	f := RepeatedFallback("a", "b", true, h)
	if f == nil || f.Rule != "R02" || !f.Monitor || len(f.Evidence) != 2 || f.Missing[3] != "partial_history" || f.Confidence != "medium" || f.Source != "a" || f.Target != "b" || f.Until != nil {
		t.Fatalf("unexpected finding %+v", f)
	}
}
