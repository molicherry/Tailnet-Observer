package main

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// The operator sees the current record, with no lock held. A decision only
// applies to that exact record. Never restart a trial or reset recovery
// attempts just because the launcher was opened a second time.
type winWizard struct {
	run         func(context.Context, command) (transaction, error)
	prepare     func(context.Context, transaction) error
	node        func(context.Context, transaction) (string, error)
	ask         func(string) (bool, error)
	restoreOnly bool
	independent bool
}

var errWizardRestored = errors.New("identity did not match, verified rollback to the original")

func (w winWizard) step(parent context.Context, prior transaction, action, expected string) (transaction, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	cmd := command{action: action, id: prior.ID, expected: expected}
	if action != "status" {
		cmd.prior = &prior
	}
	if action == "plan" || action == "begin" {
		cmd.preserve = true
	}
	return winOperator(ctx, cmd, w.run)
}

func (w winWizard) open(ctx context.Context) (transaction, error) {
	t, err := w.step(ctx, transaction{}, "status", "")
	if err != nil {
		return t, err
	}
	if t.ID != "" && (!t.valid() || !t.preserves()) {
		return t, errState
	}
	if w.independent && (w.restoreOnly || t != (transaction{})) {
		// Never resume, confirm or undo an existing trial in this mode.
		return t, errState
	}
	if w.restoreOnly {
		switch t.Phase {
		case committed, awaitingIdentity, verified:
			ok, err := w.ask("无法核对配套的 Full 文件\n\n本次只能恢复原版。恢复时 VPN 及远程桌面可能中断。请先保存工作并准备好独立控制台。尚在试用时，选择“否”不会延长试用期限。\n\n现在恢复原版吗？")
			if err != nil {
				return t, err
			}
			if !ok {
				return t, errKit
			}
			return w.step(ctx, t, "rollback", "")
		default:
			return t, errKit
		}
	}
	switch t.Phase {
	case "", restored:
		ok, err := w.ask("允许准备自动恢复吗？\n\n此步不会断开 VPN。安装程序会核对原连接和签名，必要时安装恢复服务。如果试用后没有确认保留，服务会恢复原版。\n\n请先备好可还原快照，确保有不依赖 VPN 的登录方式、可以短暂断网，并在另一台设备记下原节点和地址。\n\n选“是”准备恢复，切换前会再次询问。选“否”保留已准备的文件，稍后再装。")
		if err != nil || !ok {
			return t, err
		}
		c, cancel := context.WithTimeout(ctx, time.Minute)
		err = w.prepare(c, t)
		cancel()
		if err != nil {
			return t, err
		}
		if _, err := w.step(ctx, t, "plan", ""); err != nil {
			return t, err
		}
		ok, err = w.ask("现在切换 VPN 吗？\n\n检查已通过。选“是”将备份设置、停止原版并试用 Windows Full。VPN 和远程桌面可能中断。请先保存工作，核对常用业务、远程桌面、DNS 和路由。\n\n首次启动核验最多需要 60 秒。15 分钟内未确认保留，系统会自动恢复原版。\n\n选“否”暂不切换，稍后可重新打开安装包。")
		if err != nil || !ok {
			return t, err
		}
		t, err = w.step(ctx, t, "begin", "")
		if err != nil || t.Phase != awaitingIdentity || !t.preserves() {
			return t, errors.Join(err, errState)
		}
	case committed:
		ok, err := w.ask("当前使用 Windows Full\n\n恢复原版会中断 VPN 及依赖它的连接。请确认已保存工作且独立控制台可用。\n\n现在恢复原版吗？")
		if err != nil || !ok {
			return t, err
		}
		return w.step(ctx, t, "rollback", "")
	case awaitingIdentity, verified:
		// Continue with the original deadline.
	default:
		return t, errState
	}
	deadline := t.Start.deadline().Local().Format("2006-01-02 15:04:05 MST")
	if t.Phase == awaitingIdentity {
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		id, err := w.node(c, t)
		cancel()
		if err != nil || !ingest.ValidID(id) || hash([]byte(id)) != t.Original.Identity.Node {
			back, e := w.step(ctx, t, "rollback", "")
			if e == nil && back.Phase == restored {
				return back, errWizardRestored
			}
			return back, errors.Join(errIdentity, e)
		}
		ok, err := w.ask("核对原节点\n\n当前稳定节点 ID\n" + id + "\n\n请从独立设备确认原节点和地址仍一致且双向可达。不要重新登录。选择“否”立即恢复原版。\n截止时间 " + deadline + "\n\n核对通过了吗？")
		if err != nil {
			return t, err
		}
		if !ok {
			return w.step(ctx, t, "rollback", "")
		}
		t, err = w.step(ctx, t, "verify", id)
		if err != nil || t.Phase != verified {
			return t, errors.Join(err, errState)
		}
	}
	prompt := "业务均已验证，保留新版吗？"
	if w.independent {
		prompt = "确认业务正常，并允许安装程序在复核通过后自动卸载原版 Tailscale、转为独立 Full 吗？\n转换时网络可能再次短暂中断。原版卸载后不能通过迁移向导恢复。"
	}
	ok, err := w.ask("确认业务后保留 Windows Full\n\n请实际验证远程桌面登录、所需应用、DNS、路由和无人值守。选择“否”立即恢复原版。未确认时由独立服务处理回退。\n截止时间 " + deadline + "\n\n" + prompt)
	if err != nil {
		return t, err
	}
	if !ok {
		return w.step(ctx, t, "rollback", "")
	}
	return w.step(ctx, t, "confirm", "")
}

