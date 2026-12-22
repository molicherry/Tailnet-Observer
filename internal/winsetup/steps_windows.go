//go:build windows && amd64

package winsetup

import (
	"strings"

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
)

type setupSteps struct {
	page      setupStep
	eligible  route
	viewing   route
	chosen    route
	prepared  bool
	preview   bool
	finding   string
	completed string
	migrated  bool
	installed bool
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
	return !s.preview && (s.page == welcomeStep || s.page == methodStep || s.page == reviewStep || s.page == desktopStep)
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
	message := "下一步\r\n请以普通用户身份打开 Observer-Desktop.exe，登录 Tailscale 并检查连接。"
	if restart {
		message = "需要重启才能完成配置。\r\n请保存工作，在维护窗口自行重启。随后重新打开完整安装包，选择“打开客户端”，使用普通账号在 Observer-Desktop.exe 中登录。"
	}
	return setupSteps{page: completeStep, completed: message +
		"\r\n\r\n需要监控此设备时，请在私网面板选择“采集器 → 添加采集器 → Windows Full”。"}
}

func (s *setupSteps) back() {
	switch s.page {
	case reviewStep:
		s.page = methodStep
	case methodStep:
		s.page = welcomeStep
	}
}

// A closed window, preview, failed check or unselected method cannot
// authorize a write. Only the final action returns an executable route.
func (s *setupSteps) next() (route, bool) {
	switch s.page {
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
		return s.chosen, true
	case completeStep:
		return "", true
	case desktopStep:
		if !s.preview && s.eligible == configure {
			return configure, true
		}
		return "", true
	}
	return "", false
}

type pageText struct {
	title, heading, step, description, body, footer, next string
}

func (s setupSteps) text() pageText {
	title := "Tailnet Observer · Windows Full " + release.WindowsCoreBase
	if s.preview {
		title += " · 只读预览"
	}
	p := pageText{title: title, next: "下一步(&N) >"}
	switch s.page {
	case welcomeStep:
		p.heading, p.step = "欢迎使用 Windows Full 安装向导", "1 / 3"
		p.description = "适用于 Windows x64 · 版本 " + release.WindowsCoreBase
		p.body = "第一次使用？\r\n直接安装网络服务、驱动、桌面客户端和采集程序。安装完成后，使用自己的账号登录。\r\n\r\n已有 Tailscale？\r\n向导会检查能否保留当前节点身份，并在切换前准备回退。\r\n\r\n如果上次迁移还未完成，可以继续处理原有记录。"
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
		case resume:
			p.heading, p.next = "继续或恢复已有迁移", "查看迁移(&R)"
			p.body = "将校验与本次迁移配套的独立恢复程序，读取原有记录。\r\n\r\n如果仍在试用，原截止时间保持不变。只有核对身份和业务后才能保留。\r\n\r\n如果 Full 文件缺失或版本不符，只能通过已核验的恢复程序回退。"
			p.footer = "请保留原版、备份和恢复目录。恢复前请先保存工作。"
		}
		if s.preview {
			p.next = "结束预览(&F)"
		}
	case completeStep:
		p.heading, p.next = "Windows Full 已安装", "完成(&F)"
		p.description = "Windows Installer 已完成安装。"
		p.body = s.completed
		p.footer = "采集器需要单独注册。登录 VPN 不会自动开通监控上报。"
	case desktopStep:
		p.heading, p.next = "Windows Full 已在运行", "配置监控(&M)"
		p.description = "Tailnet Observer · 桌面客户端与可选监控"
		p.body = "请选择“打开客户端”或“配置监控”。两项都会安装或更新桌面客户端。请先从托盘退出旧版 Observer。已核验的旧版会独立备份，保留 VPN、身份和恢复记录。\r\n\r\n打开客户端即可管理连接与设置。配置监控将另行询问服务器地址，接收端批准后自动开始采集。"
		if s.installed {
			p.body = "Tailnet Observer Desktop 已就绪。\r\n\r\n选择“打开客户端”管理网络。新设备请先登录 Tailscale，保留身份迁移的设备无需重复登录。\r\n\r\n需要上报时选择“配置监控”，填写服务器私网地址。接收端批准后自动开始采集。"
		}
		p.footer = "跳过不会断开 VPN 或提交申请。以后可打开 Tailnet Observer Desktop，点击“配置监控”。"
		if !s.installed {
			p.footer = "选择“打开客户端”可另行设置或还原登录时的托盘启动项。跳过不会改动任何组件。"
		}
	}
	if s.preview {
		p.description = "只读预览 · 不会安装、迁移或切换 VPN。"
	}
	// Keep multiple read-only findings together in the fixed-height footer.
	p.footer = strings.ReplaceAll(p.footer, "\n", " ")
	return p
}
