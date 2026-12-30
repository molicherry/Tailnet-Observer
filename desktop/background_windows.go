package main

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

type BackgroundPanel struct {
	wc.View
	Revision string   `json:"revision"`
	Actions  []string `json:"actions"`
	Requires string   `json:"requires,omitempty"`
}

func desktopAllowed(v wc.View) bool {
	return v.State == wc.Absent || (!v.Automatic && v.State == wc.Stopped)
}

func backgroundActions(v wc.View, canEnable, idle bool) []string {
	actions := []string{}
	switch v.State {
	case wc.Absent:
		if canEnable && idle {
			actions = append(actions, "background-enable")
		}
	case wc.Invalid, wc.Rejected:
		actions = append(actions, "background-remove")
	case wc.Unavailable, wc.Stopping:
	case wc.Starting, wc.CheckingCore, wc.CheckingFeed, wc.CheckingReceiver, wc.Waiting, wc.Pending, wc.Approved, wc.Sending, wc.Buffering, wc.Retrying, wc.Stale, wc.Stopped:
		if v.State == wc.Pending {
			actions = append(actions, "background-compare")
		}
		if v.State == wc.Stopped && idle {
			actions = append(actions, "background-resume")
		}
		if v.Automatic || v.State != wc.Stopped {
			actions = append(actions, "background-pause")
		}
		actions = append(actions, "background-remove")
	}
	return actions
}

// Transferring an active, approved, passive writer is intentionally distinct
// from enabling a service while idle. Only the exact child in this observation
// can be stopped. A browser request cannot supply a PID or a target.
func (m *desktopMonitor) transferEligible(o *observation, v wc.View) bool {
	if m == nil || o == nil || o.monitor == nil || v.State != wc.Absent || v.Automatic ||
		o.state.node == "" || o.state.profile == "" || !o.state.prefs.unattended ||
		o.state.state != "Running" || o.state.links == nil || !o.state.links.feed || o.state.links.frame.Source == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.transferableLocked(o)
}

func (m *desktopMonitor) transferableLocked(o *observation) bool {
	return m.child != nil && m.child == o.monitor && !m.child.probing && sameOwner(m.child.owner, o.state) &&
		m.status.State == "running" && m.status.Registration == "approved"
}

// A delayed sample or a probe can arrive while the user is confirming.
// Revalidate and mark the same passive writer stopping under one lock.
func (m *desktopMonitor) pauseForTransfer(o *observation) bool {
	m.mu.Lock()
	if !m.transferableLocked(o) || m.child.cancel == nil || m.child.done == nil {
		m.mu.Unlock()
		return false
	}
	stop := m.child.cancel
	m.status = MonitorView{State: "stopping", Registration: "unknown"}
	m.mu.Unlock()
	stop()
	return true
}

func (d *Desktop) backgroundOptions(o *observation, v wc.View, idle bool) []string {
	actions := backgroundActions(v, o.canStart && backgroundRequirement(o, idle) == "", idle)
	if !idle && d.monitor.transferEligible(o, v) {
		actions = append(actions, "background-switch")
	}
	if v.State != wc.Absent && v.State != wc.Unavailable && v.State != wc.Stopping && len(actions) > 0 {
		actions = append(actions, "background-server")
	}
	return actions
}

// The capability is taken from the already authenticated Full read. No
// extra poll and no new LocalAPI identity. The elevated helper rechecks it.
func backgroundRequirement(o *observation, idle bool) string {
	if o == nil || o.state.state != "Running" {
		return "offline"
	}
	if !idle {
		return "foreground"
	}
	if !o.canStart || o.state.links == nil || o.state.links.frame.Source == "" {
		return "unknown"
	}
	if !o.state.links.feed {
		return "core"
	}
	if !o.state.prefs.unattended {
		return "unattended"
	}
	return ""
}

func (d *Desktop) backgroundPanel(v wc.View) *BackgroundPanel {
	if d.monitor == nil {
		return nil
	}
	if d.last == nil {
		if v.State == wc.Absent {
			return nil
		}
		// Management remains available when the VPN is down. This placeholder
		// has no other controls and cannot authorize VPN actions.
		d.last = &observation{revision: rand.Text(), at: time.Now()}
	}
	d.last.background = v
	idle := d.last.monitor == nil
	d.monitor.mu.Lock()
	idle = idle && d.monitor.child == nil
	d.monitor.mu.Unlock()
	reason := ""
	if v.State == wc.Absent {
		reason = backgroundRequirement(d.last, idle)
	}
	return &BackgroundPanel{View: v, Revision: d.last.revision, Requires: reason, Actions: d.backgroundOptions(d.last, v, idle)}
}

