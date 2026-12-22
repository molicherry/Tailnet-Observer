package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestMonitorEchoScopeAndAtomicFrames(t *testing.T) {
	owner := controlState{state: "Running", node: "local", profile: "profile"}
	c := &monitorChild{owner: owner, probing: true, focus: "private-name"}
	m := &desktopMonitor{child: c, status: MonitorView{State: "starting"}}
	d := &Desktop{monitor: m, last: &observation{state: owner}}
	now := time.Now().UTC().Truncate(time.Millisecond)
	emit := func(at time.Time, result string, rtt time.Duration) {
		t.Helper()
		frame, ok := (windowsfull.EchoResult{At: at, Outcome: result, RTT: rtt}).Frame()
		if !ok {
			t.Fatal("invalid fixture")
		}
		prev := len(c.echo.values)
		for i, b := range frame {
			if !m.event(c, b) || i < len(frame)-1 && len(c.echo.values) != prev {
				t.Fatal("partial frame affected status")
			}
		}
	}
	emit(now.Add(-2*time.Minute), "timeout", 0)
	if len(c.echo.values) != 0 || !m.event(c, windowsfull.MonitorApproved) {
		t.Fatal("preview before approval")
	}
	emit(now.Add(time.Hour), "timeout", 0)
	emit(now.Add(-time.Hour), "received", time.Millisecond)
	if len(c.echo.values) != 0 {
		t.Fatal("stale or future preview")
	}
	for i := range 13 {
		emit(now.Add(time.Duration(i-15)*time.Minute), "received", time.Duration(i+1)*time.Millisecond)
	}
	emit(now.Add(-3*time.Minute), "timeout", 0)
	emit(now.Add(-4*time.Minute), "timeout", 0)
	emit(now, "timeout", 0)
	v := d.monitorView()
	if len(v.Samples) != 12 || v.Samples[0].RTTMs != 3 || v.Samples[10].RTTMs != 13 || v.Samples[11].Outcome != "timeout" || v.Receipt != nil {
		t.Fatal("wrong sample window or manufactured receipt")
	}
	wire, err := json.Marshal(v.Samples[11])
	if err != nil || strings.Contains(string(wire), "rttMs") || strings.Contains(string(wire), c.focus) {
		t.Fatal("phantom RTT or identity leak")
	}
	v.Samples[0].RTTMs = 999
	if d.monitorView().Samples[0].RTTMs != 3 || len(c.echo.snapshot(now.Add(time.Hour))) != 0 {
		t.Fatal("mutable or expired preview")
	}
	d.last.state.profile = "switched"
	if v := d.monitorView(); len(v.Samples) > 0 || v.Probing {
		t.Fatal("preview followed account")
	}
	d.last.state = owner
	if !m.event(c, windowsfull.MonitorDenied) || len(d.monitorView().Samples) > 0 {
		t.Fatal("preview survived denial")
	}
	m.child = nil
	if len(d.monitorView().Samples) > 0 || m.event(c, windowsfull.MonitorEcho) {
		t.Fatal("preview survived stop")
	}
}

func TestMonitorEchoRejectsMalformedOrPassive(t *testing.T) {
	c := &monitorChild{}
	m := &desktopMonitor{child: c, status: MonitorView{State: "running", Registration: "approved"}}
	if m.event(c, windowsfull.MonitorEcho) {
		t.Fatal("implicit measurement")
	}
	c.probing, c.focus = true, "peer"
	for i := 0; i < windowsfull.EchoFrameSize; i++ {
		if m.event(c, windowsfull.MonitorEcho) != (i+1 < windowsfull.EchoFrameSize) {
			t.Fatal("malformed frame accepted")
		}
	}
	if len(c.echo.values) > 0 || m.status.State != "running" {
		t.Fatal("bad frame affected status")
	}
}

func TestConcurrentMonitorEchoView(t *testing.T) {
	owner := controlState{state: "Running", node: "local", profile: "profile"}
	c := &monitorChild{owner: owner, probing: true, focus: "peer"}
	m := &desktopMonitor{child: c, status: MonitorView{State: "running", Registration: "approved"}}
	d := &Desktop{monitor: m, last: &observation{state: owner}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		at := time.Now().Add(-time.Minute)
		for i := range 500 {
			frame, ok := (windowsfull.EchoResult{At: at.Add(time.Duration(i) * time.Millisecond), Outcome: "unavailable"}).Frame()
			if !ok {
				t.Error("invalid fixture")
				return
			}
			for _, b := range frame {
				if !m.event(c, b) {
					t.Error("valid frame rejected")
					return
				}
			}
		}
	}()
	for range 500 {
		s := d.monitorView().Samples
		for i, v := range s {
			if len(s) > 12 || v.RTTMs != 0 || i > 0 && !v.At.After(s[i-1].At) {
				t.Fatal("corrupt window")
			}
		}
	}
	<-done
	if len(d.monitorView().Samples) != 12 {
		t.Fatal("wrong retained sample count")
	}
}
