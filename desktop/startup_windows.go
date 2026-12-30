package main

import (
	"context"
	"crypto/sha256"
	"sync/atomic"
	"time"

	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

// Owned by the native desktop. No server address, token or writer binding
// crosses the WebView boundary. Only the fixed choice label goes to the UI.
type startupChoice struct {
	mode  byte
	grant [32]byte
}

func (c startupChoice) label() string {
	if c.grant == [32]byte{} {
		return ""
	}
	switch c.mode {
	case windowsfull.StartupAsk:
		return "ask"
	case windowsfull.StartupOn:
		return "on"
	case windowsfull.StartupOff:
		return "off"
	}
	return ""
}

type monitorStartup struct {
	run monitorStart
	// The one launch opportunity belongs to the process, never the view.
	pending atomic.Bool
	manual  atomic.Bool
	done    <-chan struct{} // guarded by Desktop.mu
	// The cache is used solely by serialized foreground Inspect/Control.
	account [32]byte
	choice  startupChoice
	readAt  time.Time
}

func startupAccount(s controlState) [32]byte {
	if s.user == "" || s.node == "" || s.profile == "" || s.state != "Running" || s.prefs.loggedOut || !s.prefs.want {
		return [32]byte{}
	}
	return sha256.Sum256([]byte("observer-desktop-account-v1\x00" + string(s.user) + "\x00" + string(s.profile) + "\x00" + string(s.node)))
}

func (a *monitorStartup) request(ctx context.Context, s controlState, mode byte, grant [32]byte) (startupChoice, error) {
	var none startupChoice
	opt := windowsfull.MonitorStartup{Mode: mode, Account: startupAccount(s), Grant: grant}
	if !opt.Valid() || mode == windowsfull.StartupResume || a.run == nil || ctx.Err() != nil {
		return none, errMonitor
	}
	var frame [33]byte
	n := 0
	err := a.run(ctx, s, windowsfull.MonitorTarget{Startup: opt}, func(b byte) bool {
		if n >= len(frame) {
			n++
			return false
		}
		frame[n] = b
		n++
		return true
	})
	if err != nil || ctx.Err() != nil {
		return none, errMonitor
	}
	if mode == windowsfull.StartupQuery && n == 1 && frame[0] == windowsfull.MonitorNoProfile {
		return none, nil
	}
	c := startupChoice{mode: frame[0]}
	copy(c.grant[:], frame[1:])
	if n != len(frame) || c.label() == "" || mode != windowsfull.StartupQuery && c.grant != grant ||
		mode == windowsfull.StartupEnable && c.mode != windowsfull.StartupOn || mode == windowsfull.StartupDisable && c.mode != windowsfull.StartupOff {
		return none, errMonitor
	}
	return c, nil
}

// Reading a view is never a trigger for collection. A new selection or
// manual launch invalidates the cached result. Every write and resume is
// separately checked against the live selection by the private worker.
func (d *Desktop) showStartup(ctx context.Context, v *MonitorView) {
	a, o := d.startup, d.last
	if a == nil || v == nil || o == nil || v.Revision == "" || v.Revision != o.revision || !canSetStartup(v) {
		return
	}
	account := startupAccount(o.state)
	if account == [32]byte{} {
		return
	}
	if a.pending.Load() && !a.manual.Load() {
		v.Startup = "checking"
		return
	}
	if a.account != account || a.readAt.IsZero() || time.Since(a.readAt) > 5*time.Minute {
		check, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		choice, err := a.request(check, o.state, windowsfull.StartupQuery, [32]byte{})
		if err != nil {
			v.Startup = "unavailable"
			return
		}
		a.account, a.choice, a.readAt = account, choice, time.Now()
	}
	o.startup = a.choice
	v.Startup = a.choice.label()
	if v.Startup == "" && v.Registration == "approved" {
		// The initial approval can arrive just before the queue is created.
		a.readAt = time.Time{}
		v.Startup = "checking"
	} else if v.Startup == "" && v.Configure && v.State == "stopped" {
		v.Startup = "setup"
	}
}

func canSetStartup(v *MonitorView) bool {
	if v.Action == "monitor-start" {
		return v.Registration == "unknown" && v.State != "expired"
	}
	return v.Action == "monitor-stop" && v.Registration == "approved" &&
		(v.State == "running" || v.State == "delayed" || v.State == "gap")
}

func (m *desktopMonitor) startupOwner(o *observation) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.child == nil {
		return o.monitor == nil
	}
	if m.child != o.monitor || !sameOwner(m.child.owner, o.state) {
		return false
	}
	v := m.status
	v.Action = "monitor-stop"
	return canSetStartup(&v)
}

