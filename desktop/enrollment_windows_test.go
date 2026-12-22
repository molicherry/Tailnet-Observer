package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/ipn"
)

func TestDesktopConfigureOnlyAfterNativeSubmission(t *testing.T) {
	for _, mode := range []string{"setup", "ordinary", "stale", "hidden", "cancel", "profile", "service", "node", "expired-permission", "renew", "busy", "forged", "slow", "slow-cancel"} {
		t.Run(mode, func(t *testing.T) {
			d, api, revision := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
			d.setup = mode == "setup"
			done := make(chan windowsfull.MonitorTarget, 1)
			submits := 0
			d.monitor = &desktopMonitor{start: func(ctx context.Context, owner controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
				done <- target
				<-ctx.Done()
				return ctx.Err()
			}}
			if mode == "renew" {
				d.monitor.lastOwner = api.state
				d.monitor.status = MonitorView{State: "paused", Registration: "rejected"}
			}
			selected := d.last
			d.monitor.configure = func(_ context.Context, setup, renew bool) (windowsfull.MonitorTarget, bool, error) {
				submits++
				if setup != (mode == "setup") || renew != (mode == "renew") {
					t.Fatal("wrong native enrollment mode")
				}
				dest, ok := windowsfull.ParseMonitorTarget("100.64.0.9", "")
				if !ok {
					t.Fatal("fixture")
				}
				switch mode {
				case "hidden":
					return dest, false, errControl
				case "cancel":
					return dest, false, nil
				case "profile":
					api.state.profile = "other"
				case "node":
					api.state.node = "other"
				case "service":
					api.denied = true
				case "expired-permission", "renew":
					dest.Renew = true
				case "forged":
					dest = windowsfull.MonitorTarget{}
				case "slow", "slow-cancel":
					selected.at = time.Now().Add(-70 * time.Second)
					api.reject = mode == "slow-cancel"
				}
				return dest, true, nil
			}
			if v := d.monitorView(); v == nil || !v.Configure {
				t.Fatal("missing configuration entry")
			}
			if mode == "stale" {
				revision = "invalid"
			}
			if mode == "busy" {
				d.mu.Lock()
				d.busy = true
				d.mu.Unlock()
			}
			result := d.Control("monitor-configure", revision)
			d.stop(t.Context())
			succeeded := mode == "setup" || mode == "ordinary" || mode == "renew" || mode == "slow"
			if succeeded != (result == "monitoring") || succeeded != (len(done) == 1) || api.writes != 0 || api.loginCalls != 0 || api.logoutCalls != 0 {
				t.Fatalf("unexpected action %s", result)
			}
			if submits > 1 || (mode == "busy" || mode == "stale") && submits != 0 {
				t.Fatal("stale action opened form")
			}
			if succeeded {
				got := <-done
				if got.IP.String() != "100.64.0.9" || got.Renew != (mode == "renew") {
					t.Fatal("native selection lost")
				}
			}
			if d.Control("monitor-configure", revision) == "monitoring" {
				t.Fatal("replayed action")
			}
		})
	}
}

func TestDesktopComparisonNativeOnly(t *testing.T) {
	d, api, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
	events := make(chan func(byte) bool, 1)
	compare := 0
	d.monitor = &desktopMonitor{
		start: func(ctx context.Context, owner controlState, input windowsfull.MonitorTarget, report func(byte) bool) error {
			events <- report
			<-ctx.Done()
			return ctx.Err()
		},
		compare: func(_ context.Context, request, node string) error {
			if request != "fc-"+strings.Repeat("a5", 16) || node != string(api.state.node) {
				t.Fatal("wrong request displayed")
			}
			compare++
			return nil
		},
	}
	if !d.monitor.launch(d.ctx, api.state, windowsfull.MonitorTarget{}) {
		t.Fatal("launch")
	}
	emit := <-events
	if !emit(windowsfull.MonitorApplication) {
		t.Fatal("application framing")
	}
	for range 16 {
		if d.monitorView().Compare || !emit(0xa5) {
			t.Fatal("truncated application")
		}
	}
	if d.monitorView().Compare || !emit(windowsfull.MonitorPending) {
		t.Fatal("not pending")
	}
	if !emit(windowsfull.MonitorPollDelayed) || !d.monitorView().Retrying || !d.monitorView().Compare || d.monitorView().Receipt != nil {
		t.Fatal("missing approval interruption")
	}
	if !emit(windowsfull.MonitorPending) || d.monitorView().Retrying {
		t.Fatal("verified poll failed to resume")
	}
	v := d.monitorView()
	b, err := json.Marshal(v)
	if err != nil || !v.Compare || strings.Contains(string(b), "a5a5a5") || strings.Contains(string(b), "private") || strings.Contains(string(b), "fc-") {
		t.Fatal("private approval escaped")
	}
	if d.Control("monitor-compare", v.Revision) != "compared" || compare != 1 || d.Control("monitor-compare", v.Revision) != "refresh" {
		t.Fatal("comparison replay")
	}
	d.preview(t.Context(), Network{State: "Running"})
	v = d.monitorView()
	if !emit(windowsfull.MonitorApproved) || d.Control("monitor-compare", v.Revision) != "refresh" || compare != 1 {
		t.Fatal("stale approval shown")
	}
	if !emit(windowsfull.MonitorAcknowledged) {
		t.Fatal("lost receipt")
	}
	d.preview(t.Context(), Network{State: "Running"})
	if v = d.monitorView(); v.Compare || v.Configure || v.Receipt == nil || v.State != "running" {
		t.Fatal("wrong active actions")
	}
}

func TestDesktopEnrollmentTerminalReasons(t *testing.T) {
	for code, state := range map[byte]string{windowsfull.MonitorUnverified: "unverified", windowsfull.MonitorTimedOut: "expired",
		windowsfull.MonitorOffline: "unreachable", windowsfull.MonitorBusy: "busy", windowsfull.MonitorStorage: "storage"} {
		d, api, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
		d.monitor = &desktopMonitor{start: func(ctx context.Context, owner controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
			if !report(code) {
				t.Error("lost terminal reason")
			}
			return errMonitor
		}}
		if !d.monitor.launch(d.ctx, api.state, windowsfull.MonitorTarget{}) {
			t.Fatal("launch")
		}
		<-d.monitor.exited()
		v := d.monitorView()
		if v == nil || v.State != state || v.Registration != "unknown" || v.Receipt != nil {
			t.Fatal("terminal result misrepresented")
		}
	}
}
