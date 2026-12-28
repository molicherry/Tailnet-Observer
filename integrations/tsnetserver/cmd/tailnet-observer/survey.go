package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
	"tailscale.com/ipn/ipnstate"
)

// The administrator supplies the entire allowlist every time. No target is
// discovered from a remote dashboard, a link selection or a saved profile.
func parseSurvey(args []string) (action, error) {
	if len(args) < 3 || len(args) > 3+relaysurvey.MaxSites || args[0] != "survey" || args[1] != "--confirm" {
		return action{}, errInput
	}
	_, targets, ok := parseSurveyTargets(args[2:])
	if !ok {
		return action{}, errInput
	}
	for i, v := range targets {
		ip, ok := tailIP(v)
		if !ok || !relayprobe.CandidateIP(ip) || i > 0 && v == targets[0] {
			return action{}, errInput
		}
	}
	return action{name: "survey", value: strings.Join(args[2:], " ")}, nil
}

func surveyPlan(a action, old, st *ipnstate.Status, now time.Time) (relayprobe.Plan, error) {
	packet := a.name == "diagnose" || a.name == "diagnose-dns"
	if (a.name != "survey" && !packet) || !same(old, st) || st.CurrentTailnet == nil || st.Self == nil || !st.HaveNodeKey || !st.TUN || !old.TUN {
		return relayprobe.Plan{}, errInput
	}
	p := relayprobe.Plan{Network: string(st.CurrentTailnet.StableID), Self: string(st.Self.ID)}
	_, targets, ok := parseSurveyTargets(strings.Split(a.value, " "))
	if !ok {
		return relayprobe.Plan{}, errInput
	}
	for _, raw := range targets {
		ip, ok := tailIP(raw)
		before, e := selected(old, raw, false, now)
		current, err := selected(st, raw, false, now)
		if e != nil || err != nil || !ok || before != current {
			return relayprobe.Plan{}, errInput
		}
		p.Sites = append(p.Sites, relayprobe.Candidate{Node: string(current), IPv4: ip})
	}
	if packet {
		if len(p.Sites) != 1 || a.value != p.Sites[0].IPv4.String() {
			return relayprobe.Plan{}, errInput
		}
		p.Check, p.SystemDNS = true, a.name == "diagnose-dns"
		if !p.ValidCheck() {
			return relayprobe.Plan{}, errInput
		}
	} else if !p.Valid() {
		return relayprobe.Plan{}, errInput
	}
	return p, nil
}

func surveyLabel(outcome string) string {
	switch outcome {
	case relaysurvey.Complete:
		return "转发已核实"
	case relaysurvey.Canceled:
		return "已取消"
	case relaysurvey.Disabled:
		return "本机已禁用主动测量"
	case relaysurvey.Timeout:
		return "测量步骤超时"
	case relaysurvey.Expired:
		return "测量窗口已结束"
	case relaysurvey.CloseFailed:
		return "已验证转发，关闭未确认"
	case relaysurvey.Budget:
		return "目标处于冷却期，或并发、小时额度不足"
	case relaysurvey.Unavailable:
		return "请核对本机采集配置、网络身份和测量权限"
	default:
		return "转发未能核实"
	}
}

func showSurvey(out io.Writer, r relaysurvey.Report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "私有中继 · 本机单次测量  %s 至 %s UTC\n",
		time.UnixMilli(r.Started).UTC().Format("2006-01-02 15:04:05.000"),
		time.UnixMilli(r.Ended).UTC().Format("2006-01-02 15:04:05.000"))
	if len(r.Sites) == 0 {
		fmt.Fprintln(&b, surveyLabel(r.Status))
	} else {
		fmt.Fprintln(&b, "按输入顺序。每轮由本站两条连接互发 1024 字节，握手不计入往返。")
		for _, v := range r.Sites {
			fmt.Fprintf(&b, "候选 %d  %s  已发起 %d/%d  已核实 %d  单机往返", v.Position, surveyLabel(v.Outcome), v.Attempts, relaysurvey.Rounds, v.Verified())
			if len(v.Samples) == 0 {
				fmt.Fprint(&b, " —")
			}
			for _, d := range v.Samples {
				fmt.Fprintf(&b, "  %s", d)
			}
			if v.BelowResolution > 0 {
				fmt.Fprintf(&b, "  %d 次低于计时精度", v.BelowResolution)
			}
			fmt.Fprintln(&b)
		}
		fmt.Fprintln(&b, "仅证明本机到候选站点的转发情况。不能据此判断双端业务延迟或丢包率。未调整选路。")
	}
	_, e := io.WriteString(out, b.String())
	return e
}
