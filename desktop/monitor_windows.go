package main

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// MonitorView never includes configuration, event text, account or device
// identifiers. A receipt is when this child heard back about a batch.
type MonitorView struct {
	State        string     `json:"state"`
	Registration string     `json:"registration"`
	Receipt      *time.Time `json:"receipt,omitempty"`
	Action       string     `json:"action,omitempty"`
	Revision     string     `json:"revision,omitempty"`
}

type monitorChild struct {
	cancel context.CancelFunc
	done   chan struct{}
	owner  controlState
}

type monitorStart func(context.Context, controlState, func(byte) bool) error

type desktopMonitor struct {
	mu        sync.Mutex
	start     monitorStart
	child     *monitorChild
	status    MonitorView
	lastOwner controlState
}

func sameOwner(s, t controlState) bool {
	return s.node != "" && s.profile != "" && s.service == t.service && s.profile == t.profile && s.node == t.node
}

// Called only by Inspect while the view is exclusively owned. Stopping
// uses the particular run, so it survives loss of VPN control and cannot
// terminate an older command-line collector or a subsequent GUI run.
func (d *Desktop) monitorView() *MonitorView {
	m := d.monitor
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.status
	if v.State == "" {
		v = MonitorView{State: "stopped", Registration: "unknown"}
	}
	if m.child != nil {
		if d.last == nil || !sameOwner(m.child.owner, d.last.state) {
			v = MonitorView{State: "detached", Registration: "unknown"}
		}
		if d.last == nil {
			d.last = &observation{revision: rand.Text(), at: time.Now()}
		}
		if m.status.State == "stopping" {
			v = MonitorView{State: "stopping", Registration: "unknown"}
		} else {
			v.Action, v.Revision = "monitor-stop", d.last.revision
			d.last.monitor = m.child
		}
	} else if d.last != nil && d.last.state.state == "Running" && d.last.state.node != "" && d.last.state.profile != "" {
		if !sameOwner(m.lastOwner, d.last.state) {
			v = MonitorView{State: "stopped", Registration: "unknown"}
		}
		v.Action, v.Revision = "monitor-start", d.last.revision
		d.last.canStart = true
	} else {
		return nil
	}
	return &v
}

func (m *desktopMonitor) event(child *monitorChild, b byte) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.child != child {
		return false
	}
	v := &m.status
	if v.State == "stopping" {
		return true
	}
	preflight := v.State == "starting" || v.State == "waiting"
	switch b {
	case windowsfull.MonitorNoProfile:
		if v.State != "starting" {
			return false
		}
		v.State = "unconfigured"
	case windowsfull.MonitorPending, windowsfull.MonitorApproved, windowsfull.MonitorBuffering:
		if !preflight {
			return false
		}
		switch b {
		case windowsfull.MonitorPending:
			v.State, v.Registration = "waiting", "pending"
		case windowsfull.MonitorApproved:
			v.State, v.Registration = "running", "approved"
		case windowsfull.MonitorBuffering:
			v.State, v.Registration = "buffering", "unknown"
		}
	case windowsfull.MonitorDenied:
		v.State, v.Registration = "paused", "rejected"
	case windowsfull.MonitorGap, windowsfull.MonitorDelayed, windowsfull.MonitorPaused, windowsfull.MonitorAcknowledged:
		if preflight || v.State == "unconfigured" {
			return false
		}
		if v.State == "paused" {
			return b == windowsfull.MonitorGap
		}
		switch b {
		case windowsfull.MonitorGap:
			v.State = "gap"
		case windowsfull.MonitorDelayed:
			v.State = "delayed"
		case windowsfull.MonitorPaused:
			v.State = "paused"
		case windowsfull.MonitorAcknowledged:
			now := time.Now().UTC()
			v.State, v.Registration, v.Receipt = "running", "approved", &now
		}
	default:
		return false
	}
	return true
}

func (m *desktopMonitor) launch(parent context.Context, s controlState) bool {
	if m == nil || m.start == nil || parent == nil || parent.Err() != nil || s.state != "Running" || s.node == "" || s.profile == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.child != nil || parent.Err() != nil {
		return false
	}
	ctx, cancel := context.WithCancel(parent)
	m.lastOwner = controlState{node: s.node, profile: s.profile, service: s.service}
	child := &monitorChild{cancel: cancel, done: make(chan struct{}), owner: m.lastOwner}
	m.child = child
	m.status = MonitorView{State: "starting", Registration: "unknown"}
	go func() {
		defer close(child.done)
		defer cancel()
		err := m.start(ctx, child.owner, func(status byte) bool { return m.event(child, status) })
		m.mu.Lock()
		defer m.mu.Unlock()
		m.child = nil
		switch {
		// halt publishes stopping before it cancels the context. The
		// child can finish normally in that small unlocked interval.
		case (m.status.State == "stopping" || ctx.Err() != nil) && (err == nil || errors.Is(err, context.Canceled)):
			m.status = MonitorView{State: "stopped", Registration: "unknown"}
		case m.status.State == "unconfigured" || m.status.Registration == "rejected":
			m.status.Receipt = nil
		default:
			m.status = MonitorView{State: "failed", Registration: "unknown"}
		}
	}()
	return true
}

