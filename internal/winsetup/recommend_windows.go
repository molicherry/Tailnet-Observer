//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

// Start with the outcome of the inspection. The more detailed method view
// starts unselected, even when the recommendation is available.
func recommendedSteps(r Report, preview bool, unavailable string) setupSteps {
	s := newSetupSteps(r, preview, unavailable)
	s.page, s.guided = recommendStep, true
	return s
}

// Pending file operations only prevent removal of the original installation.
// Offer the normal migration explicitly, before the user makes a choice.
// If removal was offered and selected the complete preflight still runs.
func (s *setupSteps) checkOptionalRemoval(err error) {
	if !s.canCombine() || err == nil {
		return
	}
	s.canAdopt, s.acknowledged = false, false
	if errors.Is(err, errOwnerReboot) {
		s.deferredRemoval = "Windows 有待处理的文件。可先保留原版安装，重启后再决定是否卸载。"
	} else {
		s.deferredRemoval = "暂时无法核实卸载条件。此次保留原版，安装后可从更多选项重新检查。"
	}
}

func (s setupSteps) recommendation(p pageText) pageText {
	switch s.eligible {
	case clean:
		p.heading, p.next = "安装 Tailnet Observer", "安装(&I)"
		p.description = "这台电脑还没有安装 Tailscale。安装完成后即可登录。"
		if s.openAfter {
			p.next = "安装并打开(&I)"
			p.description = "安装后自动打开客户端。用 Tailscale 账号登录即可连接。"
		}
		p.footer = "安装可能短暂影响网络。请先保存工作。安装程序不会自动重启电脑。"
	case preserve:
		p.heading, p.next = "保留现有 Tailscale 配置", "保留配置并安装(&I)"
		p.description = "已找到这台电脑的 Tailscale。会保留设备身份、地址和设置。"
		if s.prepared {
			p.description = "安装文件已准备好。继续时会先检查原来的连接和备份条件。"
		}
		if s.prepared && s.openAfter {
			p.description = "文件已准备好。先检查连接和备份条件，确认迁移成功后打开客户端。"
		} else if s.openAfter {
			p.description = "保留设备身份、地址和设置。确认迁移成功后会打开客户端。"
		}
		p.footer = "切换前会再次确认。请先保存工作，准备系统快照和不依赖 VPN 的登录方式。"
		if s.canCombine() && s.acknowledged {
			p.next = "安装并移除原版(&I)"
		}
	case resume:
		p.heading, p.next = "继续上次的安装", "查看安装进度(&R)"
		p.description = "已有安装记录。请先核对上次的结果，再决定是否继续。"
		p.footer = "请保留已安装的程序和备份。仅查看进度不会替你确认保留新版。"
	default:
		p.heading, p.next = "暂时无法安装", "重新检查(&R)"
		p.description = "此次检查没有更改现有安装或 VPN。"
		p.body = customerText(s.finding)
		p.footer = "处理上面的问题后再检查。若仍无法继续，请将诊断日志交给管理员。"
	}
	if s.preview {
		p.next = "结束预览(&F)"
	}
	return p
}

func (s setupSteps) recommendedPanels() []setupPanel {
	switch s.eligible {
	case clean:
		return []setupPanel{
			{"安装应用和网络服务", "在 Program Files 安装桌面客户端、网络服务、Wintun 驱动和命令行工具。", "computer"},
			{"登录后连接设备", "打开客户端，用 Tailscale 账号登录。无需另外安装原版。", "switch"},
			{"监控同步可稍后开启", "不开启同步也能使用 VPN。安装不会申请监控权限。", "chart"},
		}
	case preserve:
		keep := setupPanel{"保留原版安装和备份", "这次不会卸载原版。请保留原有文件，以便在需要时恢复。", "shield"}
		if s.deferredRemoval != "" {
			keep.note = s.deferredRemoval
		}
		if s.canCombine() {
			keep = setupPanel{"是否移除原版由你决定", "不勾选会保留原版。卸载后不能再通过迁移向导恢复原版。", "shield"}
		}
		return []setupPanel{
			{"备份后试用新客户端", "VPN 和远程桌面可能短暂断开。15 分钟内确认连接和业务，超时自动回退。", "switch"},
			keep,
		}
	case resume:
		return []setupPanel{
			{"先核对上次的进度和备份", "请勿重新登录或自行删除文件。更新恢复组件前会单独征求同意。", "shield"},
			{"正在试用时仍按原截止时间回退", "确认现有连接和常用业务正常后，再决定是否保留新版。", "switch"},
		}
	}
	return nil
}

// Strip only diagnostic prefixes on already allowlisted UI text. Never pass
// arbitrary error strings, process output, paths or log lines to this helper.
var diagnosticPrefix = regexp.MustCompile("(?m)^(([A-Z]{2,8}[0-9]{2}|MSI [0-9]{4})[ 　]+)+")

func customerText(message string) string {
	return strings.TrimSpace(diagnosticPrefix.ReplaceAllString(message, ""))
}

func installationHelp(cause error, checks diagnosticLog, trace attemptTrace) string {
	var removal removalPreflight
	var notice windowsfull.WizardNotice
	switch {
	case errors.As(cause, &removal):
		return customerText(ownershipAdvice(removal.cause)) + "\r\n\r\nVPN 未切换。也可以保留原版，暂不选择自动卸载。"
	case len(checks.issues) > 0 && checks.firstHelp != "":
		return "检查未通过，尚未切换 VPN。\r\n\r\n" + customerText(checks.firstHelp)
	case errors.As(cause, &notice) && notice.Instructions() != "":
		return notice.Instructions()
	case errors.Is(cause, ErrExplained):
		return "请保留现有程序和备份，重新检查上次的安装进度。若无法连接，请从独立控制台核对 VPN 和恢复记录，不要重复切换。"
	case len(trace) > 0 && trace[len(trace)-1].detail != "":
		return customerText(trace[len(trace)-1].detail)
	default:
		return "未能确认安装结果。请保留现有程序和备份，重新检查本机状态。"
	}
}

// Rechecking always leaves this view and discards any prior consent. Opening
// details is read-only and returns to the same explanation.
func offerProblem(ctx context.Context, explanation string, logNow func(context.Context) error) error {
	for ctx.Err() == nil {
		choice, err := showSteps(ctx, setupSteps{page: problemStep, finding: customerText(explanation)})
		if err != nil {
			return err
		}
		switch choice {
		case recheck:
			return errRecheck
		case details:
			if err := logNow(ctx); err != nil {
				return err
			}
		default:
			return ErrExplained
		}
	}
	return ctx.Err()
}
