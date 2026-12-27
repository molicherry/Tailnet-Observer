package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	"github.com/molicherry/Tailnet-Observer/internal/runner"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func wire(t *testing.T, x any) []byte {
	t.Helper()
	b, e := json.Marshal(x)
	if e != nil {
		t.Fatal(e)
	}
	return b
}

// Exercise both authenticated handlers with a real runner cycle and a
// synthetic unavailable control socket. No real host service is contacted.
func TestDashboardManagerRunnerIsolation(t *testing.T) {
	ctx := t.Context()
	m, clock, r := harness(t)
	dash := func(req dashboardRequest) d.Overview {
		t.Helper()
		v, err := m.dashboard(ctx, wire(t, req))
		if err != nil {
			t.Fatal(err)
		}
		return v.(d.Overview)
	}
	if len(dash(dashboardRequest{}).Plans) != 0 {
		t.Fatal("nonempty baseline")
	}
	req := dashboardRequest{Draft: &d.Draft{Node: r.Node, Action: "preflight", Revision: r.Revision}}
	view := dash(req)
	p := view.Plans[0]
	if _, err := m.admin(ctx, wire(t, req)); err == nil {
		t.Fatal("accepted draft on admin channel")
	}
	approve := adminRequest{Decision: &d.Decision{Action: "approve", ID: p.ID, Digest: p.Digest}}
	if _, err := m.admin(ctx, wire(t, approve)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.admin(ctx, wire(t, approve)); err == nil {
		t.Fatal("approved twice")
	}
	handle := m.Runner(r.Node)
	exchanges := 0
	pull := func(ctx context.Context, poll d.Poll) (d.Task, error) {
		v, e := handle(ctx, wire(t, poll))
		if e != nil {
			return d.Task{}, e
		}
		exchanges++
		return v.(d.Task), nil
	}
	calls := 0
	ctl := func(ctx context.Context, x d.Task) (d.Poll, error) {
		calls++
		if x.Plan == nil {
			return d.Poll{Report: r}, nil
		}
		if x.Plan.ID != p.ID || x.Plan.Digest != p.Digest || x.Plan.Phase != "approved" {
			t.Fatal("unapproved task")
		}
		result := x.Plan.Result("completed")
		return d.Poll{Report: r, Last: &result}, nil
	}
	now := func() time.Time { return time.Unix(*clock, 0) }
	if e := runner.Cycle(ctx, r.Node, now, ctl, pull); e != nil {
		t.Fatal(e)
	}
	if calls != 2 || exchanges != 2 || dash(dashboardRequest{}).Plans[0].Phase != "completed" {
		t.Fatal("missing execution or receipt")
	}
	if _, e := m.Draft(ctx, *req.Draft); e == nil {
		t.Fatal("issued faster than the stored replay fence")
	}
	*clock++
	unavailable := errors.New("control socket down")
	if err := runner.Cycle(ctx, r.Node, now, func(context.Context, d.Task) (d.Poll, error) { return d.Poll{}, unavailable }, pull); !errors.Is(err, unavailable) {
		t.Fatal("lost control error")
	}
	n := dash(dashboardRequest{}).Nodes[0]
	if n.State != "unavailable" || n.Counters != nil || n.Endpoint != "" {
		t.Fatal("stale measurements represented as current")
	}
	if _, e := m.Draft(ctx, *req.Draft); e == nil {
		t.Fatal("failed service offered an action")
	}
	admin, e := m.admin(ctx, []byte("{}"))
	if e != nil || len(admin.(State).Audit) != 3 {
		t.Fatal("missing durable decision history")
	}
}

func TestManagerBoundedHistoryAndNodes(t *testing.T) {
	ctx := t.Context()
	m, clock, r := harness(t)
	// The oldest entry may still require a decision. Evict only resolved plans.
	first := proposal(t, m, r, "stop")
	other := r
	other.Node = "other"
	for i := 0; i < d.MaxPlans+6; i++ {
		*clock++
		other.Checked = *clock
		if _, e := m.Poll(ctx, other.Node, d.Poll{Report: other}); e != nil {
			t.Fatal(e)
		}
		p := proposal(t, m, other, "healthcheck")
		if _, e := m.Decide(ctx, d.Decision{Action: "reject", ID: p.ID, Digest: p.Digest}); e != nil {
			t.Fatal(e)
		}
	}
	s := m.View()
	if len(s.Audit) != 96 || len(s.Data.Plans) != d.MaxPlans || s.Data.Plans[0].ID != first.ID || !s.Data.Plans[0].Active() {
		t.Fatal("evicted a live trial or exceeded limit")
	}
	for i := 2; i <= d.MaxNodes; i++ {
		other.Node = fmt.Sprintf("node-%d", i)
		_, err := m.Poll(ctx, other.Node, d.Poll{Report: other})
		if (i == d.MaxNodes) != (err != nil) {
			t.Fatalf("node limit at %d %v", i, err)
		}
	}
	if b := wire(t, m.View()); len(b) > d.MaxWire {
		t.Fatal("normal full state cannot round-trip")
	}
	other.Node = r.Node
	other.Checked = *clock + 31
	if _, err := m.Poll(ctx, r.Node, d.Poll{Report: other}); err == nil {
		t.Fatal("accepted a future report")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := m.Poll(cancelled, r.Node, d.Poll{Report: r}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestLocalOperatorScope(t *testing.T) {
	for _, id := range []string{"0", "00", "0001", "-1", "+1", "1 ", "2147483648", "root"} {
		if _, e := UID(id); e == nil {
			t.Fatalf("accepted %q", id)
		}
	}
	if n, e := UID("10005"); e != nil || n != 10005 {
		t.Fatal("valid service user rejected")
	}
	m, _, r := harness(t)
	self := uint32(os.Geteuid())
	for _, role := range [][3]uint32{{0, 101, 0}, {101, 101, 0}, {101, 102, 101}, {101, 102, 102}, {self, 101, 0}} {
		if e := Serve(t.Context(), m, role[0], role[1], r.Node, role[2]); !errors.Is(e, derpipc.ErrDenied) {
			t.Fatal("role collision")
		}
	}
	for _, args := range [][]string{nil, {"status", "arg"}, {"shutdown"}, {"approve", "not-an-id", strings.Repeat("0", 64)}, {"launch", strings.Repeat("1", 32), strings.Repeat("0", 64)}} {
		if _, e := Command(t.Context(), args); !errors.Is(e, derpipc.ErrDenied) {
			t.Fatal("accepted invalid command")
		}
	}
}

func TestServiceRevisionDriftAndClock(t *testing.T) {
	for _, kind := range []string{"stop", "healthcheck", "start", "unknown-decision", "stale-commit", "not-reached", "bad-receipt"} {
		t.Run(kind, func(t *testing.T) {
			m, now, r := harness(t)
			ctx := t.Context()
			put := func(last *d.Result) {
				t.Helper()
				if _, err := m.Poll(ctx, r.Node, d.Poll{Report: r, Last: last}); err != nil {
					t.Fatal(err)
				}
			}
			action := "stop"
			if kind == "healthcheck" || kind == "not-reached" {
				action = "healthcheck"
			}
			if kind == "start" {
				r.State = "stopped"
				r.Counters = nil
				put(nil)
				action = "start"
			}
			p := proposal(t, m, r, action)
			decide := func(action string) error {
				_, err := m.Decide(ctx, d.Decision{Action: action, ID: p.ID, Digest: p.Digest})
				return err
			}
			if kind == "unknown-decision" {
				if err := decide("publish"); err == nil {
					t.Fatal("unexpected operation")
				}
				if _, err := m.Decide(ctx, d.Decision{Action: "approve", ID: strings.Repeat("x", 32), Digest: p.Digest}); err == nil {
					t.Fatal("approved unrelated plan")
				}
				return
			}
			if err := decide("approve"); err != nil {
				t.Fatal(err)
			}
			want := "failed"
			switch kind {
			case "stop":
				r.Revision = d.Hash("reconfigured")
				put(nil)
				want = "rollback_pending"
			case "start":
				r.State = "running"
				r.Counters = &d.Counters{}
				v := p.Result("awaiting_commit")
				put(&v)
				if err := decide("commit"); err != nil {
					t.Fatal(err)
				}
				r.Revision = d.Hash("reconfigured")
				put(nil)
				want = "reconciling"
			case "healthcheck":
				r.Revision = d.Hash("reconfigured")
				put(nil)
			case "not-reached":
				*now += int64(d.ConfirmationWindow / time.Second)
			case "stale-commit":
				r.State = "stopped"
				r.Counters = nil
				v := p.Result("awaiting_commit")
				put(&v)
				*now += 31
				if err := decide("commit"); err == nil {
					t.Fatal("confirmed stale observation")
				}
				want = "awaiting_commit"
			case "bad-receipt":
				v := p.Result("failed")
				put(&v)
			}
			if got := m.View().Data.Plans[0].Phase; got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
		})
	}
}
