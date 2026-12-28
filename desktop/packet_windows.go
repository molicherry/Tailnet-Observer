package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"golang.org/x/sys/windows"
)

type packetWorker func(context.Context, controlState, pathMember, bool) (linkcheck.Report, error)

type PacketDevice struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

type PacketPanel struct {
	Devices []PacketDevice    `json:"devices"`
	DNS     bool              `json:"dns"`
	Last    string            `json:"last,omitempty"`
	Result  *linkcheck.Report `json:"result,omitempty"`
}

type packetResult struct {
	child  *monitorChild
	target pathMember
	report linkcheck.Report
	at     time.Time
}

func (d *Desktop) packetPanel(o *observation, v *MonitorView) *PacketPanel {
	if d.actions == nil || d.actions.packet == nil || o == nil || o.monitor == nil || v == nil || v.Registration != "approved" ||
		(v.State != "running" && v.State != "delayed" && v.State != "gap") || o.state.state != "Running" || o.state.prefs.loggedOut || !o.state.prefs.want ||
		o.revision == "" || v.Revision != o.revision || !sameOwner(o.monitor.owner, o.state) {
		d.packetLast = nil
		return nil
	}
	if d.pathSalt == "" {
		d.pathSalt = rand.Text()
	}
	p := &PacketPanel{DNS: o.state.prefs.dns, Devices: []PacketDevice{}}
	o.packet = map[string]pathMember{}
	for _, m := range o.state.pathPeers {
		// pathMembers has already excluded duplicate labels, shared peers and
		// ambiguous addresses. Packet handles are separate from routing handles.
		if !m.online || m.pub.IsZero() || !m.ip.Is4() || !protocol.IsTailnetIP(m.ip) || !deviceLabel.MatchString(m.name) {
			continue
		}
		sum := sha256.Sum256([]byte("packet/v1\x00" + d.pathSalt + "\x00" + string(o.state.profile) + "\x00" + string(o.state.node) + "\x00" + m.id + "\x00" + m.pub.String() + "\x00" + m.ip.String()))
		ref := hex.EncodeToString(sum[:16])
		o.packet[ref] = m
		p.Devices = append(p.Devices, PacketDevice{Key: ref, Name: m.name})
		if r := d.packetLast; r != nil && r.child == o.monitor && r.target == m && time.Since(r.at) >= 0 && time.Since(r.at) < 5*time.Minute {
			p.Last = ref
			p.Result = &r.report
		}
	}
	if p.Result == nil {
		d.packetLast = nil
	}
	return p
}

func (d *Desktop) packetActive(o *observation) bool {
	m := d.monitor
	if m == nil || o.monitor == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.child == o.monitor && sameOwner(o.state, o.monitor.owner) && m.status.Registration == "approved" &&
		(m.status.State == "running" || m.status.State == "delayed" || m.status.State == "gap")
}

// Only cancellation of the currently presented request may run concurrently
// with the serialized Control/Inspect worker. No new action is queued.
func (d *Desktop) cancelMeasurement(kind, revision string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if kind != d.measurementKind || d.packetCancel == nil || revision == "" || d.packetRevision != revision {
		return "refresh"
	}
	d.packetCancel()
	return kind + "-canceling"
}

