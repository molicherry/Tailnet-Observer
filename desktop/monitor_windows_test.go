package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/ipn"
)

func TestReceiverVersionRequiresCompleteLiveReceipt(t *testing.T) {
	c := &monitorChild{}
	m := &desktopMonitor{child: c, status: MonitorView{State: "starting", Registration: "unknown"}}
	if m.event(c, windowsfull.MonitorReceipt) || !m.event(c, windowsfull.MonitorApproved) {
		t.Fatal("accepted a version before approval")
	}
	for i, b := range windowsfull.ReceiptFrame("24e") {
		if !m.event(c, b) || i < windowsfull.ReceiptSize-1 && (m.status.ServerVersion != "" || m.status.Receipt != nil) {
			t.Fatal("partial frame was treated as a complete receipt")
		}
	}
	if m.status.ServerVersion != "24e" || m.status.Receipt == nil || m.event(&monitorChild{}, windowsfull.MonitorAcknowledged) {
		t.Fatal("version was not bound to current child")
	}
	if !m.event(c, windowsfull.MonitorAcknowledged) || m.status.ServerVersion != "" {
		t.Fatal("did not clear a version after an unversioned ACK")
	}
	for _, b := range windowsfull.ReceiptFrame("24f") {
		if !m.event(c, b) {
			t.Fatal("new version rejected")
		}
	}
	if m.status.ServerVersion != "24f" || !m.event(c, windowsfull.MonitorDenied) || m.status.ServerVersion != "" || m.event(c, windowsfull.MonitorReceipt) {
		t.Fatal("denied session retained a version")
	}
}

func TestExcludedPeerKeepsApprovedWriter(t *testing.T) {
	c := &monitorChild{probing: true}
	m := &desktopMonitor{child: c, status: MonitorView{State: "starting", Registration: "unknown"}}
	if !m.event(c, windowsfull.MonitorProbeExcluded) || c.probing || !m.status.ProbeExcluded || m.event(c, windowsfull.MonitorProbeExcluded) {
		t.Fatal("unbound or duplicate exclusion")
	}
	if !m.event(c, windowsfull.MonitorApproved) || !m.event(c, windowsfull.MonitorAcknowledged) || m.status.State != "running" || m.status.Receipt == nil || !m.status.ProbeExcluded || c.probing {
		t.Fatal("passive monitoring did not resume")
	}
}

func TestMonitorStartsOnlyAfterFreshConfirmation(t *testing.T) {
	for _, reason := range []string{"cancel", "different-node", "other-profile", "stopped", "expired", "disabled", "not-offered", "read-denied", "stale", "not-running", "closed"} {
		t.Run(reason, func(t *testing.T) {
			d, api, revision := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
			started := make(chan struct{}, 1)
			d.monitor = &desktopMonitor{start: func(ctx context.Context, owner controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
				started <- struct{}{}
				return nil
			}}
			if reason != "not-offered" {
				if reason == "not-running" {
					d.last.state.state = "Stopped"
				}
				v := d.monitorView()
				if reason == "not-running" && v != nil {
					t.Fatal("start offered while stopped")
				}
			}
			switch reason {
			case "cancel":
				api.reject = true
			case "different-node":
				api.state.node = "another"
			case "other-profile":
				api.state.profile = "another"
			case "stopped":
				api.state.state = "Stopped"
			case "expired":
				v := d.last
				api.atPrompt = func() { v.at = time.Now().Add(-2 * time.Minute) }
			case "disabled":
				d.monitor = nil
			case "read-denied":
				api.denied = true
			case "stale":
				revision += "other"
			case "closed":
				d.stop(t.Context())
			}
			if d.Control("monitor-start", revision) == "monitoring" || api.writes != 0 || api.loginCalls != 0 || api.logoutCalls != 0 {
				t.Fatal("unexpected start or VPN edit")
			}
			d.stop(t.Context())
			if len(started) != 0 {
				t.Fatal("invoked collector")
			}
		})
	}
}

