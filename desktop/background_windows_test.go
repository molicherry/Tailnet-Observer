package main

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
)

func handoffFixture(t *testing.T) (*Desktop, *observation, *atomic.Int32) {
	t.Helper()
	o := &observation{state: controlState{state: "Running", node: "lab-node", profile: "lab-profile", links: &linkSample{feed: true}}}
	o.state.prefs.unattended = true
	o.state.links.frame.Source = "lab"
	count := new(atomic.Int32)
	done, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	o.monitor = &monitorChild{owner: o.state, done: make(chan struct{}), cancel: func() { count.Add(1); cancel() }}
	go func() { <-done.Done(); close(o.monitor.done) }()
	m := &desktopMonitor{child: o.monitor, status: MonitorView{State: "running", Registration: "approved"}}
	return &Desktop{monitor: m}, o, count
}

func TestSyncHandoffNeedsExactPassiveWriter(t *testing.T) {
	for _, mode := range []string{"eligible", "existing-service", "different-identity", "missing-feed", "interactive",
		"different-child", "probing", "failed-approval", "unhealthy", "stopping"} {
		t.Run(mode, func(t *testing.T) {
			d, o, count := handoffFixture(t)
			v := wc.View{State: wc.Absent}
			switch mode {
			case "existing-service":
				v.State = wc.Stopped
			case "different-identity":
				o.state.node = "other-node"
			case "missing-feed":
				o.state.links.feed = false
			case "interactive":
				o.state.prefs.unattended = false
			case "different-child":
				d.monitor.child = &monitorChild{owner: o.state}
			case "probing":
				d.monitor.child.probing = true
			case "failed-approval":
				d.monitor.status.Registration = "rejected"
			case "unhealthy":
				d.monitor.status.State = "delayed"
			case "stopping":
				d.monitor.status.State = "stopping"
			}
			a := d.backgroundOptions(o, v, false)
			if slices.Contains(a, "background-switch") != (mode == "eligible") || slices.Contains(a, "background-enable") || count.Load() != 0 {
				t.Fatal("inspection changed the task or offered an unverified switch")
			}
		})
	}
}

func TestSyncHandoffUnchangedWriterCanOnlyStopOnce(t *testing.T) {
	d, o, count := handoffFixture(t)
	m := d.monitor
	if !m.transferEligible(o, wc.View{State: wc.Absent}) {
		t.Fatal("missing initial handoff choice")
	}
	m.status.State = "gap"
	if m.pauseForTransfer(o) || count.Load() != 0 {
		t.Fatal("stale choice interrupted an unhealthy writer")
	}
	m.status.State = "running"
	var group sync.WaitGroup
	var success atomic.Int32
	for range 16 {
		group.Go(func() {
			if m.pauseForTransfer(o) {
				success.Add(1)
			}
		})
	}
	group.Wait()
	if count.Load() != 1 || success.Load() != 1 || m.status.State != "stopping" {
		t.Fatal("concurrent confirmations must have a single winner")
	}
}

func TestExplicitBackgroundActions(t *testing.T) {
	for _, tt := range []struct {
		state               string
		auto, idle, desktop bool
		actions             []string
	}{
		{wc.Absent, false, true, true, []string{"background-enable"}},
		{wc.Absent, false, false, true, nil},
		{wc.Approved, true, true, false, []string{"background-pause", "background-remove"}},
		{wc.CheckingCore, true, true, false, []string{"background-pause", "background-remove"}},
		{wc.CheckingFeed, true, true, false, []string{"background-pause", "background-remove"}},
		{wc.CheckingReceiver, true, true, false, []string{"background-pause", "background-remove"}},
		{wc.CheckingCore, false, false, false, []string{"background-pause", "background-remove"}},
		{wc.Pending, true, true, false, []string{"background-compare", "background-pause", "background-remove"}},
		{wc.Stopped, false, true, true, []string{"background-resume", "background-remove"}},
		{wc.Stopped, false, false, true, []string{"background-remove"}},
		{wc.Rejected, true, true, false, []string{"background-remove"}},
		{wc.Stale, true, true, false, []string{"background-pause", "background-remove"}},
		{wc.Unavailable, false, true, false, nil},
		{"unknown", false, true, false, nil},
	} {
		v := wc.View{State: tt.state, Automatic: tt.auto}
		if desktopAllowed(v) != tt.desktop || !slices.Equal(backgroundActions(v, true, tt.idle), tt.actions) {
			t.Errorf("unexpected actions for %s: desktop=%v actions=%v", tt.state, desktopAllowed(v), backgroundActions(v, true, tt.idle))
		}
	}
	if len(backgroundActions(wc.View{State: wc.Absent}, false, true)) != 0 {
		t.Fatal("unverified enrollment")
	}
}

func TestOfflineBackgroundControlsGrantNoDesktopControls(t *testing.T) {
	d := Desktop{monitor: &desktopMonitor{}}
	if d.backgroundPanel(wc.View{State: wc.Absent}) != nil || d.last != nil {
		t.Fatal("new authority without service")
	}
	p := d.backgroundPanel(wc.View{State: wc.Waiting, Automatic: true})
	if p == nil || p.Revision == "" || d.last == nil || d.last.canStart || d.last.state.view() != nil || slices.Contains(p.Actions, "background-enable") {
		t.Fatal("offline launch grant")
	}
}
func TestBackgroundReadinessRequiresVerifiedCore(t *testing.T) {
	d := Desktop{monitor: &desktopMonitor{}, last: &observation{canStart: true}}
	s := &d.last.state
	verify := func(reason string) {
		t.Helper()
		v := d.backgroundPanel(wc.View{State: wc.Absent})
		if v == nil || v.Requires != reason || slices.Contains(v.Actions, "background-enable") != (reason == "") {
			t.Fatalf("readiness=%q", reason)
		}
	}
	verify("offline")
	s.state = "Running"
	verify("unknown")
	s.links = &linkSample{}
	verify("unknown")
	s.links.frame.Source = "lab"
	verify("core")
	s.links.feed = true
	verify("unattended")
	s.prefs.unattended = true
	verify("")
	if backgroundRequirement(d.last, false) != "foreground" {
		t.Fatal("duplicate collector allowed")
	}
	s.links.feed = false
	v := d.backgroundPanel(wc.View{State: wc.Waiting, Automatic: true})
	if v.Requires != "" || !slices.Contains(v.Actions, "background-pause") {
		t.Fatal("missing local controls")
	}
}
