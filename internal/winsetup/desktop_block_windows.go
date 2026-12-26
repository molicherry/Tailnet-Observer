//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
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

func (n desktopNotice) detail() string {
	return n.code + "　" + n.title + "。" + n.help
}

func desktopAdvice(err error) (desktopNotice, bool) {
	if errors.Is(err, errDesktopSession) {
		return desktopNotice{"MON11", "无法核实当前用户的旧客户端", "请检查其他登录会话或重复启动的客户端，确认由原用户退出后重试。"}, true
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