func (d *Desktop) changeStartup(ctx context.Context, o *observation, action string) string {
	a := d.startup
	if a == nil || o.startup.label() == "" || a.choice != o.startup || a.account != startupAccount(o.state) {
		return "refresh"
	}
	mode := windowsfull.StartupDisable
	if action == "monitor-startup-on" {
		mode = windowsfull.StartupEnable
	}
	if mode == windowsfull.StartupEnable && o.startup.mode == windowsfull.StartupOn || mode == windowsfull.StartupDisable && o.startup.mode == windowsfull.StartupOff {
		return "refresh"
	}
	ok, err := d.actions.confirm(ctx, prompt(action, ""))
	if err != nil {
		return "unavailable"
	}
	if !ok {
		return "cancelled"
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s, api, err := d.actions.read(check)
	if err != nil || check.Err() != nil || api == nil || !s.same(o.state) || time.Since(o.at) > observationLifetime || startupAccount(s) != a.account || !d.monitor.startupOwner(o) {
		return "refresh"
	}
	a.readAt = time.Time{}
	choice, err := a.request(check, s, mode, o.startup.grant)
	if err != nil {
		return "startup-unconfirmed"
	}
	a.choice, a.readAt = choice, time.Now()
	if mode == windowsfull.StartupDisable {
		return "startup-off"
	}
	if o.monitor != nil {
		return "startup-on"
	}
	// An explicit foreground opt-in can start this session immediately too.
	// It still requires current server approval and a matching grant.
	now, current, err := d.actions.read(check)
	if err != nil || current == nil || check.Err() != nil || !now.same(s) {
		return "startup-next"
	}
	d.mu.Lock()
	parent := d.ctx
	d.mu.Unlock()
	if !d.monitor.launch(parent, now, resumeTarget(now, choice)) {
		return "startup-next"
	}
	return "startup-starting"
}

func resumeTarget(s controlState, c startupChoice) windowsfull.MonitorTarget {
	return windowsfull.MonitorTarget{Startup: windowsfull.MonitorStartup{Mode: windowsfull.StartupResume, Account: startupAccount(s), Grant: c.grant}}
}

// Start independently of the WebView, including --tray. Give the service a
// bounded opportunity to finish starting, never retry an actual launch.
// The setup-monitor entry point must not start the previous receiver.
func (d *Desktop) resumeOnStart(parent context.Context) {
	a := d.startup
	defer a.pending.Store(false)
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	for delay := time.Duration(0); ctx.Err() == nil && !a.manual.Load(); delay = min(delay*2+time.Second, 8*time.Second) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if d.startupAttempt(ctx, parent) {
			return
		}
	}
}

func (d *Desktop) startupAttempt(ctx, parent context.Context) bool {
	a := d.startup
	if a.manual.Load() || ctx.Err() != nil || !desktopAllowed(wc.Inspect()) {
		return true
	}
	check, done := context.WithTimeout(ctx, 12*time.Second)
	defer done()
	s, api, err := d.actions.read(check)
	if err != nil || api == nil || check.Err() != nil || s.state == "Starting" {
		return false
	}
	if startupAccount(s) == [32]byte{} || a.manual.Load() {
		return true
	}
	choice, err := a.request(check, s, windowsfull.StartupQuery, [32]byte{})
	if err != nil || choice.label() != "on" || a.manual.Load() {
		return true
	}
	now, current, err := d.actions.read(check)
	if err != nil || current == nil || !s.same(now) || check.Err() != nil {
		return true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if a.manual.Load() || parent.Err() != nil || check.Err() != nil {
		return true
	}
	if d.busy {
		return false
	}
	// No I/O is done under d.mu. launch reserves the single child before
	// starting it asynchronously. A failed launch cannot be retried by polling.
	if !d.monitor.launch(parent, now, resumeTarget(now, choice)) {
		// Another owner or shutdown can win the race. Never start a
		// second copy or take over an interactive run.
		a.manual.Store(true)
	}
	return true
}
