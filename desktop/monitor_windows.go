package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// MonitorView never includes configuration, event text, account or device
// identifiers. A receipt is when this child heard back about a batch.
type MonitorView struct {
	Startup       string     `json:"startup,omitempty"`
	CanProbe      bool       `json:"canProbe,omitempty"`
	CanPair       bool       `json:"canPair,omitempty"`
	Paired        bool       `json:"paired,omitempty"`
	Probing       bool       `json:"probing,omitempty"`
	Samples       []EchoView `json:"samples,omitempty"`
	SecondSamples []EchoView `json:"secondSamples,omitempty"`
	ProbeExcluded bool       `json:"probeExcluded,omitempty"`
	CanPassive    bool       `json:"canPassive,omitempty"`
	Configure     bool       `json:"configure,omitempty"`
	Compare       bool       `json:"compare,omitempty"`
	Retrying      bool       `json:"retrying,omitempty"`
	State         string     `json:"state"`
	Registration  string     `json:"registration"`
	Receipt       *time.Time `json:"receipt,omitempty"`
	ServerVersion string     `json:"serverVersion,omitempty"`
	Action        string     `json:"action,omitempty"`
	Revision      string     `json:"revision,omitempty"`
}

type monitorChild struct {
	receipt     [windowsfull.ReceiptSize]byte
	receiptPos  int
	echo        echoWindow
	other       echoWindow
	probing     bool
	focus       string
	second      string
	cancel      context.CancelFunc
	done        chan struct{}
	owner       controlState
	application [16]byte
	received    int
}

type monitorStart func(context.Context, controlState, windowsfull.MonitorTarget, func(byte) bool) error

type desktopMonitor struct {
	mu        sync.Mutex
	start     monitorStart
	configure func(context.Context, bool, bool) (windowsfull.MonitorTarget, bool, error)
	compare   func(context.Context, string, string) error
	child     *monitorChild
	status    MonitorView
	lastOwner controlState
}

func sameOwner(s, t controlState) bool {
	return s.node != "" && s.profile != "" && s.service == t.service && s.profile == t.profile && s.node == t.node && s.user == t.user
}

// Called only by Inspect while the view is exclusively owned. Stopping
// uses the particular run, so it survives loss of VPN control and cannot
// terminate an older command-line collector or a subsequent GUI run.
func (d *Desktop) monitorView() *MonitorView {
	return d.monitorSnapshot(nil)
}

