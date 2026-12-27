package manager

import (
	"reflect"
	"sync"
	"testing"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// A stopped remote relay must not stop the local relay or block its checks.
// A report for one site must not resolve the other site's in-flight operation.
func TestIndependentSitesDuringRemoteTrial(t *testing.T) {
	m, now, here := harness(t)
	ctx := t.Context()
	there := here
	there.Node, there.Revision, there.Endpoint = "west", d.Hash("b"), "100.64.0.3:33433"
	there.Counters = &d.Counters{In: 2048, Out: 2048}
	if _, err := m.Poll(ctx, there.Node, d.Poll{Report: there}); err != nil {
		t.Fatal(err)
	}
	remote := proposal(t, m, there, "stop")
	local := proposal(t, m, here, "healthcheck")
	if _, err := m.Decide(ctx, d.Decision{Action: "approve", ID: remote.ID, Digest: local.Digest}); err == nil {
		t.Fatal("accepted another site's digest")
	}
	for _, p := range []d.Plan{remote, local} {
		if _, err := m.Decide(ctx, d.Decision{Action: "approve", ID: p.ID, Digest: p.Digest}); err != nil {
			t.Fatal(err)
		}
	}

	// Both pullers race for work at the same instant, each carrying the
	// unrelated site's acknowledgement. Neither can consume the other's task.
	var wg sync.WaitGroup
	for _, r := range []d.Report{here, there} {
		wg.Go(func() {
			want, other := local, remote
			if r.Node == there.Node {
				want, other = remote, local
			}
			unrelated := other.Result("completed")
			for range 8 {
				next, err := m.Poll(ctx, r.Node, d.Poll{Report: r, Last: &unrelated})
				if err != nil || next == nil || next.Binding != want.Binding || next.Phase != "approved" {
					t.Errorf("unexpected task for %s", r.Node)
					return
				}
			}
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	*now++
	stopped := there
	stopped.State, stopped.Counters, stopped.Since, stopped.Checked = "stopped", nil, 0, *now
	applied := remote.Result("awaiting_commit")
	if _, err := m.Poll(ctx, here.Node, d.Poll{Report: stopped, Last: &applied}); err == nil {
		t.Fatal("local puller reported for the remote relay")
	}
	if task, err := m.Poll(ctx, there.Node, d.Poll{Report: stopped, Last: &applied}); err != nil || task != nil {
		t.Fatal("unexpected decision before confirmation")
	}
	done := local.Result("completed")
	here.Checked = *now
	if task, err := m.Poll(ctx, here.Node, d.Poll{Report: here, Last: &done}); err != nil || task != nil {
		t.Fatal("local check not acknowledged")
	}
	check := func(phase string, remoteReport d.Report) {
		t.Helper()
		v := m.View()
		p := v.active(here.Node)
		left, right := v.node(here.Node), v.node(there.Node)
		if !v.Data.Valid() || len(v.Data.Nodes) != 2 || len(v.Data.Plans) != 2 || p != nil ||
			left == nil || right == nil || !reflect.DeepEqual(left.Report, here) ||
			!reflect.DeepEqual(right.Report, remoteReport) || v.Data.Plans[0].Phase != phase ||
			v.Data.Plans[1].Phase != "completed" {
			t.Fatal("cross-site state change", phase)
		}
	}
	check("awaiting_commit", stopped)
	*now += int64(d.ConfirmationWindow / time.Second)
	here.Checked = *now
	here.Counters = &d.Counters{Sent: 1, Out: 512}
	if _, err := m.Poll(ctx, here.Node, d.Poll{Report: here}); err != nil {
		t.Fatal(err)
	}
	check("rollback_pending", stopped)
	if task, err := m.Poll(ctx, here.Node, d.Poll{Report: here, Last: &applied}); err != nil || task != nil {
		t.Fatal("remote trial affected the healthy local site")
	}
	back := remote.Result("rolled_back")
	there.Checked, there.Since, there.Counters = *now, *now, &d.Counters{}
	if task, err := m.Poll(ctx, there.Node, d.Poll{Report: there, Last: &back}); err != nil || task != nil {
		t.Fatal("remote rollback not accepted")
	}
	check("rolled_back", there)
	v := m.View()
	if len(v.Audit) == 0 || v.Audit[len(v.Audit)-1].Node != there.Node || v.Audit[len(v.Audit)-1].Phase != "rolled_back" {
		t.Fatal("missing remote rollback audit")
	}
}
