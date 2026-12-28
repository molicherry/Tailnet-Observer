package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

type surveyWorker func(context.Context, controlState, []pathMember) (relaysurvey.Report, error)

type SurveyPanel struct {
	Devices    []PacketDevice      `json:"devices"`
	Last       []string            `json:"last,omitempty"`
	Result     *relaysurvey.Report `json:"result,omitempty"`
	Comparison string              `json:"comparison,omitempty"`
}

type surveyResult struct {
	child      *monitorChild
	network    string
	targets    []pathMember
	refs       []string
	report     relaysurvey.Report
	comparison string
}

// Reuse only the already approved, unambiguous device selection. The
// purpose-specific handles are not interchangeable with routing or ICMP.
func (d *Desktop) surveyPanel(o *observation, packet *PacketPanel) *SurveyPanel {
	if packet == nil || o == nil || d.actions == nil || d.actions.survey == nil || !ingest.ValidID(o.state.surveyNetwork) || !d.packetActive(o) {
		d.surveyLast = nil
		return nil
	}
	p := &SurveyPanel{Devices: []PacketDevice{}}
	o.survey = make(map[string]pathMember, len(packet.Devices))
	for _, device := range packet.Devices {
		m, ok := o.packet[device.Key]
		if !ok || !m.online || m.name != device.Name {
			continue
		}
		sum := sha256.Sum256([]byte("survey/v1\x00" + d.pathSalt + "\x00" + o.state.surveyNetwork + "\x00" + device.Key))
		ref := hex.EncodeToString(sum[:16])
		o.survey[ref] = m
		p.Devices = append(p.Devices, PacketDevice{Key: ref, Name: m.name})
	}
	last := d.surveyLast
	d.surveyLast = nil
	if last == nil || last.child != o.monitor || last.network != o.state.surveyNetwork || len(last.refs) != len(last.targets) {
		return p
	}
	age := time.Since(time.UnixMilli(last.report.Ended))
	if age < 0 || age >= 5*time.Minute {
		return p
	}
	for i, ref := range last.refs {
		if m, ok := o.survey[ref]; !ok || m != last.targets[i] {
			return p
		}
	}
	p.Last, p.Result, p.Comparison = last.refs, &last.report, last.comparison
	d.surveyLast = last
	return p
}

func (d *Desktop) controlSurvey(parent context.Context, o *observation, cmd string) string {
	if len(cmd) > 105 || d.actions.confirm == nil || d.actions.read == nil || d.actions.survey == nil || !d.packetActive(o) || !ingest.ValidID(o.state.surveyNetwork) {
		return "unavailable"
	}
	fields := strings.Split(cmd, ":")
	if len(fields) != 4 || fields[0] != "survey" || fields[1] == "" || fields[1] == fields[2] || fields[3] != "" && !relaysurvey.ValidCode(fields[3]) {
		return "unavailable"
	}
	code := fields[3]
	refs := fields[1:3]
	if refs[1] == "" {
		refs = refs[:1]
	}
	targets := make([]pathMember, len(refs))
	ids := make([]string, len(refs))
	names := make([]string, len(refs))
	for i, ref := range refs {
		m, ok := o.survey[ref]
		if !ok || len(ref) != 32 || !m.online || m.pub.IsZero() || m.id == string(o.state.node) || !deviceLabel.MatchString(m.name) {
			return "unavailable"
		}
		targets[i], ids[i], names[i] = m, m.id, m.name
	}
	ctx, finish := d.beginMeasurement(parent, o, "survey")
	if finish == nil {
		return "unavailable"
	}
	defer finish()
	message := "现在验证 " + strings.Join(names, "、") + " 的私有中继转发吗？\n\n请确认这些设备运行了受信的 Observer DERP。每台仅连接 Tailnet TCP 33433，使用两条短连接，最多三轮互发 1024 字节测试数据。可能维持 NAT 或改变物理路径。每台消耗一节共享额度，五分钟内不可重测。"
	if code != "" {
		message += "\n\n将生成可手动分享的双端对照记录，包含时间、样本和本轮可关联的设备引用。"
	}
	message += "\n\n结果仅在本机短时展示，不上传，不调整选路。"
	yes, e := d.actions.confirm(ctx, message)
	if ctx.Err() != nil || e == nil && !yes {
		return "cancelled"
	}
	if e != nil {
		return "unavailable"
	}
	if time.Since(o.at) > observationLifetime || !d.checkSelection(ctx, o, targets) || time.Since(o.at) > observationLifetime {
		return "refresh"
	}
	d.surveyLast = nil
	task, stop := context.WithTimeout(ctx, 17*time.Second)
	started := time.Now()
	result, e := d.actions.survey(task, o.state, slices.Clone(targets))
	taskErr := task.Err()
	stop()
	if ctx.Err() != nil || result.Status == relaysurvey.Canceled {
		return "cancelled"
	}
	if taskErr != nil {
		return "survey-expired"
	}
	if e != nil || !result.Valid(len(refs)) {
		return "survey-unavailable"
	}
	switch result.Status {
	case relaysurvey.Disabled:
		return "survey-disabled"
	case relaysurvey.Budget:
		return "survey-budget"
	case relaysurvey.Complete, "partial":
	default:
		return "survey-unavailable"
	}
	if result.Started < started.UnixMilli() || result.Ended > time.Now().UnixMilli() || !d.checkSelection(ctx, o, targets) {
		return "refresh"
	}
	r := &surveyResult{child: o.monitor, network: o.state.surveyNetwork, targets: targets, refs: slices.Clone(refs), report: result}
	if code != "" {
		export, ok := result.Compare(code, r.network, string(o.state.node), ids)
		if !ok {
			return "survey-unavailable"
		}
		raw, err := json.Marshal(export)
		if err != nil {
			return "survey-unavailable"
		}
		r.comparison = string(raw)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || ctx.Err() != nil {
		return "cancelled"
	}
	d.packetCancel, d.packetRevision = nil, ""
	d.surveyLast = r
	return "survey-" + result.Status
}

func installedSurvey(ctx context.Context, s controlState, targets []pathMember) (relaysurvey.Report, error) {
	var none relaysurvey.Report
	path, ok := s.service.MonitorExecutable()
	if !ok {
		return none, errMonitor
	}
	binding, ok := s.service.MonitorBinding(string(s.node))
	if !ok {
		return none, errMonitor
	}
	grant := windowsfull.SurveyGrant{Binding: binding, Network: s.surveyNetwork}
	for _, m := range targets {
		if !m.online || m.pub.IsZero() {
			return none, errMonitor
		}
		grant.Sites = append(grant.Sites, windowsfull.SurveySite{Peer: m.id, Address: m.ip, Witness: sha256.Sum256([]byte(m.pub.String()))})
	}
	frame, e := grant.Frame()
	if e != nil {
		return none, errMonitor
	}
	raw, e := runMeasurement(ctx, path, "--desktop-survey", frame, relaysurvey.MaxBytes)
	if e != nil || !bytes.HasSuffix(raw, []byte("\n")) {
		return none, errMonitor
	}
	result, ok := relaysurvey.ParseReport(raw[:len(raw)-1], len(targets))
	if !ok {
		return none, errMonitor
	}
	return result, nil
}