func (d *Desktop) sameSyncOwner(ctx context.Context, o *observation) bool {
	if d.actions == nil || d.actions.read == nil || ctx.Err() != nil || time.Since(o.at) > observationLifetime {
		return false
	}
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	s, api, e := d.actions.read(check)
	return e == nil && check.Err() == nil && api != nil && s.state == "Running" && o.state.same(s) &&
		o.state.surveyNetwork == s.surveyNetwork && time.Since(o.at) <= observationLifetime
}

func (d *Desktop) transferToService(ctx context.Context, o *observation) string {
	if d.actions == nil || d.actions.confirm == nil || !d.monitor.transferEligible(o, wc.Inspect()) {
		return "refresh"
	}
	yes, err := d.actions.confirm(ctx, "退出客户端后继续同步？\n\n将暂停当前同步，随后由 Windows 提示确认开机同步和目标服务器。管理员批准新申请后恢复同步。VPN 不会中断。\n\n如果中途取消，原授权仍保留，可在同步页重新开启。继续吗？")
	if err != nil {
		return "unavailable"
	}
	if !yes {
		return "cancelled"
	}
	if !d.sameSyncOwner(ctx, o) || !d.monitor.transferEligible(o, wc.Inspect()) || !d.monitor.pauseForTransfer(o) {
		return "refresh"
	}
	if d.startup != nil {
		d.startup.manual.Store(true)
	}
	wait, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	select {
	case <-o.monitor.done:
	case <-wait.Done():
		return "stopping"
	}
	if wait.Err() != nil || !d.sameSyncOwner(ctx, o) || wc.Inspect().State != wc.Absent {
		return "sync-paused"
	}
	d.monitor.mu.Lock()
	idle := d.monitor.child == nil && d.monitor.status.State == "stopped"
	d.monitor.mu.Unlock()
	if !idle {
		return "sync-paused"
	}
	return ""
}

func (d *Desktop) backgroundControl(ctx context.Context, o *observation, a string) string {
	if d.monitor == nil || o == nil || ctx.Err() != nil {
		return "unavailable"
	}
	v := wc.Inspect()
	if o.background.State != v.State || o.background.Automatic != v.Automatic {
		return "refresh"
	}
	d.monitor.mu.Lock()
	idle := d.monitor.child == nil
	d.monitor.mu.Unlock()
	if a == "background-enable" && backgroundRequirement(o, idle && o.monitor == nil) != "" {
		return "refresh"
	}
	if !slices.Contains(d.backgroundOptions(o, v, idle && o.monitor == nil), a) {
		return "unavailable"
	}
	agent, ok := windowsfull.BackgroundImage()
	exe, e := os.Executable()
	if !ok || e != nil || !strings.EqualFold(exe, filepath.Join(filepath.Dir(agent), "Observer-Desktop.exe")) {
		return "unavailable"
	}
	transferring := a == "background-switch"
	if transferring {
		if reason := d.transferToService(ctx, o); reason != "" {
			return reason
		}
		a = "background-enable"
	} else if a == "background-enable" && !d.sameSyncOwner(ctx, o) {
		return "refresh"
	}
	if d.startup != nil && a != "background-server" && a != "background-compare" {
		d.startup.manual.Store(true)
	}
	// Fixed verbs only. No renderer-provided address, path, option or writer
	// identity is forwarded to the elevated, installed confirmation dialog.
	if ctx.Err() != nil {
		return "unavailable"
	}
	var p [4]*uint16
	for i, value := range []string{"runas", agent, "full-service " + strings.TrimPrefix(a, "background-"), filepath.Dir(agent)} {
		arg, e := windows.UTF16PtrFromString(value)
		if e != nil {
			return "unavailable"
		}
		p[i] = arg
	}
	err := windows.ShellExecute(0, p[0], p[1], p[2], p[3], windows.SW_HIDE)
	if err != nil && transferring {
		return "sync-paused"
	}
	if errors.Is(err, windows.ERROR_CANCELLED) {
		return "cancelled"
	}
	if err != nil {
		return "unavailable"
	}
	if a == "background-server" || a == "background-compare" {
		return "sync-details"
	}
	return "background-opened"
}