func (h nativeWindows) wizardNode(ctx context.Context, t transaction) (string, error) {
	u, err := h.unit(ctx)
	if err != nil || !u.valid() || !u.full || !u.running || u.instance != t.Invocation {
		return "", errIdentity
	}
	client := windowsTransport(u)
	defer client.CloseIdleConnections()
	var status localStatus
	if readLocal(ctx, client, "status?peers=false", &status) != nil || status.Self == nil || status.BackendState != "Running" {
		return "", errIdentity
	}
	return status.Self.ID, nil
}

func wizardDialog(message string, flags uint32) (int32, error) {
	text, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return 0, err
	}
	title, err := windows.UTF16PtrFromString("Tailnet Observer · Windows Full")
	if err != nil {
		return 0, err
	}
	return windows.MessageBox(0, text, title, flags|windows.MB_SETFOREGROUND)
}

func wizardAsk(message string) (bool, error) {
	result, err := wizardDialog(message, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING)
	return result == 6, err // IDYES
}

func wizardNotice(t transaction, err error) windowsfull.WizardNotice {
	if err == nil {
		return windowsfull.WizardNotice{}
	}
	n := windowsfull.WizardNotice{Trial: "-", Recovery: "CHECK"}
	var first firstIdentityFailure
	if errors.As(err, &first) {
		switch e := first.reason; {
		case errors.Is(e, errWinFullSilent):
			n.Trial = "MIG01"
		case errors.Is(e, errWinFullStarting):
			n.Trial = "MIG02"
		case errors.Is(e, errPending) && !errors.Is(e, errStarting):
			n.Trial = "MIG03"
		case e == nil || errors.Is(e, errWinStartupConflict):
			n.Trial = "MIG04"
		case errors.Is(e, errNative):
			n.Trial = "MIG05"
		case errors.Is(e, errVersion):
			n.Trial = "MIG06"
		case errors.Is(e, errStore):
			n.Trial = "MIG07"
		case errors.Is(e, errExpired):
			n.Trial = "MIG09"
		default:
			n.Trial = "MIG08"
		}
	}
	switch {
	case errors.Is(err, errWinResultUnknown):
		n.Recovery = "WAIT"
	case t.Phase == rescue:
		n.Recovery = "CONSOLE"
	case t.Phase == recovering && errors.Is(err, errWinOriginalTimeout):
		n.Recovery = "TIMEOUT"
	case t.Phase == recovering:
		n.Recovery = "WAIT"
	}
	return n
}

func wizardResult(t transaction, err error) string {
	// Declining preparation or the switch on a new installation leaves no
	// transaction. The choice already described what stays on the machine.
	// Always report real trial outcomes, including successful rollback.
	if err == nil && t == (transaction{}) {
		return ""
	}
	if message := wizardNotice(t, err).Error(); message != "" {
		return message
	}
	switch {
	case t.Phase == restored && errors.Is(err, errWizardRestored):
		return "未能再次核对原节点身份，已恢复原版并验证身份。请重新检查远程桌面与业务。"
	case err == nil && t.Phase == committed:
		return "Windows Full 已保留。请保留原版、恢复服务和备份。再次打开安装程序可选择恢复原版。"
	case err == nil && t.Phase == restored:
		return "恢复记录显示已回到原版。请重新连接并核对远程桌面与实际业务。"
	case err == nil && t.ID == "":
		return "已取消。未切换 VPN。已准备的恢复组件会保留。"
	case errors.Is(err, errExclusive):
		return "另一个迁移操作正在进行。请稍后查看状态，不要删除锁文件。"
	case errors.Is(err, errWinGuard):
		return "无法确认独立恢复服务的配置或心跳。请在控制台检查恢复服务。"
	case errors.Is(err, errPrivate):
		return "恢复目录或文件权限不符合要求。请使用配套安装程序并保留现有权限和恢复记录。"
	case errors.Is(err, errStore) || errors.Is(err, errBackup):
		stage := "请先核对独立恢复程序中的迁移记录。"
		if t.ID == "" {
			stage = "本次操作未进入停服阶段。"
		} else if t.Phase == restored {
			stage = "现有记录显示已恢复原版。请核对业务后再决定是否重试。"
		}
		if errors.Is(err, errBackup) {
			return stage + "\n\n未能写入或验证受保护的备份。请检查磁盘空间和恢复目录，保留文件及原有权限。"
		}
		return stage + "\n\n" + windowsfull.StateGuidance(err)
	case errors.Is(err, errExpired):
		return "试用已到期，或检测到重启或时间变化。请在独立控制台核对恢复记录和原版连接。"
	case errors.Is(err, errIdentity):
		return "未能确认节点身份、地址或策略。请在独立控制台核对恢复记录和原版连接，不要重新登录。"
	case errors.Is(err, errPreserve) || errors.Is(err, errVersion):
		return "未通过同机迁移检查。请核对原版版本、登录和无人值守状态。"
	case errors.Is(err, errKit):
		return "迁移包、驱动或签名检查未通过。请核对配套发行文件。"
	default:
		return "未确认迁移结果。请在独立控制台核对服务、恢复状态、签名和权限，勿强行修改客户端或备份。"
	}
}

func showWizardResult(w io.Writer, t transaction, err error) error {
	flags := uint32(windows.MB_ICONINFORMATION)
	if err != nil {
		flags = windows.MB_ICONERROR
	}
	message := wizardNotice(t, err).Instructions()
	if message == "" {
		message = wizardResult(t, err)
	}
	if message == "" && err == nil {
		return nil
	}
	_, display := wizardDialog(message, flags)
	if display == nil && err != nil {
		var write error
		if line := wizardNotice(t, err).Line(); line != "" {
			_, write = io.WriteString(w, line)
		}
		return errors.Join(errWizardExplained, err, write)
	}
	return errors.Join(err, display)
}