func TestMonitorCanStopWithUnavailableVPN(t *testing.T) {
	d, api, v := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
	events := make(chan func(byte) bool, 1)
	d.monitor = &desktopMonitor{start: func(ctx context.Context, owner controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
		events <- report
		<-ctx.Done()
		return ctx.Err()
	}}
	if view := d.monitorView(); view.Action != "monitor-start" || view.State != "stopped" || view.Revision != v {
		t.Fatal("initial status")
	}
	if d.Control("monitor-start", v) != "monitoring" || d.Control("monitor-start", v) != "refresh" {
		t.Fatal("start and replay")
	}
	var event func(byte) bool
	select {
	case event = <-events:
	case <-time.After(3 * time.Second):
		t.Fatal("monitor worker missing")
	}
	if event(windowsfull.MonitorAcknowledged) || event('?') {
		t.Fatal("receipt before approval")
	}
	var first *monitorChild
	for _, p := range []struct {
		code                byte
		state, registration string
		ack                 bool
	}{
		{windowsfull.MonitorPending, "waiting", "pending", false},
		{windowsfull.MonitorApproved, "running", "approved", false},
		{windowsfull.MonitorGap, "gap", "approved", false},
		{windowsfull.MonitorAcknowledged, "running", "approved", true},
		{windowsfull.MonitorDelayed, "delayed", "approved", true},
		{windowsfull.MonitorDenied, "paused", "rejected", true},
		{windowsfull.MonitorGap, "paused", "rejected", true},
	} {
		if !event(p.code) {
			t.Fatal("status rejected")
		}
		d.preview(t.Context(), Network{State: "Running"})
		r := d.monitorView()
		if r.State != p.state || r.Registration != p.registration || (r.Receipt != nil) != p.ack || r.Action != "monitor-stop" {
			t.Fatalf("event %c projected incorrectly", p.code)
		}
		raw, err := json.Marshal(r)
		if err != nil || strings.Contains(string(raw), "private") {
			t.Fatal("leaked monitor identity")
		}
		first = d.last.monitor
	}
	reads := api.reads
	api.denied = true
	report, err := d.withoutService("unavailable")
	if err != nil || report.Monitor == nil || report.Monitor.State != "detached" || report.Monitor.Receipt != nil || report.Controls != nil {
		t.Fatal("offline stop not available")
	}
	api.reject = true
	if d.Control("monitor-stop", report.Monitor.Revision) != "cancelled" {
		t.Fatal("cancelled stop")
	}
	api.reject = false
	report, err = d.withoutService("unavailable")
	if err != nil || d.Control("monitor-stop", report.Monitor.Revision) != "stopping" {
		t.Fatal("stop failed")
	}
	select {
	case <-first.done:
	case <-time.After(3 * time.Second):
		t.Fatal("child did not exit")
	}
	if api.reads != reads || api.writes != 0 || api.loginCalls != 0 || api.logoutCalls != 0 || d.monitor.halt(first) || event(windowsfull.MonitorApproved) {
		t.Fatal("changed VPN or stale child")
	}
	api.denied = false
	d.preview(t.Context(), Network{State: "Running"})
	if r := d.monitorView(); r.State != "stopped" || r.Registration != "unknown" || r.Receipt != nil || r.Action != "monitor-start" {
		t.Fatal("stale status")
	}
	if !d.monitor.launch(d.ctx, api.state, windowsfull.MonitorTarget{}) || d.monitor.halt(first) {
		t.Fatal("old stop can terminate newer collector")
	}
	d.stop(t.Context())
}

func TestMonitorConcurrentStatusAndShutdown(t *testing.T) {
	d, api, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
	ready := make(chan struct{})
	d.monitor = &desktopMonitor{start: func(ctx context.Context, owner controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
		if !report(windowsfull.MonitorBuffering) {
			return errMonitor
		}
		close(ready)
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				for range 35 {
					report(windowsfull.MonitorDelayed)
					report(windowsfull.MonitorAcknowledged)
				}
			})
		}
		wg.Wait()
		<-ctx.Done()
		return ctx.Err()
	}}
	if !d.monitor.launch(d.ctx, api.state, windowsfull.MonitorTarget{}) {
		t.Fatal("not started")
	}
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("collector failed to enter buffering")
	}
	for range 25 {
		if d.monitor.launch(d.ctx, api.state, windowsfull.MonitorTarget{}) {
			t.Fatal("second launch")
		}
		v := d.monitorView()
		if v.Action != "monitor-stop" {
			t.Fatal("lost child lifetime")
		}
	}
	d.stop(t.Context())
	select {
	case <-d.monitor.exited():
	default:
		t.Fatal("child still running")
	}
}