func (m *desktopMonitor) halt(child *monitorChild) bool {
	if m == nil || child == nil {
		return false
	}
	m.mu.Lock()
	if child != m.child || m.status.State == "stopping" {
		m.mu.Unlock()
		return false
	}
	m.status = MonitorView{State: "stopping", Registration: "unknown"}
	m.mu.Unlock()
	child.cancel()
	return true
}

func (m *desktopMonitor) exited() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.child != nil {
		return m.child.done
	}
	closed := make(chan struct{})
	close(closed)
	return closed
}

func (d *Desktop) controlMonitor(ctx context.Context, selection *observation, action string) string {
	if d.monitor == nil || d.actions == nil {
		return "unavailable"
	}
	switch action {
	case "monitor-stop":
		if selection.monitor == nil {
			return "refresh"
		}
	case "monitor-start":
		if !selection.canStart || selection.monitor != nil {
			return "refresh"
		}
	default:
		return "unavailable"
	}
	ok, err := d.actions.confirm(ctx, prompt(action, ""))
	if err != nil {
		return "unavailable"
	}
	if !ok {
		return "cancelled"
	}
	if ctx.Err() != nil || time.Since(selection.at) > observationLifetime {
		return "refresh"
	}
	if action == "monitor-stop" {
		if d.monitor.halt(selection.monitor) {
			return "stopping"
		}
		return "refresh"
	}
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	state, api, err := d.actions.read(check)
	cancel()
	if err != nil || api == nil || !state.same(selection.state) || state.state != "Running" || ctx.Err() != nil || time.Since(selection.at) > observationLifetime {
		return "refresh"
	}
	d.mu.Lock()
	parent := d.ctx
	d.mu.Unlock()
	if !d.monitor.launch(parent, state) {
		return "unavailable"
	}
	return "monitoring"
}

var errMonitor = errors.New("local collector unavailable")

type eventWriter struct {
	report func(byte) bool
	cancel context.CancelFunc
}

func (w eventWriter) Write(p []byte) (int, error) {
	for idx, event := range p {
		if !w.report(event) {
			w.cancel()
			return idx, errMonitor
		}
	}
	return len(p), nil
}

func installedMonitor(ctx context.Context, state controlState, report func(byte) bool) error {
	path, ok := state.service.MonitorExecutable()
	if !ok {
		return errMonitor
	}
	binding, ok := state.service.MonitorBinding(string(state.node))
	if !ok {
		return errMonitor
	}
	live, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(live, path, "full-run", "--desktop")
	cmd.Dir = filepath.Dir(path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return followMonitor(cmd, binding, eventWriter{report, cancel})
}

// WaitDelay only bounds the shutdown of the process we spawned. There is
// no process-name search or access to the system service's stop handle.
func followMonitor(cmd *exec.Cmd, binding windowsfull.MonitorHello, out eventWriter) error {
	cmd.Stdout = out
	cmd.WaitDelay = 7 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return errMonitor
	}
	cmd.Cancel = func() error {
		if err := stdin.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			return errMonitor
		}
		return os.ErrProcessDone
	}
	if err := cmd.Start(); err != nil {
		return errMonitor
	}
	n, writeErr := stdin.Write(binding[:])
	if n != len(binding) || writeErr != nil {
		out.cancel()
	}
	waitErr := cmd.Wait()
	if writeErr != nil || n != len(binding) || waitErr != nil {
		return errMonitor
	}
	return nil
}

func (d *Desktop) withoutService(message string) (Overview, error) {
	d.last = nil
	if v := d.monitorView(); v != nil && (v.Action == "monitor-stop" || v.State == "stopping") {
		return Overview{
			At: time.Now().UTC(), Service: windowsfull.ServiceSnapshot{State: "unknown", Location: "unknown", Startup: "unknown"},
			Network: Network{State: "unknown"}, Versions: localVersions(""), Monitor: v,
		}, nil
	}
	return Overview{}, errors.New(message)
}
