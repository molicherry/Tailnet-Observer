package derp

import (
	"encoding/json"
	"strings"
	"testing"
)

// The receiver, local CLI and remote pull process must all derive the same
// digest from the immutable part of a proposal. Approval is a separate event.
func fixturePlan() Plan {
	b := Binding{
		Draft: Draft{Node: "east-2", Action: "stop", Revision: strings.Repeat("a", 64)},
		ID:    strings.Repeat("1", 32), Version: Version, Issued: 1600000000, Expires: 1600000600,
	}
	return Plan{Binding: b, Digest: Hash(b), Phase: "approved", Approved: b.Issued + 1, Deadline: b.Issued + 301}
}

func TestImmutableBindingAndTimeLimits(t *testing.T) {
	p := fixturePlan()
	raw, err := json.Marshal(p.Binding)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"node":"east-2","action":"stop","revision":"` + p.Revision +
		`","id":"` + p.ID + `","version":"observer-private-1","issued":1600000000,"expires":1600000600}`
	if string(raw) != want || !Digest(p.Digest) || Hash(make(chan struct{})) != "" {
		t.Fatal("unexpected signed fields")
	}
	if !p.Valid() || p.Live(p.Approved-1) || !p.Live(p.Approved) || !p.Live(p.Deadline-1) || p.Live(p.Deadline) {
		t.Fatal("invalid trial boundaries")
	}
	receipt := p.Result("awaiting_commit")
	if !receipt.Matches(p) || receipt.Phase != "awaiting_commit" {
		t.Fatal("receipt binding")
	}
	for name, edit := range map[string]func(*Plan){
		"other target":     func(q *Plan) { q.Node = "west" },
		"other action":     func(q *Plan) { q.Action = "start" },
		"other revision":   func(q *Plan) { q.Revision = strings.Repeat("b", 64) },
		"other request":    func(q *Plan) { q.ID = strings.Repeat("2", 32) },
		"digest":           func(q *Plan) { q.Digest = Hash("different") },
		"unknown phase":    func(q *Plan) { q.Phase = "force" },
		"approval early":   func(q *Plan) { q.Approved -= 2; q.Deadline -= 2 },
		"approval expired": func(q *Plan) { q.Approved = q.Expires; q.Deadline = q.Approved + 300 },
		"extended trial":   func(q *Plan) { q.Deadline++ },
		"short trial":      func(q *Plan) { q.Deadline-- },
		"version":          func(q *Plan) { q.Version = "other"; q.Digest = Hash(q.Binding) },
		"expiry":           func(q *Plan) { q.Expires++; q.Digest = Hash(q.Binding) },
		"invalid id":       func(q *Plan) { q.ID = ""; q.Digest = Hash(q.Binding) },
		"unknown action":   func(q *Plan) { q.Action = "restart"; q.Digest = Hash(q.Binding) },
	} {
		q := p
		edit(&q)
		if q.Valid() || q.Live(p.Approved) {
			t.Errorf("accepted %s", name)
		}
		if (q.Digest != p.Digest || q.ID != p.ID) && receipt.Matches(q) {
			t.Errorf("reused receipt for %s", name)
		}
	}
}

func TestOnlyApprovedAndConfirmingAreDeliverable(t *testing.T) {
	for _, phase := range []string{"awaiting_approval", "approved", "awaiting_commit", "confirming", "completed", "cancelled", "failed", "rollback_pending", "reconciling", "rolled_back"} {
		p := fixturePlan()
		p.Phase = phase
		now := p.Approved
		if phase == "awaiting_approval" || phase == "cancelled" {
			if p.Valid() {
				t.Errorf("%s contains approval", phase)
			}
			p.Approved, p.Deadline = 0, 0
		}
		deliver := phase == "approved" || phase == "confirming"
		active := deliver || phase == "awaiting_approval" || phase == "awaiting_commit" || phase == "rollback_pending" || phase == "reconciling"
		if !p.Valid() || p.Live(now) != deliver || p.Active() != active {
			t.Errorf("incorrect %s semantics", phase)
		}
	}
}

func TestOnlyKnownRelayCommandsAndPrivateReports(t *testing.T) {
	if !Name("a"+strings.Repeat("b", 39)) || !Changes("start") || !Changes("stop") || Changes("healthcheck") {
		t.Fatal("relay contract")
	}
	for _, bad := range []string{"", "-a", "1", "/var/tmp", "a b", "east_1", "A", "site:443", strings.Repeat("x", 41)} {
		if Name(bad) {
			t.Errorf("invalid logical name %q", bad)
		}
	}
	p := fixturePlan()
	base := Report{Node: p.Node, Version: Version, Revision: p.Revision, State: "running", Since: p.Issued, Checked: p.Issued, Endpoint: "100.64.0.10:33433", Counters: &Counters{}}
	for state, actions := range map[string]string{"running": "preflight healthcheck stop", "stopped": "preflight start", "unavailable": "", "login": "preflight", "conflict": "preflight", "unverified": "preflight"} {
		r := base
		r.State = state
		if state != "running" {
			if r.Valid() {
				t.Errorf("retained live counters for %s", state)
			}
			r.Counters = nil
			r.Since = 0
			if state != "stopped" {
				r.Endpoint = ""
			}
		}
		if !r.Valid() {
			t.Errorf("rejected %s", state)
		}
		for _, a := range []string{"start", "stop", "preflight", "healthcheck", "approve", "exec", "login", "delete"} {
			if r.Allows(a) != strings.Contains(" "+actions+" ", " "+a+" ") {
				t.Errorf("wrong permission for %s %s", state, a)
			}
		}
	}
	for _, bad := range []string{"", "0.0.0.0:33433", "127.0.0.1:33433", "192.0.2.12:33433", "100.64.0.10:0", "[::ffff:100.64.0.10]:33433", "host:33433"} {
		r := base
		r.Endpoint = bad
		if r.Valid() || r.Allows("stop") {
			t.Errorf("accepted %q", bad)
		}
	}
	for name, edit := range map[string]func(*Report){
		"missing counters": func(r *Report) { r.Counters = nil },
		"negative bytes":   func(r *Report) { r.Counters = &Counters{In: -1} },
		"missing start":    func(r *Report) { r.Since = 0 },
		"invalid revision": func(r *Report) { r.Revision = "" },
		"unknown":          func(r *Report) { r.State = "healthy" },
	} {
		r := base
		edit(&r)
		if r.Valid() {
			t.Errorf("accepted %s", name)
		}
	}
	row := Node{Report: base, Seen: p.Issued}
	v := Overview{Nodes: []Node{row}, Plans: []Plan{p}, Now: p.Issued}
	if !v.Valid() {
		t.Fatal("valid overview rejected")
	}
	v.Nodes = append(v.Nodes, row)
	if v.Valid() {
		t.Error("duplicate relay")
	}
	v.Nodes = nil
	if v.Valid() {
		t.Error("orphan plan")
	}
	v.Nodes = []Node{row}
	v.Plans = nil
	for i := 0; i <= MaxPlans; i++ {
		v.Plans = append(v.Plans, p)
	}
	if v.Valid() {
		t.Error("unbounded history")
	}
}
