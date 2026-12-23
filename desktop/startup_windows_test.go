package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/ipn"
)

func preferenceFixture(t *testing.T, mode byte) (*Desktop, *fakeLocal, *atomic.Int32, chan windowsfull.MonitorTarget) {
	t.Helper()
	d, f, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
	f.state.user = "synthetic-user"
	d.last.state = f.state
	key := [32]byte{31: 27}
	setting := new(atomic.Int32)
	setting.Store(int32(mode))
	starts := make(chan windowsfull.MonitorTarget, 4)
	d.startup = &monitorStartup{run: func(ctx context.Context, s controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
		opt := target.Startup
		if !target.Valid() || opt.Account != startupAccount(s) || opt.Mode != windowsfull.StartupQuery && opt.Grant != key {
			return errMonitor
		}
		switch opt.Mode {
		case windowsfull.StartupEnable:
			setting.Store(int32(windowsfull.StartupOn))
		case windowsfull.StartupDisable:
			setting.Store(int32(windowsfull.StartupOff))
		case windowsfull.StartupQuery:
		default:
			return errMonitor
		}
		for _, b := range append([]byte{byte(setting.Load())}, key[:]...) {
			if !report(b) {
				return errMonitor
			}
		}
		return ctx.Err()
	}}
	d.monitor = &desktopMonitor{start: func(ctx context.Context, _ controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
		if !report(windowsfull.MonitorApproved) {
			return errMonitor
		}
		starts <- target
		<-ctx.Done()
		return ctx.Err()
	}}
	return d, f, setting, starts
}

func preferenceView(t *testing.T, d *Desktop) *MonitorView {
	t.Helper()
	if d.preview(t.Context(), Network{State: "Running"}) == nil {
		t.Fatal("missing local state")
	}
	v := d.monitorView()
	if v == nil {
		t.Fatal("missing monitor")
	}
	d.showStartup(t.Context(), v)
	return v
}

