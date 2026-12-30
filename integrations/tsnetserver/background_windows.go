//go:build windows && observer_windows_full

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
)

func backgroundCommand(ctx context.Context, args []string) error {
	if !windowsFullBuild || len(args) < 1 || ctx.Err() != nil || checkEnvironment() != nil {
		return errProfile
	}
	if args[0] == "run" && len(args) == 1 {
		return wc.RunService(backgroundFactory)
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errProfile
	}
	exe, err := os.Executable()
	expected, ok := windowsfull.BackgroundImage()
	if err != nil || !ok || !strings.EqualFold(exe, expected) {
		return errProfile
	}
	if err := backgroundAction(ctx, args); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		message := "暂时无法完成同步设置。请确认本机和服务器连在同一网络，稍后在「监控同步」查看状态。可继续使用 VPN。"
		if args[0] == "server" || args[0] == "compare" {
			message = "同步状态已变化，暂时无法核对。请回到客户端刷新后查看。"
		}
		switch {
		case errors.Is(err, errBackgroundUpgrade):
			message = "当前版本暂不支持退出客户端后继续同步。可以先在客户端中同步，方便时再更新完整版。"
		case errors.Is(err, errBackgroundUnattended):
			message = "开机同步需要 VPN 在退出登录后保持连接。可先在客户端中同步，或在「VPN 设置」中开启无人值守后重试。"
		}
		if _, e := backgroundDialog(message, windows.MB_ICONWARNING); e != nil {
			return errors.Join(wc.ErrSetup, e)
		}
		return wc.ErrSetup
	}
	return nil
}

func backgroundDialog(message string, style uint32) (int32, error) {
	title, e := windows.UTF16PtrFromString("Tailnet Observer · 监控同步")
	if e != nil {
		return 0, wc.ErrSetup
	}
	body, e := windows.UTF16PtrFromString(message)
	if e != nil {
		return 0, wc.ErrSetup
	}
	return windows.MessageBox(0, body, title, style|windows.MB_SETFOREGROUND)
}

func backgroundAction(parent context.Context, args []string) error {
	if len(args) == 0 || len(args) > 3 || len(args) > 1 && args[0] != "enable" {
		return wc.ErrSetup
	}
	var msg string
	switch args[0] {
	case "enable":
		if wc.Inspect().State != wc.Absent {
			return wc.ErrSetup
		}
		b, err := chooseBackground(parent, args[1:])
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(parent, 40*time.Second)
		defer cancel()
		// Repeat the identity proof after the human confirmation. The local
		// network or selected account may have changed while the dialog was open.
		instance, ok := windowsfull.BackgroundInstallation(ctx)
		if !ok {
			return wc.ErrSetup
		}
		reader := desktopLocalReader(instance)
		if err := checkBackgroundCapability(ctx, reader); err != nil {
			return err
		}
		if _, _, err = verifyBackgroundTarget(ctx, b, reader, nil); err != nil {
			return wc.ErrSetup
		}
		return wc.Install(ctx, b)
	case "compare", "server":
		address, id, err := wc.ConfirmationDetails(args[0] == "compare")
		if err != nil {
			return err
		}
		msg = "已设置的服务器\n" + address
		if args[0] == "compare" {
			msg += "\n\n申请编号\n" + id + "\n\n请管理员在这台服务器的「采集器」页核对设备和完整编号后批准。若页面列出旧授权，请核实无误后选择「替换并批准」。"
		}
		_, err = backgroundDialog(msg, windows.MB_ICONINFORMATION)
		return err
	case "pause":
		msg = "暂停监控同步？\n\n重新启动电脑后也保持暂停。已保存的授权和待发送数据会保留。"
	case "resume":
		msg = "恢复监控同步？\n\n只向原服务器发送。重启电脑或退出客户端后也会继续。"
	case "remove":
		msg = "移除这台电脑的开机同步设置？\n\n旧的待发送数据将不再使用。服务器上的历史保留，原授权需要由管理员处理。"
	default:
		return wc.ErrSetup
	}
	v, e := backgroundDialog(msg+"\n\n不会停止系统 VPN。", windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONQUESTION)
	if e != nil {
		return wc.ErrSetup
	}
	if v != 6 {
		return context.Canceled
	}
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
	defer cancel()
	return wc.Manage(ctx, args[0])
}