func TestMonitorTerminalStateAndNewOwner(t *testing.T) {
	for _, tc := range []struct {
		name         string
		event        byte
		result       error
		state        string
		registration string
	}{
		{"profile", windowsfull.MonitorNoProfile, errMonitor, "unconfigured", "unknown"},
		{"denied", windowsfull.MonitorDenied, errMonitor, "paused", "rejected"},
		{"aborted", windowsfull.MonitorPending, errMonitor, "failed", "unknown"},
		{"ended", windowsfull.MonitorApproved, nil, "failed", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, api, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
			defer d.stop(t.Context())
			d.monitor = &desktopMonitor{start: func(ctx context.Context, owner controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
				if !report(tc.event) {
					return errMonitor
				}
				return tc.result
			}}
			if !d.monitor.launch(d.ctx, api.state, windowsfull.MonitorTarget{}) {
				t.Fatal("launch")
			}
			select {
			case <-d.monitor.exited():
			case <-time.After(3 * time.Second):
				t.Fatal("collector did not finish")
			}
			v := d.monitorView()
			if v == nil || v.State != tc.state || v.Registration != tc.registration || v.Receipt != nil || v.Action != "monitor-start" {
				t.Fatal("incorrect terminal status")
			}
			d.last.state.profile = "different"
			if other := d.monitorView(); other == nil || other.State != "stopped" || other.Registration != "unknown" || other.Receipt != nil {
				t.Fatal("terminal status leaked across profiles")
			}
		})
	}
}

func TestMonitorStopRacingWorkerReturn(t *testing.T) {
	d, api, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
	defer d.stop(t.Context())
	leave := make(chan struct{})
	d.monitor = &desktopMonitor{start: func(ctx context.Context, owner controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
		select {
		case <-leave:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	if !d.monitor.launch(d.ctx, api.state, windowsfull.MonitorTarget{}) {
		t.Fatal("launch")
	}
	// Let the child return while halt is inside the cancellation call.
	m := d.monitor
	m.mu.Lock()
	child := m.child
	cancel := child.cancel
	child.cancel = func() {
		defer cancel()
		close(leave)
		select {
		case <-child.done:
		case <-time.After(3 * time.Second):
			t.Fatal("worker blocked inside stop")
		}
	}
	m.mu.Unlock()
	if !m.halt(child) || m.halt(child) {
		t.Fatal("stop was not single use")
	}
	if v := d.monitorView(); v == nil || v.State != "stopped" || v.Action != "monitor-start" {
		t.Fatal("normal exit during stop reported as a failure")
	}
}

func TestMonitorOwnProcessShutdown(t *testing.T) {
	if os.Getenv("OBSERVER_TEST_MONITOR_CHILD") == "local" {
		var hello windowsfull.MonitorHello
		if _, err := io.ReadFull(os.Stdin, hello[:]); err != nil || hello[3] != '1' || hello[4] != 7 {
			os.Exit(5)
		}
		if _, err := os.Stdout.Write([]byte{windowsfull.MonitorApproved, windowsfull.MonitorAcknowledged}); err != nil {
			os.Exit(6)
		}
		var extra [1]byte
		if n, err := os.Stdin.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
			os.Exit(7)
		}
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestMonitorOwnProcessShutdown$")
	cmd.Env = append(cmd.Environ(), "OBSERVER_TEST_MONITOR_CHILD=local")
	var events []byte
	output := eventWriter{report: func(b byte) bool {
		events = append(events, b)
		if len(events) == 2 {
			cancel()
		}
		return true
	}, cancel: cancel}
	if err := followMonitor(cmd, windowsfull.MonitorHello{'T', 'O', 'F', '1', 7}, windowsfull.MonitorTarget{}, output); err != nil || string(events) != "AK" || cmd.ProcessState == nil || !cmd.ProcessState.Success() {
		t.Fatal("graceful stop lost receipt or abandoned worker", err)
	}
}

func TestMonitorInvalidEventCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out := eventWriter{report: func(b byte) bool { return false }, cancel: cancel}
	if n, err := out.Write([]byte("private")); n != 0 || err != errMonitor || ctx.Err() == nil {
		t.Fatal("bad event forwarded")
	}
}
