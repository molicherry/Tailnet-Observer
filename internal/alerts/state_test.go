package alerts

import (
	"errors"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"testing"
	"time"
)

func TestAlertLifecycleAndWatch(t *testing.T) {
	s := Initial()
	now := time.Now().UTC().Truncate(time.Second)
	id := Subject("observer", "one")
	if !s.Valid() || s.Policy.Reporting(id, now.Add(-time.Hour), now, 30) != nil {
		t.Fatal("default watch")
	}
	policy := Defaults()
	policy.Watch = []string{id}
	if err := s.Configure(now, s.Revision, policy); err != nil {
		t.Fatal(err)
	}
	last := now.Add(-2 * time.Minute)
	if policy.Reporting(id, time.Time{}, now, 30) != nil || policy.Reporting(id, last, now, 60).Trigger {
		t.Fatal("missing or premature")
	}
	c := policy.Reporting(id, last, now, 30)
	run := func(at time.Time, list ...Check) Result {
		t.Helper()
		r, err := s.Apply(at, s.Revision, list)
		if err != nil || !s.Valid() {
			t.Fatal(s, err)
		}
		return r
	}
	if r := run(now, *c); len(r.Notices) != 1 || r.Notices[0].State != "opened" {
		t.Fatal(r)
	}
	if r := run(now, *c); len(r.Notices) != 0 || len(s.Open) != 1 {
		t.Fatal("repeated tick")
	}
	later := now.Add(2 * time.Minute)
	if r := run(later); len(r.Notices) > 0 || len(s.Open) != 1 || s.Open[0].Latest.Expires >= later.UnixMilli() {
		t.Fatal("expired evidence recovered")
	}
	event := s.Open[0]
	if s.Act(later, event.ID, event.Revision, "mute_day") != nil || s.Act(later, event.ID, event.Revision, "ack") != ErrConflict {
		t.Fatal("stale revision")
	}
	if r := run(later, *policy.Reporting(id, later, later, 30)); len(r.Notices) != 0 || len(s.Open) != 0 || len(s.Archive) != 1 || s.Archive[0].Reason != "recovered" {
		t.Fatal("muted recovery")
	}
	if s.Act(later, event.ID, 2, "ack") != ErrConflict {
		t.Fatal("closed action")
	}
	later = later.Add(3 * time.Minute)
	run(later, *policy.Reporting(id, now, later, 30))
	if len(s.Open) != 1 || s.Open[0].ID == event.ID || s.Open[0].MutedUntil != 0 || s.Act(later, s.Open[0].ID, 1, "ack") != nil {
		t.Fatal("stale snooze")
	}
	if s.Configure(later, s.Revision, Defaults()) != nil || !s.Valid() || len(s.Open) > 0 || s.Archive[0].Reason != "configured" {
		t.Fatal("policy masqueraded as recovery")
	}
	run(later.Add(Retention + time.Second))
	if len(s.Archive) > 0 {
		t.Fatal("retention")
	}
}

func TestAlertDirectionRequiresActualProof(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	s := Initial()
	id := Subject("a", "b")
	e := &history.AlertEvidence{Path: history.Direct4, At: now, RTTFrom: now.Add(-2 * time.Minute), MinUS: 110000, MaxUS: 130000, BaselineUS: 45000, LossFrom: now.Add(-time.Minute), Positions: 200, Missing: 4, SwitchFrom: now.Add(-90 * time.Second), Switches: 3}
	tick := func(sig history.Signals) Result {
		t.Helper()
		list := s.Policy.Direction(id, sig, e.At.Add(time.Minute), s.Active())
		r, err := s.Apply(e.At, s.Revision, list)
		if err != nil || !s.Valid() {
			t.Fatal(s, err)
		}
		return r
	}
	sig := history.Signals{Alert: e}
	if r := tick(sig); len(s.Open) != 3 || len(r.Notices) != 3 {
		t.Fatal(s, r)
	}
	e.At = now.Add(30 * time.Second)
	e.BaselineUS = 200000
	e.MinUS, e.MaxUS = 45000, 130000
	e.Switches = 0
	e.Missing = 0
	if r := tick(sig); len(s.Open) != 1 || len(r.Notices) != 2 || s.Open[0].Rule != Latency || s.Open[0].Latest.Reference != 45000 {
		t.Fatal("baseline drift or partial recovery", s)
	}
	e.At = e.At.Add(time.Second)
	e.MaxUS = 90000
	tick(sig)
	if len(s.Open) > 0 {
		t.Fatal("recovery")
	}
	e = &history.AlertEvidence{Chain: Subject("run"), Path: history.DERP, At: now.Add(time.Minute), StableFrom: now}
	sig = history.Signals{Alert: e}
	if r := tick(sig); len(r.Notices) != 0 {
		t.Fatal("initial negotiation")
	}
	sig.Fallback = &history.SustainedFallback{Direct: now.Add(-time.Second), FirstRelay: now, LastRelay: e.At}
	if r := tick(sig); len(r.Notices) != 1 || s.Open[0].Rule != Fallback {
		t.Fatal("missing sustained fallback")
	}
	sig.Fallback = nil
	e.StableFrom, e.At = now.Add(time.Second), now.Add(2*time.Minute)
	tick(sig)
	if s.Open[0].Latest.Value != 120 {
		t.Fatal("lost continuous suffix")
	}
	e.Chain = Subject("restart")
	e.At = now.Add(140 * time.Second)
	tick(sig)
	if s.Open[0].Latest.Value != 120 {
		t.Fatal("bridged restart")
	}
	e.Chain = Subject("run")
	e.StableFrom, e.At = now.Add(3*time.Minute), now.Add(4*time.Minute)
	tick(sig)
	if s.Open[0].Latest.Value != 120 {
		t.Fatal("bridged gap")
	}
	e.Path = history.Direct6
	tick(sig)
	if len(s.Open) != 0 || len(s.Archive) != 4 {
		t.Fatal(s)
	}
}

