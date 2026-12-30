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
	return &BackgroundPanel{View: v, Revision: d.last.revision, Requires: reason, Actions: backgroundActions(v, d.last.canStart && reason == "", idle)}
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
	if !slices.Contains(backgroundActions(v, o.canStart, idle && o.monitor == nil), a) {
		return "unavailable"
	}
	if d.startup != nil {
		d.startup.manual.Store(true)
	}
	agent, ok := windowsfull.BackgroundImage()
	exe, e := os.Executable()
	if !ok || e != nil || !strings.EqualFold(exe, filepath.Join(filepath.Dir(agent), "Observer-Desktop.exe")) {
		return "unavailable"
	}
	if a == "background-enable" {
		s, api, e := d.actions.read(ctx)
		if e != nil || api == nil || !o.state.same(s) || s.state != "Running" {
			return "refresh"
		}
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
	if errors.Is(err, windows.ERROR_CANCELLED) {
		return "cancelled"
	}
	if err != nil {
		return "unavailable"
	}
	return "background-opened"
}
