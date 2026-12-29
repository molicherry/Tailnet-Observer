//go:build windows && amd64

package winsetup

import (
	"fmt"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"time"
)

const (
	prepareUpdate route = "prepare-update"
	switchUpdate  route = "switch-update"
	keepUpdate    route = "keep-update"
	undoUpdate    route = "undo-update"
)

// Maintenance is never an installation method. Use the observed source
// throughout the operation, including blocked or interrupted updates.
type updateOrigin uint8

const (
	noUpdate updateOrigin = iota
	retainedUpdate
	convertedUpdate
	cleanUpdate
	unknownUpdate
)

func originFor(k windowsfull.ManagedKind) updateOrigin {
	switch k {
	case windowsfull.ManagedOwner:
		return convertedUpdate
	case windowsfull.ManagedClean:
		return cleanUpdate
	}
	return unknownUpdate
}
func (u updateOrigin) title() string {
	switch u {
	case retainedUpdate:
		return "保留原版的迁移安装"
	case convertedUpdate:
		return "独立安装 · 已从原版迁移"
	case cleanUpdate:
		return "全新安装 · 独立运行"
	}
	return "安装来源待核实"
}

func (s setupSteps) updatePage() bool { return s.page >= updateStep && s.page <= updateDoneStep }
func (s setupSteps) updateAllowed() bool {
	if !s.updatePage() || s.preview || s.origin < retainedUpdate || s.origin > cleanUpdate || s.finding != "" {
		return false
	}
	switch s.page {
	case updateStep:
		return s.eligible == prepareUpdate
	case updateSwitchStep:
		return s.eligible == switchUpdate
	case updateKeepStep:
		return s.eligible == keepUpdate && !s.deadline.IsZero()
	case updateUndoStep:
		return s.eligible == undoUpdate
	}
	return false
}
func (s setupSteps) needsConsent() bool {
	return s.canCombine() || s.availableConversion() || s.updateAllowed() && s.page != updateStep
}
func (s setupSteps) consentText() string {
	if s.canCombine() {
		return "有快照和独立控制台，允许短暂断网并在确认后卸载原版(&A)"
	}
	switch s.page {
	case updateKeepStep:
		return "我已验证网络和常用业务，确认保留新版(&A)"
	case updateUndoStep:
		return "已有独立控制台，允许暂时断开 VPN 并恢复旧版 Full(&A)"
	case updateSwitchStep:
		return "已保存工作，备有快照和独立控制台，允许短暂断网(&A)"
	}
	return "已备份，有独立控制台，允许暂时断开 VPN 连接(&A)"
}
func (s setupSteps) updateNext(now time.Time) (route, bool) {
	if s.page == updateDoneStep && !s.preview && s.eligible == desktopOnly {
		return desktopOnly, true
	}
	if !s.updateAllowed() {
		return "", true
	}
	if s.needsConsent() && !s.acknowledged {
		return "", false
	}
	if s.page == updateKeepStep && !now.Before(s.deadline) {
		return "", true
	}
	return s.eligible, true
}
func remainingLabel(d time.Duration) string {
	sec := min(900, max(0, int((d+time.Second-1)/time.Second)))
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

func (s setupSteps) updateText(p pageText) pageText {
	p.description = s.origin.title() + "   /   Windows x64"
	switch s.page {
	case updateStep:
		p.heading, p.step, p.next = "更新 Windows Full", "1 / 3", "准备更新(&N)"
		p.footer = "先检查和准备文件，VPN 保持连接。下一步由你决定何时切换。"
		if s.origin == retainedUpdate {
			p.footer = "准备时可能重启恢复服务。VPN 保持连接，下一步再确认切换。"
		}
		if !s.updateAllowed() {
			p.heading, p.next = "更新前需要处理", "关闭(&F)"
			p.footer = s.finding
		}
	case updateSwitchStep:
		p.heading, p.step, p.next = "准备就绪，确认切换", "2 / 3", "开始更新(&U)"
		p.footer = "切换后 15 分钟内需确认业务。未确认、取消或中途重启会恢复旧版 Full。"
	case updateKeepStep:
		p.heading, p.step, p.next = "请验证网络连接", remainingLabel(time.Until(s.deadline)), "保留新版(&K)"
		p.footer = "右上角为剩余确认时间。关闭窗口、选择回退或超时，都会恢复旧版 Full。"
	case updateUndoStep:
		p.heading, p.step, p.next = "有一次更新尚未确认", "恢复", "恢复旧版(&R)"
		p.footer = "本次只恢复旧版 Full。会短暂中断 VPN，保留节点身份和监控配置。"
	case updateDoneStep:
		p.heading, p.step, p.next = "Windows Full 更新完成", "完成", "打开客户端(&O)"
		p.footer = "原来的设备、监控配置和采集授权保留。可在“网络设备”中查看连接质量。"
	}
	return p
}

func (s setupSteps) updatePanels() []setupPanel {
	switch s.page {
	case updateStep:
		if !s.updateAllowed() {
			title := "已识别本机安装"
			if s.origin == unknownUpdate {
				title = "无法确认安装来源"
			}
			return []setupPanel{{title, "请保留现有程序和备份，按下方提示处理后重新检查。", "computer"},
				{"查看本机检查结果", "点击“诊断日志”查看检查编号。请勿重新登录、卸载或删除程序目录。", "shield"}}
		}
		first := setupPanel{"更新网络核心和桌面客户端", "沿用现有账号、设备身份和设置。无需卸载或重新登录。", "switch"}
		if s.origin == convertedUpdate {
			first.note = "保留已迁移的节点与备份，继续由 Observer 管理网络服务。"
		}
		if s.origin == cleanUpdate {
			first.note = "沿用现有独立服务、设备身份和设置。无需安装原版客户端。"
		}
		return []setupPanel{first, {"查看连接质量", "有可用样本时显示被动丢包估算、延迟和抖动，主动探测仍可选。", "chart"},
			{"保留旧版以便回退", "核对安装来源、签名和网络状态，验证通过后再切换。", "shield"}}
	case updateSwitchStep:
		return []setupPanel{{"接下来会短暂断网", "VPN 将重启，远程桌面可能断开。请先保存工作，完成文件传输。", "switch"},
			{"准备好独立的恢复入口", "确保可以使用本机或云控制台，并已创建可还原的系统快照。", "shield"}}
	case updateKeepStep:
		return []setupPanel{{"原节点已重新连接", "新版核心已启动，设备身份、地址和网络设置核对通过。", "computer"},
			{"请从原来的入口验证", "尝试连接常用设备，打开业务应用。使用远程桌面时请验证可以重新登录。", "chart"}}
	case updateUndoStep:
		return []setupPanel{{"请先查看原更新窗口", "若刚才的窗口仍在，请回到那里检查连接。此处无法代为确认更新。", "computer"},
			{"需要撤销这次更新时", "只使用已核实的旧版程序和当前设备状态。已有恢复进程将优先完成。", "shield"}}
	case updateDoneStep:
		return []setupPanel{{"新版网络核心已保留", "已核对节点身份和网络设置，原设备继续使用。", "shield"},
			{"桌面客户端已就绪", "打开客户端即可查看设备、连接路径和最近流量。", "chart"}}
	}
	return nil
}