// Copy samples and associate rows under the same lock. A subsequent stop
// or replacement must not join one collector's results to another's targets.
func (d *Desktop) monitorSnapshot(links *ConnectionView) *MonitorView {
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
			v.Compare = v.State == "waiting" && m.child.received == 17 && m.compare != nil
			d.last.canCompare = v.Compare
			v.Probing = m.child.probing && v.State != "detached"
			if d.last.state.state == "Running" && sameOwner(m.child.owner, d.last.state) && v.Registration == "approved" &&
				(v.State == "running" || v.State == "delayed" || v.State == "gap") {
				v.CanProbe = !v.Probing && len(d.last.state.peers) > 0
				v.CanPassive = v.Probing
				if v.Probing {
					now := time.Now().UTC()
					v.Samples = m.child.echo.snapshot(now)
					v.Paired = m.child.second != ""
					if links != nil && m.child.focus != m.child.second {
						links.Measuring = links.markMeasurement(d.last.state, d.previous, m.child.focus, 1)
						if v.Paired {
							links.SecondMeasuring = links.markMeasurement(d.last.state, d.previous, m.child.second, 2)
						}
					}
					if v.Paired {
						v.SecondSamples = m.child.other.snapshot(now)
					} else {
						_, choices := pairChoices(d.last.state, m.child.focus)
						v.CanPair = len(choices) > 0
					}
				}
			}
			d.last.canPair = v.CanPair
			d.last.canProbe, d.last.canPassive = v.CanProbe, v.CanPassive
		}
	} else if d.last != nil && d.last.state.state == "Running" && d.last.state.node != "" && d.last.state.profile != "" {
		if !sameOwner(m.lastOwner, d.last.state) {
			v = MonitorView{State: "stopped", Registration: "unknown"}
		}
		v.Action, v.Revision = "monitor-start", d.last.revision
		d.last.canStart = true
		v.Configure = m.configure != nil
		d.last.canConfigure = v.Configure
		d.last.canRenew = v.Registration == "rejected" || v.State == "expired"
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
	if child.received > 0 && child.received <= len(child.application) {
		child.application[child.received-1] = b
		child.received++
		return true
	}
	// Once a frame has started all remaining bytes belong to that frame,
	// even when a timestamp contains the other frame's marker.
	var version string
	if child.receiptPos != 0 || (b == windowsfull.MonitorReceipt && child.echo.pos == 0 && child.other.pos == 0) {
		if v.State != "running" && v.State != "buffering" && v.State != "delayed" && v.State != "gap" {
			return false
		}
		child.receipt[child.receiptPos] = b
		child.receiptPos++
		if child.receiptPos != len(child.receipt) {
			return true
		}
		child.receiptPos = 0
		var valid bool
		version, valid = windowsfull.ReceiptVersion(child.receipt)
		if !valid {
			return false
		}
		b = windowsfull.MonitorAcknowledged
	}
	if child.other.pos != 0 || child.echo.pos == 0 && b == windowsfull.MonitorSecondEcho {
		if child.other.pos == 0 {
			b = windowsfull.MonitorEcho
		}
		return child.probing && child.second != "" && child.other.accept(b, v, time.Now().UTC())
	}
	if child.echo.pos != 0 || b == windowsfull.MonitorEcho {
		return child.probing && child.focus != "" && child.echo.accept(b, v, time.Now().UTC())
	}
	preflight := v.State == "starting" || v.State == "waiting"
	v.Retrying = false
	switch b {
	case windowsfull.MonitorProbeExcluded:
		if v.State != "starting" || !child.probing {
			return false
		}
		child.probing = false
		v.ProbeExcluded = true
	case windowsfull.MonitorPollDelayed:
		if v.State != "waiting" || v.Registration != "pending" {
			return false
		}
		v.Retrying = true
	case windowsfull.MonitorApplication:
		if v.State != "starting" || child.received != 0 {
			return false
		}
		child.received = 1
	case windowsfull.MonitorTimedOut, windowsfull.MonitorUnverified, windowsfull.MonitorBusy, windowsfull.MonitorOffline, windowsfull.MonitorStorage:
		if !preflight {
			return false
		}
		v.State = map[byte]string{
			windowsfull.MonitorTimedOut: "expired", windowsfull.MonitorUnverified: "unverified",
			windowsfull.MonitorBusy: "busy", windowsfull.MonitorOffline: "unreachable", windowsfull.MonitorStorage: "storage",
		}[b]
		v.Registration = "unknown"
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
		v.ServerVersion = ""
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
			v.ServerVersion = ""
			v.State = "paused"
		case windowsfull.MonitorAcknowledged:
			now := time.Now().UTC()
			v.ServerVersion = version
			v.State, v.Registration, v.Receipt = "running", "approved", &now
		}
	default:
		return false
	}
	return true
}

