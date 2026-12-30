//go:build windows && amd64

package winsetup

import (
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// The compatibility decision is immutable for the lifetime of the window.
// A radio button can select an eligible route, never manufacture one.
type setupStep uint8

const (
	welcomeStep setupStep = iota
	methodStep
	reviewStep
	completeStep
	desktopStep
	desktopRetryStep
	ownershipStep
	progressStep
	updateStep
	updateSwitchStep
	updateKeepStep
	updateUndoStep
	recommendStep
	problemStep
	originalOnlineStep
)

type setupSteps struct {
	origin          updateOrigin
	notice          desktopNotice
	deadline        time.Time
	page            setupStep
	eligible        route
	viewing         route
	chosen          route
	prepared        bool
	preview         bool
	finding         string
	completed       string
	restartRequired bool
	migrated        bool
	installed       bool
	updating        bool
	independent     bool
	residualBundle  bool
	canAdopt        bool
	acknowledged    bool
	expanded        bool
	guided          bool
	openAfter       bool
	deferredRemoval string
}

func newSetupSteps(r Report, preview bool, unavailable string) setupSteps {
	s := setupSteps{eligible: r.Action, preview: preview, prepared: r.Prepared}
	switch r.Action {
	case clean:
		s.finding = "未检测到原版服务、程序或历史状态。可以直接安装，无需先安装 Tailscale。"
	case preserve:
		s.finding = "检测到原版 Tailscale " + r.Original + "。为保护原节点和配置，不能直接全新安装。"
		if r.Prepared {
			s.finding = r.explanation()
		}
	case resume:
		s.finding = r.explanation()
	default:
		s.eligible = blocked
		s.finding = r.explanation()
	}
	if unavailable != "" {
		s.eligible, s.finding = blocked, unavailable
	}
	return s
}

func (s *setupSteps) choose(r route) bool {
	if s.page != methodStep || !validMethod(r) {
		return false
	}
	s.viewing, s.chosen = r, ""
	if r != s.eligible {
		return false
	}
	s.chosen = r
	return true
}

func (s setupSteps) canCheck() bool {
	return !s.preview && (s.page == recommendStep || s.page == problemStep || s.page == originalOnlineStep || s.page == welcomeStep || s.page == methodStep || s.page == reviewStep || s.page == desktopStep || s.page == desktopRetryStep || s.page == updateStep || s.page == updateUndoStep)
}

func (s setupSteps) moreAvailable() bool {
	return !s.preview && (s.page == desktopStep && s.eligible == configure || s.page == recommendStep && validMethod(s.eligible))
}

func (s setupSteps) condition() string {
	if !validMethod(s.viewing) || s.viewing == s.eligible || s.eligible == blocked {
		return s.finding
	}
	switch s.viewing {
	case clean:
		return "全新安装要求没有原版和迁移记录。请保留现有文件，选择标有“可用”的方式。"
	case preserve:
		if s.eligible == resume {
			return "已有迁移记录。请先查看原记录，若已恢复原版，可从那里重新开始迁移。"
		}
		return "迁移需要有正在运行的原版客户端。首次使用可直接选择全新安装。"
	default:
		return "未发现需要恢复的迁移记录。请使用标有“可用”的方式。"
	}
}

func validMethod(r route) bool {
	return r == clean || r == preserve || r == resume
}

func completedInstall(restart bool) setupSteps {
	message := "从开始菜单打开 Tailnet Observer Desktop，登录 Tailscale 并检查连接。"
	if restart {
		message = "请先保存工作，方便时正常重启电脑。\r\n\r\n重启后，重新打开这份安装包。按页面提示安装并打开客户端，登录 Tailscale 并检查连接。"
	}
	return setupSteps{page: completeStep, restartRequired: restart, completed: message +
		"\r\n\r\n桌面客户端安装好后，如没有快捷方式，可在安装目录中打开 Observer-Desktop.exe。"}
}

func (s *setupSteps) back() {
	s.acknowledged = false
	switch s.page {
	case reviewStep:
		s.page = methodStep
	case methodStep:
		s.page = welcomeStep
		if s.guided {
			s.page, s.chosen, s.viewing = recommendStep, "", ""
			s.expanded = false
		}
	}
}

// A closed window, preview, failed check or unselected method cannot
// authorize a write. Only the final action returns an executable route.
func (s *setupSteps) next() (route, bool) {
	if s.updatePage() {
		return s.updateNext(time.Now())
	}
	switch s.page {
	case recommendStep:
		// The action label names the only eligible route. Showing this page
		// never selects a method in the optional, detailed installer view.
		if s.preview {
			return "", true
		}
		if !validMethod(s.eligible) {
			return recheck, true
		}
		if s.canCombine() && s.acknowledged {
			return preserveAndAdopt, true
		}
		return s.eligible, true
	case problemStep:
		return recheck, true
	case welcomeStep:
		s.page = methodStep
	case methodStep:
		if s.eligible == blocked {
			return "", true
		}
		if validMethod(s.chosen) && s.chosen == s.eligible {
			s.page = reviewStep
		}
	case reviewStep:
		if s.preview || !validMethod(s.chosen) || s.chosen != s.eligible {
			return "", true
		}
		if s.canCombine() {
			if !s.acknowledged {
				return "", false
			}
			return preserveAndAdopt, true
		}
		return s.chosen, true
	case completeStep, originalOnlineStep:
		return "", true
	case ownershipStep:
		if s.availableConversion() && s.acknowledged {
			return takeOwnership, true
		}
		return "", !s.availableConversion()
	case progressStep:
		return "", false
	case desktopRetryStep:
		if !s.preview && s.notice.code != "" {
			return recheck, true
		}
		return "", true
	case desktopStep:
		if !s.preview && s.eligible == configure {
			return desktopOnly, true
		}
		return "", true
	}
	return "", false
}

func (s setupSteps) canCombine() bool {
	return (s.page == recommendStep || s.page == reviewStep && s.chosen == preserve) && s.eligible == preserve &&
		s.canAdopt && !s.preview && !s.migrated && !s.independent
}

func (s setupSteps) availableConversion() bool {
	return s.page == ownershipStep && s.eligible == takeOwnership && s.migrated &&
		s.canAdopt && !s.independent && !s.preview
}

func (s setupSteps) canReviewBundle() bool {
	return s.page == desktopStep && s.eligible == configure && s.migrated &&
		s.independent && s.residualBundle && !s.preview
}

func (s setupSteps) canReviewConversion() bool {
	return s.page == desktopStep && s.eligible == configure && s.migrated &&
		!s.independent && !s.preview
}

type pageText struct {
	title, heading, step, description, body, footer, next string
}

type setupPanel struct{ title, note, symbol string }

func (s setupSteps) panels() []setupPanel {
	if s.updatePage() {
		return s.updatePanels()
	}
	if s.page == recommendStep {
		return s.recommendedPanels()
	}
	if s.canCombine() {
		return []setupPanel{
			{"先备份并试用 Full", "请在 15 分钟内核对原节点、远程连接和业务。未确认会自动回退。", "shield"},
			{"确认业务后自动卸载原版 Tailscale", "由 Observer 接管服务。保留备份，卸载后不能再通过迁移向导恢复原版。", "switch"},
		}
	}
	switch s.page {
	case welcomeStep:
		return []setupPanel{
			{"全新安装", "直接安装独立网络服务、驱动和桌面客户端。无需预装 Tailscale。", "computer"},
			{"迁移已有设备", "保留原节点和设置。支持的安装来源可在迁移确认后自动移除原版。", "switch"},
			{"继续或恢复", "找回上次的迁移进度，核对备份和自动回退时间。", "shield"},
		}
	case ownershipStep:
		if s.availableConversion() {
			return []setupPanel{
				{"移除官方安装，保留本机身份", "由 Observer 管理服务和驱动文件。提交前再次核对节点、地址和网络设置。", "switch"},
				{"准备独立控制台和可还原的系统快照", "转换后不能再通过迁移向导恢复原版。请先保存工作，确认可以临时中断网络。", "shield"},
			}
		}
	case desktopRetryStep:
		if s.notice.code == "MON15" {
			return []setupPanel{
				{s.notice.title, s.notice.help, "computer"},
				{"重新登录后，直接打开安装包", "无需先打开旧客户端。选择“更新并打开”，向导会重新核对进程和文件。", "shield"},
			}
		}
		return []setupPanel{
			{s.notice.title, s.notice.help, "computer"},
			{"重试时会先核对文件", "确认旧版已退出，桌面和采集器文件均可替换后，才会备份并更新。", "shield"},
		}
	case desktopStep:
		first := setupPanel{"桌面客户端", "首次打开时会安装桌面组件。可管理连接、查看设备和流量统计。", "computer"}
		if s.installed {
			first = setupPanel{"桌面客户端已就绪", "打开后可管理连接和查看流量。首次使用请登录，迁移设备沿用原身份。", "computer"}
		}
		monitor := setupPanel{"按需同步监控数据", "在客户端中开启同步，经服务器管理员批准后开始。不启用也能使用 VPN。", "chart"}
		if s.updating {
			first = setupPanel{"更新桌面客户端", "自动关闭旧版、备份并打开新版。请先完成文件传输和弹窗操作。系统 VPN 保持连接。", "switch"}
			monitor.title = "保留已有设置"
			monitor.note = "桌面程序内的任务会中断。更新后可在客户端查看同步状态并恢复共享。"
		}
		return []setupPanel{first, monitor}
	}
	return nil
}

func (s setupSteps) text() pageText {
	title := "Tailnet Observer · Windows Full " + release.WindowsCoreBase
	if s.preview {
		title += " · 只读预览"
	}
	p := pageText{title: title, next: "下一步(&N) >"}
	if s.updatePage() {
		return s.updateText(p)
	}
	switch s.page {
	case recommendStep:
		p = s.recommendation(p)
	case originalOnlineStep:
		p.heading, p.next = "旧版 Full 已在线", "关闭(&F)"
		p.description = "未安装新版。已核对原设备、地址和网络设置，可以继续使用。"
		p.body = s.finding
		p.footer = "需要打开客户端时，请从开始菜单打开 Tailnet Observer Desktop。无需重新登录。"
	case problemStep:
		p.heading, p.next = "本次安装未完成", "重新检查(&R)"
		p.description = "重新检查只会读取当前状态，不会重复安装或切换 VPN。"
		p.body = s.finding
		p.footer = "请保留原有程序和备份。如仍无法继续，可将诊断日志交给管理员。"
	case welcomeStep:
		p.heading, p.step = "欢迎使用 Windows Full 安装向导", "1 / 3"
		p.description = "适用于 Windows x64 · 版本 " + release.WindowsCoreBase

		p.footer = "下一步查看本机可用的安装方式。现在不会更改服务或网络。"
		if s.canCheck() {
			p.footer = "下一步查看安装方式。遇到问题可直接打开“诊断日志”，不会安装程序或切换 VPN。"
		}
	case methodStep:
		p.heading, p.step = "选择安装方式", "2 / 3"
		p.description = "点击任一方式查看条件。选择标有“可用”的方式后可继续。"
		p.footer = s.condition()
		if s.canCheck() && s.viewing == "" {
			p.footer += " 点击“诊断日志”可只读检查并复制结果。"
		}
		if s.eligible == blocked {
			p.description = "当前无法继续。请先处理下方提示，再点击“重新检查”。"
			p.next = "关闭(&F)"
		}
	case reviewStep:
		p.step = "3 / 3"
		p.description = "请核对将要进行的操作。可以返回上一步或取消。"
		switch s.chosen {
		case clean:
			p.heading, p.next = "准备全新安装", "安装(&I)"
			if s.openAfter {
				p.next = "安装并打开(&I)"
			}
			p.body = "安装位置\r\n系统的 Program Files 目录下的 Tailnet Observer Full\r\n\r\n安装内容\r\n网络服务、Wintun 驱动、桌面客户端、命令行和监控组件。\r\n\r\n安装后请打开桌面客户端登录。安装程序不会自动重启电脑。"
			p.footer = "安装可能影响网络连接。请保存工作，确保可以从本机控制台操作并恢复系统。"
		case preserve:
			p.heading, p.next = "准备保留原节点迁移", "准备迁移(&M)"
			p.body = "将安装 Windows Full 和独立恢复程序，保留原版及原有身份。\r\n\r\n接下来会检查恢复服务和备份条件。真正停服前需要再次确认，届时 VPN 和远程桌面可能中断。\r\n\r\n切换后请在 15 分钟内核对原节点、远程连接和业务。未确认会触发回退。"
			p.footer = "请先保存工作，准备可还原快照、独立控制台和维护窗口。"
			if s.prepared {
				p.heading, p.next = "继续准备迁移", "检查并继续(&M)"
				p.body = "已准备迁移组件，未发现迁移记录。将检查原版、签名和版本，不会覆盖安装。若需更新空闲恢复组件，会另行征求同意。\r\n\r\n通过检查后仍需单独确认切换。届时 VPN 和远程桌面可能中断。\r\n\r\n切换后请在 15 分钟内核对原节点和业务。未确认会触发回退。"
			}
			if s.canCombine() {
				p.heading, p.next = "迁移到独立的 Windows Full", "迁移并转独立(&M)"
				p.description = "保留本机节点、地址和配置。切换前仍会单独确认。"
				p.body = ""
				p.footer = "VPN 和远程桌面可能中断。若需保留原版和回退入口，请选“仅迁移”。"
			}
			if s.openAfter {
				p.description = "安装完成后打开客户端。切换 VPN 前仍会单独确认。"
			}
		case resume:
			p.heading, p.next = "继续或恢复已有迁移", "查看迁移(&R)"
			p.body = "将核对原有记录和配套恢复程序。25d 已恢复原版时，可单独确认更新恢复组件，此步不会中断 VPN。\r\n\r\n如果仍在试用，原截止时间保持不变。只有核对身份和业务后才能保留。\r\n\r\nFull 文件缺失或版本不符时，请用原配恢复程序回退。"
			p.footer = "请保留原版、备份和恢复目录。恢复前请先保存工作。"
		}
		if s.preview {
			p.next = "结束预览(&F)"
		}
	case completeStep:
		p.heading, p.next = "Windows Full 已安装", "完成(&F)"
		p.description = "Windows Installer 已完成安装。"
		if s.restartRequired {
			p.heading, p.next = "重启后继续安装", "关闭(&F)"
			p.description = "网络组件需要重启才能生效。关闭向导不会重启电脑。"
		}
		p.body = s.completed
		p.footer = "监控同步可以稍后在客户端开启。不开启同步也能使用 VPN。"
	case desktopRetryStep:
		p.heading, p.next = "桌面更新已暂停", "重试更新(&R)"
		p.description = "已保留旧版文件  /  无需停止系统 VPN"
		p.footer = "托盘图标消失后，客户端可能仍在退出。请按上方提示操作，无需停止 VPN。"
		if s.notice.code == "MON15" {
			p.footer = "未发送关闭请求。请保存工作，按上方提示退出 Windows 会话，无需退出 Tailscale 账号。"
		}
	case desktopStep:
		p.heading, p.next = "Windows Full 已在运行", "打开客户端(&O)"
		if !s.installed {
			p.next = "安装并打开客户端(&O)"
		}
		p.description = "网络服务已就绪   /   Windows x64"
		if s.independent {
			p.description = "全新安装 · 独立运行   /   网络核心已就绪"
			if s.migrated {
				p.description = "独立安装 · 已从原版迁移   /   网络核心已就绪"
			}
		} else if s.migrated {
			p.description = "保留身份迁移   /   原版安装仍保留"
		}
		p.footer = "关闭安装器不会断开 VPN。需要设置登录启动或查看诊断时，请展开“更多选项”。"
		if s.updating {
			p.heading, p.next = "更新桌面客户端", "更新并打开(&O)"
			p.footer = "原有监控配置和授权保留。更新桌面不会切换 VPN 或更改托盘启动设置。"
		}
		if s.migrated && !s.independent {
			p.footer = "请勿手动卸载原版。如需移除，请在“更多选项”中选择“转为独立安装”。"
		} else if s.canReviewBundle() {
			p.description = "独立安装 · 已接管服务   /   原版卸载待核对"
			p.footer = "请在“更多选项”中选择“检查原版登记”。无需重新迁移，请勿手动卸载或删除文件。"
		}
	case ownershipStep:
		p.heading, p.description = "转为独立安装", "保留当前节点身份，交由 Tailnet Observer 管理网络服务"
		p.next = "确认转换(&I)"
		p.footer = "VPN 和远程桌面可能断开。失败时将请求系统回滚，驱动异常可能需要从快照恢复。"
		if !s.availableConversion() {
			p.heading, p.next = "暂时无法转为独立安装", "返回(&B)"
			p.description = "已保留现有安装，未更改 VPN"
			p.body = s.finding
			p.footer = "可以继续使用当前 Full 客户端。请勿自行卸载 Tailscale 或删除恢复目录。"
		}
	case progressStep:
		p.heading, p.description = s.completed, "Windows Full   /   正在处理"
		p.step = "00:00"
		p.body, p.footer = s.finding, "请保持电脑开启，等待向导完成核验。"
	}
	if s.preview {
		p.description = "只读预览 · 不会安装、迁移或切换 VPN。"
	}
	// Keep multiple read-only findings together in the fixed-height footer.
	p.footer = strings.ReplaceAll(p.footer, "\n", " ")
	return p
}