func (d *Desktop) beginMeasurement(parent context.Context, o *observation, kind string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	d.mu.Lock()
	if d.closing || ctx.Err() != nil {
		d.mu.Unlock()
		cancel()
		return nil, nil
	}
	d.packetCancel, d.packetRevision, d.measurementKind = cancel, o.revision, kind
	d.mu.Unlock()
	// The child represents this specific approved enrollment. Loss of the
	// monitor closes only this diagnostic, never a newer monitoring job.
	if done := o.monitor.done; done != nil {
		go func() {
			select {
			case <-done:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	return ctx, func() {
		cancel()
		d.mu.Lock()
		d.packetCancel, d.packetRevision, d.measurementKind = nil, "", ""
		d.mu.Unlock()
	}
}

func (d *Desktop) checkSelection(ctx context.Context, o *observation, targets []pathMember) bool {
	check, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	s, _, err := d.actions.read(check)
	if err != nil || check.Err() != nil || !s.same(o.state) || s.surveyNetwork != o.state.surveyNetwork || !d.packetActive(o) {
		return false
	}
	for _, m := range targets {
		if !slices.Contains(s.pathPeers, m) {
			return false
		}
	}
	return len(targets) > 0
}

func (d *Desktop) controlPacket(parent context.Context, o *observation, cmd string) string {
	if len(cmd) > 48 || d.actions.confirm == nil || d.actions.read == nil || d.actions.packet == nil || !d.packetActive(o) {
		return "unavailable"
	}
	fields := strings.Split(cmd, ":")
	if len(fields) != 3 || fields[0] != "packet" || fields[1] != "ip" && fields[1] != "dns" {
		return "unavailable"
	}
	m, ok := o.packet[fields[2]]
	dns := fields[1] == "dns"
	if !ok || !m.online || len(fields[2]) != 32 || dns && !o.state.prefs.dns {
		return "unavailable"
	}
	ctx, finish := d.beginMeasurement(parent, o, "packet")
	if finish == nil {
		return "unavailable"
	}
	defer finish()
	message := "现在检查与 " + m.name + " 的连接吗？\n\n仅本次发送 3 个隧道内 IPv4 回显包（44、1228、44 字节，设置不分片）。可能维持 NAT 或改变路径。同一设备 5 分钟内只能检查一次，和其他主动测量共享额度。"
	if dns {
		message += "\n\n还会用系统解析器查询该设备的 MagicDNS 全名。查询可能交给上游 DNS。"
	} else {
		message += "\n\n不会查询设备域名。"
	}
	message += "\n\n结果仅在本机短时展示，不调整网络设置。"
	yes, e := d.actions.confirm(ctx, message)
	if ctx.Err() != nil || e == nil && !yes {
		return "cancelled"
	}
	if e != nil {
		return "unavailable"
	}
	if time.Since(o.at) > observationLifetime || !d.checkSelection(ctx, o, []pathMember{m}) || time.Since(o.at) > observationLifetime {
		return "refresh"
	}
	d.packetLast = nil
	task, stop := context.WithTimeout(ctx, 17*time.Second)
	now := time.Now()
	result, e := d.actions.packet(task, o.state, m, dns)
	err := task.Err()
	stop()
	if ctx.Err() != nil || result.Status == linkcheck.Canceled {
		return "cancelled"
	}
	if err != nil || result.Status == linkcheck.Expired {
		return "packet-expired"
	}
	if e != nil || !result.Valid(dns) {
		return "packet-unavailable"
	}
	switch result.Status {
	case linkcheck.Disabled:
		return "packet-disabled"
	case linkcheck.Budget:
		return "packet-budget"
	case linkcheck.Complete:
		if result.Started < now.UnixMilli() || result.Ended > time.Now().UnixMilli() || !d.checkSelection(ctx, o, []pathMember{m}) {
			return "refresh"
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.closing || ctx.Err() != nil {
			return "cancelled"
		}
		d.packetCancel, d.packetRevision = nil, ""
		d.packetLast = &packetResult{child: o.monitor, target: m, report: result, at: time.Now()}
		return "packet-complete"
	}
	return "packet-unavailable"
}

func installedPacket(ctx context.Context, s controlState, m pathMember, dns bool) (linkcheck.Report, error) {
	var none linkcheck.Report
	path, ok := s.service.MonitorExecutable()
	if !ok || m.pub.IsZero() {
		return none, errMonitor
	}
	binding, ok := s.service.MonitorBinding(string(s.node))
	if !ok {
		return none, errMonitor
	}
	grant := windowsfull.PacketGrant{Binding: binding, Peer: m.id, Address: m.ip, SystemDNS: dns, Witness: sha256.Sum256([]byte(m.pub.String()))}
	frame, e := grant.Frame()
	if e != nil {
		return none, errMonitor
	}
	raw, e := runMeasurement(ctx, path, "--desktop-check", frame, linkcheck.MaxBytes)
	if e != nil {
		return none, errMonitor
	}
	result, ok := linkcheck.Parse(raw, dns)
	if !ok {
		return none, errMonitor
	}
	return result, nil
}

// Both one-shot workers use inherited handles with a bounded reply. Neither
// can pass a destination, profile or comparison code via the command line.
func runMeasurement(ctx context.Context, path, operation string, frame []byte, limit int) ([]byte, error) {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(child, path, "full-run", operation)
	cmd.Dir = filepath.Dir(path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	var raw []byte
	out := eventWriter{report: func(b byte) bool {
		if len(raw) >= limit+1 {
			return false
		}
		raw = append(raw, b)
		return true
	}, cancel: cancel}
	if e := followDesktopFrame(cmd, frame, out); e != nil || child.Err() != nil {
		return nil, errMonitor
	}
	return raw, nil
}