func manualBackground(args []string) (windowsfull.MonitorTarget, bool) {
	if len(args) < 1 || len(args) > 2 {
		return windowsfull.MonitorTarget{}, false
	}
	pin := ""
	if len(args) == 2 {
		if args[1] == "" {
			return windowsfull.MonitorTarget{}, false
		}
		pin = args[1]
	}
	t, ok := windowsfull.ParseMonitorTarget(args[0], pin)
	return t, ok && t.IP.Is4()
}

func chooseBackground(ctx context.Context, args []string) (wc.Binding, error) {
	none := wc.Binding{}
	check, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	instance, ok := windowsfull.BackgroundInstallation(check)
	if !ok {
		return none, wc.ErrSetup
	}
	lc := desktopLocalReader(instance)
	if err := checkBackgroundCapability(check, lc); err != nil {
		return none, err
	}
	src, err := installedNode(check, lc, false)
	if err != nil {
		return none, wc.ErrSetup
	}
	var choices []wc.Binding
	if len(args) > 0 {
		t, valid := manualBackground(args)
		if !valid {
			return none, wc.ErrSetup
		}
		dest, err := desktopDestination(check, lc, src, t)
		if err != nil {
			return none, wc.ErrSetup
		}
		choices = append(choices, wc.Binding{IP: t.IP, Domain: t.Domain, Pin: windowsfull.ReceiverPin(src.tailnet, src.id, dest.ns.ServerNodeID, t.IP)})
	} else {
		st, e := lc.Status(check)
		if e != nil || st == nil {
			return none, wc.ErrSetup
		}
		current, err := liveIdentity(st, false)
		if err != nil || current != src {
			return none, wc.ErrSetup
		}
		opts := desktopReceiverPeers(st, time.Now())
		found := findDesktopReceivers(check, opts, func(q context.Context, o windowsfull.ReceiverOption) error {
			return verifyDesktopReceiver(q, lc, src, o)
		})
		for _, o := range opts {
			if o.Hint && slices.Contains(found.Verified, o.Pin) {
				choices = append(choices, wc.Binding{IP: o.IP, Pin: o.Pin})
			}
		}
	}
	if len(choices) == 0 {
		return none, wc.ErrSetup
	}
	for i, b := range choices {
		if ctx.Err() != nil {
			return none, ctx.Err()
		}
		rand.Read(b.Generation[:])
		if !b.Valid() {
			return none, wc.ErrSetup
		}
		label := "http://" + b.IP.String() + ":8080"
		if b.Domain != "" {
			label = "https://" + b.Domain + ":8080  ·  " + b.IP.String()
		}
		prompt := "向这台服务器申请同步？\n" + label + "\n\n管理员批准后，将同步本机可见的设备、路径、收发统计和连接质量。随 Windows 启动，退出客户端后也会继续。不会更改 VPN 或开启主动测量。\n\n请在「监控同步」查看申请编号，交给服务器管理员核对。"
		if i+1 < len(choices) {
			prompt += "\n选择「否」查看下一个接收端。"
		}
		answer, e := backgroundDialog(prompt, windows.MB_YESNOCANCEL|windows.MB_DEFBUTTON2|windows.MB_ICONQUESTION)
		if e != nil {
			return none, wc.ErrSetup
		}
		if answer == 6 {
			return b, nil
		}
		if answer != 7 {
			break
		}
	}
	return none, context.Canceled
}

func verifyBackgroundTarget(ctx context.Context, b wc.Binding, lc *local.Client, notify func(string)) (liveNode, joinTarget, error) {
	fail := func(e error) (liveNode, joinTarget, error) { return liveNode{}, joinTarget{}, e }
	if !b.Valid() || lc == nil {
		return fail(wc.ErrSetup)
	}
	src, err := installedNode(ctx, lc, false)
	if err != nil {
		return fail(wc.ErrTransient)
	}
	if _, err = readFullCore(ctx, lc, src.id); err != nil {
		return fail(wc.ErrTransient)
	}
	if notify != nil {
		notify(wc.CheckingReceiver)
	}
	t, err := desktopDestination(ctx, lc, src, windowsfull.MonitorTarget{IP: b.IP, Domain: b.Domain})
	if err != nil {
		return fail(wc.ErrTransient)
	}
	if windowsfull.ReceiverPin(src.tailnet, src.id, t.ns.ServerNodeID, b.IP) != b.Pin {
		return fail(wc.ErrSetup)
	}
	ns := t.ns
	ns.LocalNodeID, ns.InstanceID = src.id, "full-discovery-v1"
	base, err := livePolicy(lc, ns, src.ip, t.ip)
	if err != nil {
		return fail(wc.ErrTransient)
	}
	verified := enroll.WithProof(base, ns, t.ip, true)
	if err := verified.VerifyTailnetPeer(ctx, t.ip, ns.ServerNodeID); err != nil {
		return fail(backgroundResult(ctx, err))
	}
	return src, t, nil
}

