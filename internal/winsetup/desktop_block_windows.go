//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"fmt"
)

// Only fixed observations can reach the wizard and its in-memory report.
// A missing tray icon says nothing about the process or either executable.
type desktopBlock string

const (
	desktopStarting     desktopBlock = "MON03"
	desktopInteractive  desktopBlock = "MON04"
	desktopChanged      desktopBlock = "MON05"
	desktopTray         desktopBlock = "MON06"
	desktopWindow       desktopBlock = "MON07"
	desktopExiting      desktopBlock = "MON08"
	desktopImage        desktopBlock = "MON09"
	desktopAgent        desktopBlock = "MON10"
	desktopUnresponsive desktopBlock = "MON13"
)

func (b desktopBlock) Error() string { return "desktop update paused: " + string(b) }
func (b desktopBlock) Unwrap() error { return errDesktopBusy }

type desktopNotice struct {
	code, title, help string
}

// Only count live processes after the path, session, non-elevated token and
// owner of each one have been verified. Never use a child process, window
// visibility or launch order to guess which client to shut down.
type duplicateClients int

func (n duplicateClients) Error() string { return "multiple verified desktop processes" }
func (n duplicateClients) Unwrap() error { return errDesktopSession }

type clientCheck string

const (
	checkProcessList  clientCheck = "MON16"
	checkProcessImage clientCheck = "MON17"
	checkSession      clientCheck = "MON18"
	otherSession      clientCheck = "MON19"
	checkOwner        clientCheck = "MON20"
	otherOwner        clientCheck = "MON21"
	elevatedClient    clientCheck = "MON22"
	clientDisappeared clientCheck = "MON23"
	checkOldDesktop   clientCheck = "MON24"
	checkFullHost     clientCheck = "MON25"
)

func (c clientCheck) Error() string { return "cannot verify desktop process: " + string(c) }
func (c clientCheck) Unwrap() error { return errDesktopSession }

func clientAdvice(err error) desktopNotice {
	var n duplicateClients
	if errors.As(err, &n) && n > 1 {
		return desktopNotice{"MON15", fmt.Sprintf("同一目录有 %d 个桌面进程", n),
			"请勿重复启动。若仍未退出，先保存工作，再注销 Windows 并重新登录。注销会关闭应用并断开远程桌面。"}
	}
	var c clientCheck
	errors.As(err, &c)
	switch c {
	case checkProcessList:
		return desktopNotice{string(c), "无法完整读取进程列表", "请稍候重试。若持续失败，请核对系统访问策略，保留原有防护。"}
	case checkProcessImage:
		return desktopNotice{string(c), "无法核实桌面进程或程序路径", "请等待程序启动或退出完成。不要按名称结束进程或更改文件权限。"}
	case checkSession:
		return desktopNotice{string(c), "无法读取 Windows 登录会话", "请在运行客户端的 Windows 桌面中打开安装包。"}
	case otherSession:
		return desktopNotice{string(c), "客户端在另一个 Windows 会话中", "请在原会话正常退出客户端。断开远程桌面连接不会注销该会话。"}
	case checkOwner:
		return desktopNotice{string(c), "无法核实桌面进程的账号或权限", "请在原用户桌面正常退出客户端，保留现有权限设置。"}
	case otherOwner:
		return desktopNotice{string(c), "客户端和安装进程的 Windows 账号不同", "请由运行客户端的用户先正常退出桌面程序，然后重试。"}
	case elevatedClient:
		return desktopNotice{string(c), "旧客户端正在以提升权限运行", "请从原客户端正常退出。更新后用日常 Windows 账号打开桌面程序。"}
	case clientDisappeared:
		return desktopNotice{string(c), "桌面进程在检查期间发生变化", "请等待程序启动或退出完成再试，暂时不要重复启动。"}
	case checkOldDesktop:
		return desktopNotice{string(c), "旧桌面组件复核未通过", "请保留现有程序和备份，查看诊断日志中的 MON02。"}
	case checkFullHost:
		return desktopNotice{string(c), "无法再次确认 Full 服务或安装目录", "请在诊断日志核对 FULL 和 PLAN，不要停止系统 VPN。"}
	}
	return desktopNotice{"MON11", "无法核实当前用户的旧客户端", "请检查其他登录会话或重复启动的客户端，确认由原用户退出后重试。"}
}

func (n desktopNotice) detail() string {
	return n.code + "　" + n.title + "。" + n.help
}

func desktopAdvice(err error) (desktopNotice, bool) {
	if errors.Is(err, errDesktopSession) {
		return clientAdvice(err), true
	}
	if !errors.Is(err, errDesktopBusy) {
		return desktopNotice{}, false
	}
	var b desktopBlock
	errors.As(err, &b)
	switch b {
	case desktopStarting:
		return desktopNotice{string(b), "尚未找到旧版主窗口", "请等客户端完成启动或退出后重试。"}, true
	case desktopInteractive:
		return desktopNotice{string(b), "旧版窗口仍在处理交互", "请返回客户端处理打开的对话框，确认操作完成后重试。"}, true
	case desktopChanged:
		return desktopNotice{string(b), "无法安全关闭旧版窗口", "请检查是否重复启动。若托盘仍在，请从托盘退出桌面程序后重试。"}, true
	case desktopTray:
		return desktopNotice{string(b), "旧版托盘尚未关闭", "请先完成当前操作。若仍能使用托盘，可选“退出桌面程序”后重试。"}, true
	case desktopWindow:
		return desktopNotice{string(b), "旧版主窗口未完成关闭", "若窗口和托盘都不见了，确认没有传输后可直接重试。向导会再次请求正常退出。"}, true
	case desktopExiting:
		return desktopNotice{string(b), "旧版窗口已关闭，桌面进程仍在退出", "请稍候再试，不必重新打开旧版或强制结束进程。"}, true
	case desktopImage:
		return desktopNotice{string(b), "无法独占桌面程序文件", "请稍候重试。若反复出现，请检查是否有其他程序占用 Observer-Desktop.exe。"}, true
	case desktopAgent:
		return desktopNotice{string(b), "无法独占采集器文件", "请稍候重试。若反复出现，请核对是否另行运行了 observer-agent-full.exe。"}, true
	case desktopUnresponsive:
		return desktopNotice{string(b), "旧版主窗口暂时没有响应", "本次未发送关闭请求。请等客户端恢复响应后再试。"}, true
	default:
		return desktopNotice{"MON12", "桌面组件尚未空闲", "请检查是否有多个客户端或采集器正在运行，稍后重试。"}, true
	}
}

// Retry only the desktop transaction the user already selected. A retry
// starts at host and package verification. No staging handles, window
// IDs, service actions or authorization to switch the VPN are reused.
func withDesktopRetry(ctx context.Context, trace *attemptTrace, run func() error,
	ask func(context.Context, setupSteps) (route, error), logNow func(context.Context) error) error {
	for ctx.Err() == nil {
		err := run()
		notice, paused := desktopAdvice(err)
		if !paused || errors.Is(err, errDialog) || errors.Is(err, errPackage) || errors.Is(err, errChanged) {
			return err
		}
		trace.add(stepFailed)
		(*trace)[len(*trace)-1].detail = notice.detail()
		for {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			choice, e := ask(ctx, setupSteps{page: desktopRetryStep, notice: notice})
			if e != nil {
				return e
			}
			switch choice {
			case "":
				return ErrExplained
			case details:
				if e := logNow(ctx); e != nil {
					return e
				}
				continue
			case recheck:
			default:
				return errDialog
			}
			break
		}
	}
	return ctx.Err()
}