func TestAlertReplacementDoesNotReuseBaselineOrAcknowledgement(t *testing.T) {
	for _, kind := range []string{"restart", "gap", "family"} {
		t.Run(kind, func(t *testing.T) {
			s := Initial()
			at := time.Now().UTC().Truncate(time.Second)
			e := &history.AlertEvidence{At: at, RTTFrom: at.Add(-time.Minute), Path: history.Direct4, Chain: Subject("boot"), BaselineUS: 40000, MinUS: 110000, MaxUS: 120000}
			apply := func() Result {
				t.Helper()
				c := s.Policy.Direction(Subject("a", "b"), history.Signals{Alert: e}, e.At.Add(time.Minute), s.Active())
				r, err := s.Apply(e.At, s.Revision, c)
				if err != nil || !s.Valid() {
					t.Fatal(err, s)
				}
				return r
			}
			apply()
			if len(s.Open) != 1 || s.Act(at, s.Open[0].ID, 1, "ack") != nil {
				t.Fatal(s)
			}
			switch kind {
			case "restart":
				e.Chain = Subject("new boot")
			case "gap":
				e.RTTFrom = at.Add(time.Second)
			case "family":
				e.Path = history.Direct6
			}
			e.At, e.BaselineUS = at.Add(90*time.Second), 0
			if r := apply(); len(r.Notices) != 0 || len(s.Open) != 1 || s.Open[0].Latest.Through != at.UnixMilli() {
				t.Fatal("missing baseline used", s)
			}
			e.BaselineUS = 50000
			r := apply()
			if len(s.Archive) != 1 || s.Archive[0].Reason != "replaced" || s.Archive[0].Resolution != nil || len(s.Open) != 1 || s.Open[0].Ack != 0 || s.Open[0].Latest.Reference != 50000 ||
				len(r.Notices) != 1 || r.Notices[0].State != "opened" {
				t.Fatal(r, s)
			}
			e.At, e.BaselineUS, e.Chain = e.At.Add(10*time.Second), 95000, Subject("last boot")
			if r := apply(); len(r.Notices) > 0 || len(s.Open) > 0 || len(s.Archive) != 2 || s.Archive[0].Reason != "replaced" {
				t.Fatal("false recovery", r, s)
			}
		})
	}
}

func TestAlertThresholdsAndLimit(t *testing.T) {
	s := Initial()
	now := time.Now().UTC().Truncate(time.Second)
	id := Subject("source")
	for _, v := range []int64{0, 29, 91} {
		p := Defaults()
		p.DERPSeconds = v
		if s.Configure(now, 1, p) == nil {
			t.Fatal("threshold")
		}
	}
	if c := s.Policy.KeyHealth(id, now, now.Add(time.Minute), time.Time{}, false); c != nil {
		t.Fatal("no expiry data")
	}
	if c := s.Policy.KeyHealth(id, now, now.Add(time.Minute), now.Add(8*24*time.Hour), false); c.Trigger {
		t.Fatal("early expiry")
	}
	var list []Check
	for i := 0; i <= Capacity; i++ {
		list = append(list, *s.Policy.KeyHealth(Subject(id, string(rune(i+1))), now, now.Add(time.Minute), time.Time{}, true))
	}
	if _, err := s.Apply(now, 1, []Check{list[0], list[0]}); !errors.Is(err, ErrInvalid) {
		t.Fatal("duplicate accepted")
	}
	r, err := s.Apply(now, 1, list)
	if err != nil || !r.Limited || len(s.Open) != Capacity || !s.Valid() || len(r.Notices) != 1 || r.Notices[0].Count != Capacity {
		t.Fatal("missing bound", r, err)
	}
}