func (m *desktopMonitor) launch(parent context.Context, s controlState, target windowsfull.MonitorTarget) bool {
	if m == nil || m.start == nil || parent == nil || parent.Err() != nil || s.state != "Running" || s.node == "" || s.profile == "" {
		return false
	}
	if target != (windowsfull.MonitorTarget{}) && !target.Valid() {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.child != nil || parent.Err() != nil {
		return false
	}
	ctx, cancel := context.WithCancel(parent)
	m.lastOwner = controlState{node: s.node, profile: s.profile, service: s.service, user: s.user}
	child := &monitorChild{cancel: cancel, done: make(chan struct{}), owner: m.lastOwner, probing: target.Focus != "", focus: target.Focus, second: target.SecondFocus}
	m.child = child
	m.status = MonitorView{State: "starting", Registration: "unknown"}
	go func() {
		defer close(child.done)
		defer cancel()
		err := m.start(ctx, child.owner, target, func(status byte) bool { return m.event(child, status) })
		m.mu.Lock()
		defer m.mu.Unlock()
		m.child = nil
		switch {
		// halt publishes stopping before it cancels the context. The
		// child can finish normally in that small unlocked interval.
		case (m.status.State == "stopping" || ctx.Err() != nil) && (err == nil || errors.Is(err, context.Canceled)):
			m.status = MonitorView{State: "stopped", Registration: "unknown"}
		case m.status.State == "unconfigured", m.status.Registration == "rejected",
			m.status.State == "expired", m.status.State == "unverified", m.status.State == "unreachable",
			m.status.State == "storage", m.status.State == "busy":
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
	var target windowsfull.MonitorTarget
	switch action {
	case "monitor-startup-on", "monitor-startup-off":
		return d.changeStartup(ctx, selection, action)
	case "monitor-probe", "monitor-pair", "monitor-passive":
		return d.changeProbe(ctx, selection, action)
	case "monitor-compare":
		m := d.monitor
		m.mu.Lock()
		child := m.child
		if !selection.canCompare || m.compare == nil || child == nil || child != selection.monitor ||
			m.status.State != "waiting" || child.received != 17 || !sameOwner(child.owner, selection.state) {
			m.mu.Unlock()
			return "refresh"
		}
		id, node := "fc-"+hex.EncodeToString(child.application[:]), string(child.owner.node)
		m.mu.Unlock()
		if m.compare(ctx, id, node) != nil {
			return "unavailable"
		}
		return "compared"
	case "monitor-stop":
		if selection.monitor == nil {
			return "refresh"
		}
	case "monitor-start", "monitor-configure":
		if !selection.canStart || selection.monitor != nil || (action == "monitor-configure" && (!selection.canConfigure || d.monitor.configure == nil)) {
			return "refresh"
		}
	default:
		return "unavailable"
	}
	var ok bool
	var err error
	if action == "monitor-configure" {
		target, ok, err = d.monitor.configure(ctx, d.setup, selection.canRenew)
		d.setup = false
		if ok && (!target.Valid() || target.Startup.Mode != 0 || target.Focus != "" || target.Renew && !selection.canRenew) {
			return "unavailable"
		}
	} else {
		ok, err = d.actions.confirm(ctx, prompt(action, ""))
	}
	if err != nil {
		return "unavailable"
	}
	if !ok {
		return "cancelled"
	}
	// Typing into the native form can outlive the original view. Acquire
	// fresh evidence and a fresh confirmation, then recheck after it. Never
	// extend the life of a stale observation just because a dialog was open.
	if action == "monitor-configure" && ctx.Err() == nil && time.Since(selection.at) > observationLifetime {
		check, cancel := context.WithTimeout(ctx, 8*time.Second)
		now, api, readErr := d.actions.read(check)
		cancel()
		if readErr != nil || api == nil || !now.same(selection.state) || ctx.Err() != nil {
			return "refresh"
		}
		selection = &observation{at: time.Now(), state: now}
		accepted, confirmErr := d.actions.confirm(ctx, "填写期间已重新核对本机，当前账号和连接未变化。继续提交刚才填写的监控申请？")
		if confirmErr != nil {
			return "unavailable"
		}
		if !accepted {
			return "cancelled"
		}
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
	if !d.monitor.launch(parent, state, target) {
		return "unavailable"
	}
	return "monitoring"
}

var errMonitor = errors.New("local collector unavailable")

// Both the existing focus and the new choice must still be independently
// identifiable in the current native menu. The web page supplies neither.
func pairChoices(s controlState, focus string) (exitChoice, []exitChoice) {
	var current exitChoice
	if focus == "" || focus == string(s.node) {
		return current, nil
	}
	for _, p := range s.peers {
		if string(p.id) != focus {
			continue
		}
		if current.id != "" || !safeShortName(p.label) {
			return exitChoice{}, nil
		}
		current = p
	}
	if current.id == "" {
		return current, nil
	}
	var choices []exitChoice
	for _, p := range s.peers {
		if p.id == current.id || p.id == s.node || p.id == "" || !safeShortName(p.label) {
			continue
		}
		if strings.EqualFold(p.label, current.label) {
			return exitChoice{}, nil
		}
		choices = append(choices, p)
	}
	return current, choices
}

// changeProbe never restarts the VPN or re-enrolls a writer. An approved
// parent owns a single child. Drain that exact run and release its local
// queue before resuming. Any change of account, service or selected peer
// invalidates the request, including during shutdown.
func (d *Desktop) changeProbe(ctx context.Context, o *observation, action string) string {
	pairing := action == "monitor-pair"
	adding := action == "monitor-probe" || pairing
	if o.monitor == nil || (adding && d.actions.choose == nil) || (pairing && (!o.canPair || !o.canPassive || o.monitor.second != "")) ||
		(action == "monitor-probe" && !o.canProbe) || (!adding && !o.canPassive) {
		return "refresh"
	}
	var choice, existing exitChoice
	var target windowsfull.MonitorTarget
	skipped, review := "probe-skipped", "probe-review"
	if adding {
		options := o.state.peers
		if pairing {
			skipped, review = "pair-skipped", "pair-review"
			existing, options = pairChoices(o.state, o.monitor.focus)
			if len(options) == 0 {
				return "refresh"
			}
		}
		idx, err := d.actions.choose(ctx, options, action)
		if err != nil {
			return "probe-picker"
		}
		if idx == -1 {
			return skipped
		}
		if idx < 0 || idx >= len(options) {
			return "probe-picker"
		}
		choice = options[idx]
		target.Focus = string(choice.id)
		if pairing {
			target.Focus, target.SecondFocus, target.EchoResults = string(existing.id), string(choice.id), true
		}
		if !target.Valid() || choice.id == o.state.node || !safeShortName(choice.label) {
			return "unavailable"
		}
	}
	text := prompt(action, choice.label)
	if pairing {
		text = "本轮轮换测量 “" + existing.label + "” 和 “" + choice.label + "”？\n\n将重启本窗口的采集器并清空本机预览，已上报的历史仍可查看。两台设备共享每小时 12 次上限，每台每 5 分钟最多一次 ICMP 回显。可能维持 NAT 映射或影响选路。\n\n恢复被动采集或退出桌面后清除两个选择。"
	}
	ok, err := d.actions.confirm(ctx, text)
	if err != nil {
		if !adding {
			return "tool-window"
		}
		return review
	}
	if !ok {
		if adding {
			return skipped
		}
		return "cancelled"
	}
	valid := func() bool {
		check, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		now, api, err := d.actions.read(check)
		if pairing {
			first, choices := pairChoices(now, target.Focus)
			if existing != first || !slices.Contains(choices, choice) {
				return false
			}
		}
		return err == nil && api != nil && check.Err() == nil && now.state == "Running" &&
			now.same(o.state) && sameOwner(o.monitor.owner, now) && (!adding || slices.Contains(now.peers, choice)) &&
			time.Since(o.at) <= observationLifetime
	}
	if !valid() || !d.monitor.haltApproved(o.monitor) {
		return "refresh"
	}
	select {
	case <-o.monitor.done:
	case <-time.After(10 * time.Second):
		return "stopping"
	case <-ctx.Done():
		return "stopping"
	}
	if !valid() {
		return "stopped-check"
	}
	d.mu.Lock()
	parent := d.ctx
	d.mu.Unlock()
	if !d.monitor.launch(parent, o.state, target) {
		return "stopped-check"
	}
	return "monitoring"
}

func (m *desktopMonitor) haltApproved(child *monitorChild) bool {
	m.mu.Lock()
	if child == nil || m.child != child || m.status.Registration != "approved" ||
		(m.status.State != "running" && m.status.State != "delayed" && m.status.State != "gap") {
		m.mu.Unlock()
		return false
	}
	m.status = MonitorView{State: "stopping", Registration: "unknown"}
	m.mu.Unlock()
	child.cancel()
	return true
}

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

func installedMonitor(ctx context.Context, state controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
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
	target.EchoResults = target.Focus != ""
	return followMonitor(cmd, binding, target, eventWriter{report, cancel})
}

// WaitDelay only bounds the shutdown of the process we spawned. There is
// no process-name search or access to the system service's stop handle.
func followMonitor(cmd *exec.Cmd, binding windowsfull.MonitorHello, target windowsfull.MonitorTarget, out eventWriter) error {
	frame, err := windowsfull.VersionedMonitorRequest(binding, target)
	if err != nil {
		return errMonitor
	}
	return followDesktopFrame(cmd, frame, out)
}

func followDesktopFrame(cmd *exec.Cmd, frame []byte, out eventWriter) error {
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
	n, writeErr := stdin.Write(frame)
	if n != len(frame) || writeErr != nil {
		out.cancel()
	}
	waitErr := cmd.Wait()
	if writeErr != nil || n != len(frame) || waitErr != nil {
		return errMonitor
	}
	return nil
}

func (d *Desktop) withoutService(message string) (Overview, error) {
	d.packetLast = nil
	d.surveyLast = nil
	d.hideDirectory()
	d.stopSharing()
	d.tray.Store(nil)
	d.last = nil
	d.previous = nil
	d.trail = linkHistory{}
	if v := d.monitorView(); v != nil && (v.Action == "monitor-stop" || v.State == "stopping") {
		return Overview{
			At: time.Now().UTC(), Service: windowsfull.ServiceSnapshot{State: "unknown", Location: "unknown", Startup: "unknown"},
			Network: Network{State: "unknown"}, Versions: localVersions(""), Monitor: v,
		}, nil
	}
	return Overview{}, errors.New(message)
}