func TestStartupChoiceAndManualStop(t *testing.T) {
	d, f, setting, starts := preferenceFixture(t, windowsfull.StartupAsk)
	v := preferenceView(t, d)
	if v.Startup != "ask" || v.State != "stopped" || len(starts) != 0 {
		t.Fatal("consent not offered before collection")
	}
	body, err := json.Marshal(v)
	if err != nil || strings.Contains(string(body), "synthetic") || strings.Contains(string(body), "grant") || strings.Contains(string(body), "private-") {
		t.Fatal("preference leaked identity")
	}
	if d.Control("monitor-startup-off", v.Revision) != "startup-off" || setting.Load() != int32(windowsfull.StartupOff) {
		t.Fatal("manual preference not saved")
	}
	if d.Control("monitor-startup-on", v.Revision) != "refresh" {
		t.Fatal("replayed preference")
	}
	v = preferenceView(t, d)
	if v.Startup != "off" || len(starts) != 0 {
		t.Fatal("manual means no start")
	}
	if d.Control("monitor-startup-on", v.Revision) != "startup-starting" {
		t.Fatal("opt-in failed")
	}
	select {
	case started := <-starts:
		if started.Startup.Mode != windowsfull.StartupResume || started.Focus != "" || !started.Valid() {
			t.Fatal("not passive")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("did not start")
	}
	v = preferenceView(t, d)
	if v.Startup != "on" || v.State != "running" || d.Control("monitor-startup-off", v.Revision) != "startup-off" {
		t.Fatal("toggle while running")
	}
	v = preferenceView(t, d)
	if v.Startup != "off" || v.State != "running" || d.Control("monitor-startup-on", v.Revision) != "startup-on" {
		t.Fatal("changed running task")
	}
	v = preferenceView(t, d)
	if d.Control("monitor-stop", v.Revision) != "stopping" {
		t.Fatal("stop")
	}
	<-d.monitor.exited()
	for range 4 {
		v = preferenceView(t, d)
		if v.State != "stopped" || v.Startup != "on" || !d.startupAttempt(t.Context(), d.ctx) {
			t.Fatal("manual stop changed remembered preference")
		}
	}
	if len(starts) != 0 || f.writes+f.loginCalls+f.logoutCalls != 0 {
		t.Fatal("another start or VPN change")
	}
}

func TestStartupConsentRequiresCurrentState(t *testing.T) {
	for _, reason := range []string{"decline", "node", "account", "profile", "stale", "missing", "no-view", "bad-reply", "switch-grant"} {
		t.Run(reason, func(t *testing.T) {
			d, f, setting, starts := preferenceFixture(t, windowsfull.StartupAsk)
			v := preferenceView(t, d)
			switch reason {
			case "decline":
				f.reject = true
			case "node":
				f.atPrompt = func() { f.state.node = "other" }
			case "account":
				f.atPrompt = func() { f.state.user = "other" }
			case "profile":
				f.atPrompt = func() { f.state.profile = "other" }
			case "stale":
				d.last.at = time.Now().Add(-3 * time.Minute)
			case "missing":
				d.startup = nil
			case "no-view":
				d.last.startup = startupChoice{}
			case "bad-reply":
				d.startup.run = func(context.Context, controlState, windowsfull.MonitorTarget, func(byte) bool) error { return nil }
			case "switch-grant":
				d.startup.run = func(_ context.Context, _ controlState, _ windowsfull.MonitorTarget, emit func(byte) bool) error {
					data := make([]byte, 33)
					data[0], data[1] = windowsfull.StartupOn, 7
					for _, b := range data {
						emit(b)
					}
					return nil
				}
			}
			result := d.Control("monitor-startup-on", v.Revision)
			if result != "cancelled" && result != "refresh" && result != "startup-unconfirmed" {
				t.Fatal("unexpected result", result)
			}
			d.stop(t.Context())
			if setting.Load() != int32(windowsfull.StartupAsk) || len(starts) != 0 {
				t.Fatal("changed before consent")
			}
		})
	}
}

func TestStartupPassiveOnceWithoutWebView(t *testing.T) {
	for _, reason := range []string{"ready", "manual", "first", "unavailable", "switch", "interrupted", "closed", "denied", "busy", "delay", "logged-out"} {
		t.Run(reason, func(t *testing.T) {
			d, f, s, starts := preferenceFixture(t, windowsfull.StartupOn)
			run := d.startup.run
			d.startup.run = func(ctx context.Context, st controlState, opt windowsfull.MonitorTarget, send func(byte) bool) error {
				switch reason {
				case "switch":
					f.state.node = "different"
				case "unavailable":
					return errMonitor
				case "interrupted":
					d.startup.manual.Store(true)
				}
				return run(ctx, st, opt, send)
			}
			switch reason {
			case "manual":
				s.Store(int32(windowsfull.StartupOff))
			case "first":
				s.Store(int32(windowsfull.StartupAsk))
			case "closed":
				d.stop(t.Context())
			case "denied":
				f.denied = true
			case "logged-out":
				f.state.prefs.loggedOut = true
			case "busy":
				d.busy = true
			case "delay":
				f.state.state = "Starting"
			}
			done := d.startupAttempt(d.ctx, d.ctx)
			if reason == "delay" || reason == "busy" {
				if done || len(starts) != 0 {
					t.Fatal("did not defer")
				}
				d.busy = false
				f.state.state = "Running"
				done = d.startupAttempt(d.ctx, d.ctx)
			}
			if reason == "ready" || reason == "delay" || reason == "busy" {
				if !done {
					t.Fatal("should not retry after launch")
				}
				select {
				case target := <-starts:
					if !target.Valid() || target.Startup.Mode != windowsfull.StartupResume || target.Startup.Account != startupAccount(f.state) {
						t.Fatal("not bound")
					}
				case <-time.After(2 * time.Second):
					t.Fatal("no launch")
				}
			}
			d.stop(t.Context())
			if len(starts) != 0 || f.asks+f.writes+f.loginCalls+f.logoutCalls != 0 {
				t.Fatal("unexpected activity")
			}
		})
	}
}

func TestStartupSuppressedDuringConcurrentPreferenceRead(t *testing.T) {
	d, _, _, starts := preferenceFixture(t, windowsfull.StartupOn)
	ready, release := make(chan struct{}), make(chan struct{})
	run := d.startup.run
	d.startup.run = func(ctx context.Context, s controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
		close(ready)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
		}
		return run(ctx, s, target, report)
	}
	d.startup.pending.Store(true)
	done := make(chan struct{})
	go func() { defer close(done); d.resumeOnStart(d.ctx) }()
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("missing query")
	}
	d.startup.manual.Store(true)
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("launch check hung")
	}
	d.stop(t.Context())
	if d.startup.pending.Load() || len(starts) != 0 {
		t.Fatal("overrode interactive action")
	}
}

