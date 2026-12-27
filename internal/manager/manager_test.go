package manager

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func harness(t *testing.T) (*Manager, *int64, d.Report) {
	t.Helper()
	n := int64(1000)
	m := &Manager{now: func() time.Time { return time.Unix(n, 0) }, save: func(context.Context, State) error { return nil }}
	r := d.Report{Node: "primary", Version: d.Version, Revision: d.Hash("a"), State: "running", Endpoint: "100.64.0.2:33433", Since: n, Counters: &d.Counters{}, Checked: n}
	if _, err := m.Poll(t.Context(), r.Node, d.Poll{Report: r}); err != nil {
		t.Fatal(err)
	}
	return m, &n, r
}
func proposal(t *testing.T, m *Manager, r d.Report, action string) d.Plan {
	t.Helper()
	v, e := m.Draft(t.Context(), d.Draft{Node: r.Node, Revision: r.Revision, Action: action})
	if e != nil {
		t.Fatal(e)
	}
	return v.Plans[len(v.Plans)-1]
}
func TestDecisionAndRunnerIsolation(t *testing.T) {
	m, clock, r := harness(t)
	p := proposal(t, m, r, "stop")
	ctx := t.Context()
	dec := d.Decision{Action: "approve", ID: p.ID, Digest: p.Digest}
	call := func(op string) {
		t.Helper()
		dec.Action = op
		if _, err := m.Decide(ctx, dec); err == nil {
			t.Fatal("unauthorized decision", op)
		}
	}
	call("commit")
	b, err := json.Marshal(adminRequest{Decision: &dec})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.dashboard(ctx, b); err == nil {
		t.Fatal("admin payload accepted by Server socket")
	}
	if _, err := m.Runner(r.Node)(ctx, b); err == nil {
		t.Fatal("decision through runner")
	}
	if _, e := m.Poll(ctx, "another", d.Poll{Report: r}); e == nil {
		t.Fatal("runner spoofing")
	}
	if plan, err := m.Poll(ctx, r.Node, d.Poll{Report: r}); err != nil || plan != nil {
		t.Fatal("unapproved deployment")
	}
	dec.Digest = d.Hash("replacement")
	call("approve")
	dec.Digest = p.Digest
	if _, err := m.Decide(ctx, dec); err != nil {
		t.Fatal(err)
	}
	call("approve")
	call("commit")
	next, e := m.Poll(ctx, r.Node, d.Poll{Report: r})
	if e != nil || next == nil || !next.Live(*clock) {
		t.Fatal("no approved task")
	}
	done := next.Result("completed")
	if next, e = m.Poll(ctx, r.Node, d.Poll{Report: r, Last: &done}); e != nil || next == nil || next.Phase != "approved" {
		t.Fatal("skipped commit")
	}
	*clock++
	r.State = "stopped"
	r.Counters = nil
	r.Checked = *clock
	applied := next.Result("awaiting_commit")
	if next, e = m.Poll(ctx, r.Node, d.Poll{Report: r, Last: &applied}); e != nil || next != nil {
		t.Fatal("premature task")
	}
	if _, e = m.Decide(ctx, dec); e != nil {
		t.Fatal(e)
	}
	call("commit")
	next, e = m.Poll(ctx, r.Node, d.Poll{Report: r})
	if e != nil || next == nil || next.Phase != "confirming" {
		t.Fatal("commit not delivered")
	}
	next, e = m.Poll(ctx, r.Node, d.Poll{Report: r, Last: &done})
	if e != nil || next != nil || m.View().Data.Plans[0].Phase != "completed" {
		t.Fatal("no completion")
	}
	call("approve")
}
func TestExpiredChangedAndUnsaved(t *testing.T) {
	for _, mode := range []string{"expired", "stale", "reconfigured", "store"} {
		t.Run(mode, func(t *testing.T) {
			m, n, r := harness(t)
			p := proposal(t, m, r, "stop")
			switch mode {
			case "expired":
				*n = p.Expires
			case "stale":
				*n += 46
			case "reconfigured":
				r.Revision = d.Hash("new")
				if _, e := m.Poll(t.Context(), r.Node, d.Poll{Report: r}); e != nil {
					t.Fatal(e)
				}
			case "store":
				m.save = func(context.Context, State) error { return errors.New("storage full") }
			}
			if _, e := m.Decide(t.Context(), d.Decision{Action: "approve", ID: p.ID, Digest: p.Digest}); e == nil || m.View().Data.Plans[0].Approved != 0 {
				t.Fatal("approved invalid plan")
			}
		})
	}
}
func TestDraftExclusion(t *testing.T) {
	m, _, r := harness(t)
	var wg sync.WaitGroup
	var count atomic.Int32
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := m.Draft(t.Context(), d.Draft{Node: r.Node, Revision: r.Revision, Action: "healthcheck"}); e == nil {
				count.Add(1)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal("overlapping drafts")
	}
	if _, e := m.dashboard(t.Context(), []byte(`{"draft":{"node":"a","action":"shell","revision":"`+strings.Repeat("0", 64)+`"}}`)); e == nil {
		t.Fatal("raw action")
	}
}
