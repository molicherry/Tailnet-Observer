//go:build !observer_container && !android

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/internal/linuxpaths"
	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
)

func startSurvey(parent context.Context, action action, plan relayprobe.Plan) error {
	if !relayprobe.Allowed() {
		return errors.New("本机已禁用主动测量。请让本机管理员核对 " + relayprobe.DisableFile)
	}
	if !checked(parent, "bin/observer-agent-full") {
		return errCore
	}
	ctx, stop := context.WithTimeout(parent, 15*time.Second)
	defer stop()
	if plan.ValidCheck() {
		if (action.name != "diagnose" && action.name != "diagnose-dns") || plan.SystemDNS != (action.name == "diagnose-dns") || plan.Sites[0].IPv4.String() != action.value {
			return errInput
		}
		fmt.Fprintln(os.Stderr, "本机单次体检 · 3 个内层 IPv4 ICMP 包，可能维持 NAT 或改变路径。按 Ctrl+C 取消。")
		if plan.SystemDNS {
			fmt.Fprintln(os.Stderr, "将用系统解析器核对该设备的 MagicDNS 名称，查询可能到达上游。")
		}
	} else {
		if action.name != "survey" || !plan.Valid() {
			return errInput
		}
		fmt.Fprintln(os.Stderr, "仅测本次指定的中继。可能维持 NAT 或改变物理路径。按 Ctrl+C 取消。")
	}
	var raw string
	err := relayprobe.Authorize(ctx, plan, func(input *os.File) error {
		var err error
		raw, err = runWithInput(ctx, input, linuxpaths.Runuser(), "-u", "observer-full", "--", root+"/bin/observer-agent-full", "full-survey", writer)
		return err
	})
	if ctx.Err() != nil {
		return errors.New("本次主动测量已取消或到期。已预留的额度不会返还")
	}
	if plan.ValidCheck() {
		result, ok := linkcheck.Parse([]byte(raw), plan.SystemDNS)
		if err != nil || !ok {
			return errors.New("无法核实体检结果。请核对本机采集配置和程序版本")
		}
		if err := showPacket(os.Stdout, result); err != nil {
			return errCore
		}
		if result.Status != linkcheck.Complete {
			return errors.New("本次未完成，不能据此判断网络故障")
		}
		return nil
	}
	report, ok := relaysurvey.ParseReport([]byte(raw), len(plan.Sites))
	if err != nil || !ok {
		return errors.New("无法核实本次测量。请检查本机授权及采集服务，勿立即重复发起")
	}
	if showSurvey(os.Stdout, report) != nil {
		return errCore
	}
	if len(report.Sites) > 0 {
		if err := shareSurvey(os.Stdout, action, plan, report); err != nil {
			return errCore
		}
	}
	if report.Status != relaysurvey.Complete {
		return errors.New("本次未能完成全部站点的验证")
	}
	return nil
}