func TestStartupReplyIsFixedAndPrivate(t *testing.T) {
	d, f, _, _ := preferenceFixture(t, windowsfull.StartupOn)
	for _, data := range [][]byte{nil, {windowsfull.StartupOn}, {windowsfull.MonitorApproved}, {windowsfull.MonitorNoProfile, 0}, append([]byte{windowsfull.StartupOn}, make([]byte, 32)...), append([]byte{windowsfull.StartupOn, 2}, make([]byte, 32)...)} {
		d.startup.run = func(_ context.Context, _ controlState, _ windowsfull.MonitorTarget, send func(byte) bool) error {
			for _, b := range data {
				if !send(b) {
					return errMonitor
				}
			}
			return nil
		}
		if _, err := d.startup.request(t.Context(), f.state, windowsfull.StartupQuery, [32]byte{}); !errors.Is(err, errMonitor) {
			t.Fatal("accepted invalid preference reply")
		}
	}
}

func TestStartupNativeLifecycle(t *testing.T) {
	for _, name := range []string{"tray", "setup", "quit-during-check", "kept-manual", "needs-choice"} {
		t.Run(name, func(t *testing.T) {
			source, f, setting, starts := preferenceFixture(t, windowsfull.StartupOn)
			if name == "kept-manual" {
				setting.Store(int32(windowsfull.StartupOff))
			} else if name == "needs-choice" {
				setting.Store(int32(windowsfull.StartupAsk))
			}
			// Simulate a separate process opening with the saved setting.
			// No WebView, refresh, click or tray event drives this test.
			d := &Desktop{setup: name == "setup", actions: source.actions, monitor: &desktopMonitor{start: source.monitor.start}, startup: &monitorStartup{run: source.startup.run}}
			checking := make(chan struct{})
			if name == "quit-during-check" {
				d.startup.run = func(ctx context.Context, _ controlState, _ windowsfull.MonitorTarget, _ func(byte) bool) error {
					close(checking)
					<-ctx.Done()
					return ctx.Err()
				}
			}
			d.start(t.Context())
			defer d.stop(t.Context())
			switch name {
			case "setup":
				if d.startup.done != nil || d.startup.pending.Load() {
					t.Fatal("setup checked an old profile")
				}
			case "quit-during-check":
				select {
				case <-checking:
				case <-time.After(2 * time.Second):
					t.Fatal("missing check")
				}
				d.stop(t.Context())
				select {
				case <-d.startup.done:
				default:
					t.Fatal("preference worker outlived desktop")
				}
			default:
				select {
				case <-d.startup.done:
				case <-time.After(2 * time.Second):
					t.Fatal("did not finish checking")
				}
				if name == "tray" {
					select {
					case target := <-starts:
						if target.Startup.Mode != windowsfull.StartupResume || target.Focus != "" || target.EchoResults {
							t.Fatal("unexpected launch")
						}
					case <-time.After(2 * time.Second):
						t.Fatal("hidden desktop did not start")
					}
				}
			}
			d.stop(t.Context())
			if len(starts) != 0 || d.startup.pending.Load() || f.asks+f.writes+f.loginCalls+f.logoutCalls != 0 {
				t.Fatal("unwanted command")
			}
		})
	}
}

func TestStartupIntroductionCannotStandInForApproval(t *testing.T) {
	d, f, _, starts := preferenceFixture(t, windowsfull.StartupAsk)
	d.startup.run = func(_ context.Context, _ controlState, target windowsfull.MonitorTarget, send func(byte) bool) error {
		if target.Startup.Mode != windowsfull.StartupQuery || !send(windowsfull.MonitorNoProfile) {
			return errMonitor
		}
		return nil
	}
	d.monitor.configure = func(context.Context, bool, bool) (windowsfull.MonitorTarget, bool, error) {
		return windowsfull.MonitorTarget{}, false, nil
	}
	v := preferenceView(t, d)
	if v.Startup != "setup" || d.Control("monitor-startup-on", v.Revision) != "refresh" || f.asks != 0 || len(starts) != 0 {
		t.Fatal("empty profile gained startup permission")
	}
}

func TestStartupRejectsChangesDuringPrompt(t *testing.T) {
	d, f, s, starts := preferenceFixture(t, windowsfull.StartupAsk)
	if !d.monitor.launch(d.ctx, f.state, windowsfull.MonitorTarget{}) {
		t.Fatal("start")
	}
	select {
	case <-starts:
	case <-time.After(2 * time.Second):
		t.Fatal("startup")
	}
	v := preferenceView(t, d)
	if v.Startup != "ask" {
		t.Fatal("missing startup choice")
	}
	selected := d.last.monitor
	f.atPrompt = func() {
		if !d.monitor.halt(selected) {
			t.Fatal("cannot stop active run")
		}
		<-d.monitor.exited()
	}
	if d.Control("monitor-startup-on", v.Revision) != "refresh" || s.Load() != int32(windowsfull.StartupAsk) {
		t.Fatal("remembered stale consent")
	}
}