func backgroundFactory(b wc.Binding, register func(string) error) wc.Worker {
	return func(ctx context.Context, notify func(string)) (err error) {
		if !b.Valid() || register == nil || checkEnvironment() != nil {
			return wc.ErrSetup
		}
		notify(wc.CheckingCore)
		check, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		instance, ok := windowsfull.VerifyCollectorFeed(check)
		if !ok {
			return wc.ErrTransient
		}
		notify(wc.CheckingFeed)
		lc := backgroundLocalReader(instance, b)
		src, target, e := verifyBackgroundTarget(check, b, lc, notify)
		if e != nil {
			return e
		}
		notify(wc.Starting)
		base, e := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_CREATE)
		if e != nil || !filepath.IsAbs(base) {
			return wc.ErrSetup
		}
		root := filepath.Join(base, "TailnetObserver-Background-"+hex.EncodeToString(b.Generation[:]))
		if checkLiteDir(root, true) != nil {
			return wc.ErrSetup
		}
		lock, e := lockLite(root)
		if e != nil {
			return wc.ErrSetup
		}
		defer func() {
			if lock.Close() != nil {
				err = wc.ErrSetup
			}
		}()
		if originalReceiver(check, root) != nil {
			return wc.ErrSetup
		}
		exists, e := writerDirectory(root)
		if e != nil {
			return wc.ErrSetup
		}
		c, policy, e := prepareWriter(check, root, lc, target, src, exists)
		if e != nil {
			if check.Err() != nil || errors.Is(e, errIdentity) {
				return backgroundResult(ctx, e)
			}
			return wc.ErrSetup
		}
		cancel()
		if register(c.AgentID) != nil {
			return wc.ErrSetup
		}
		// Every start, even with a persisted queue, must see an active approval
		// before collecting new samples. Never resume offline across a reboot.
		run, stop := context.WithCancel(ctx)
		defer stop()
		report := backgroundEvents(notify, stop)
		cfg, e := writerConfig(root, lc, c, policy, "", "", false, report, echoTarget{}, true)
		if e != nil {
			return wc.ErrSetup
		}
		return backgroundResult(ctx, serveApprovedBackground(run, c, cfg))
	}
}

// Do not open the queue or start a sampler until this process has received
// a current approval for the exact profile that owns it.
func serveApprovedBackground(ctx context.Context, c liteCredential, cfg lite.ContinuousConfig) error {
	defer cfg.Token.Clear()
	if !cfg.StopOnRejection || cfg.MatchCore || cfg.FallbackHost != "" || cfg.Diagnostics != nil ||
		cfg.Notify == nil || cfg.Acknowledged == nil || cfg.ReadCore == nil || cfg.Collect == nil ||
		cfg.AgentID != c.AgentID || cfg.Namespace != c.Namespace || cfg.Token.Value() != c.Token {
		return errProfile
	}
	if err := awaitWriter(ctx, cfg.Policy, c, false, cfg.Notify); err != nil {
		return err
	}
	return lite.RunContinuous(ctx, cfg)
}

func backgroundEvents(notify func(string), restart func()) func(string) {
	return func(message string) {
		if strings.HasPrefix(message, "receipt/") {
			notify(wc.Sending)
			return
		}
		switch monitorEvent(message) {
		case windowsfull.MonitorPending:
			notify(wc.Pending)
		case windowsfull.MonitorApproved:
			notify(wc.Approved)
		case windowsfull.MonitorDelayed, windowsfull.MonitorBuffering:
			notify(wc.Buffering)
		case windowsfull.MonitorGap:
			if message == "Full sampling gap: local status or identity unavailable" {
				// Reopen and authenticate the new service process after a core restart.
				notify(wc.Waiting)
				restart()
			} else {
				notify(wc.Buffering)
			}
		}
	}
}
func backgroundResult(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch {
	case errors.Is(err, errDenied), errors.Is(err, lite.ErrAuthorizationRejected):
		return wc.ErrRejected
	case errors.Is(err, lite.ErrDeliveryRejected), errors.Is(err, errTargetChanged), errors.Is(err, errProfile):
		return wc.ErrSetup
	}
	var temporary *enroll.Temporary
	if errors.As(err, &temporary) && temporary != nil {
		return wc.RetryAfter(temporary.After)
	}
	return wc.ErrTransient
}
