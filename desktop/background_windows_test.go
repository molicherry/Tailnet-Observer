package main

import (
	"slices"
	"testing"

	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
)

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
