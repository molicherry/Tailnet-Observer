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
		message := "操作未完成。请核对 Full、当前网络和接收端。若自动查找没有结果，可在管理员终端使用 full-service enable 指定内网地址。请先在监控页核对当前服务状态。"
		switch {
		case errors.Is(err, errBackgroundUpgrade):
			message = "当前 Full 网络核心不支持独立后台读取。请先使用配套的完整安装包更新网络核心。桌面采集仍可使用，未安装后台服务。"
		case errors.Is(err, errBackgroundUnattended):
			message = "当前账号没有开启无人值守。后台采集需要 VPN 在退出桌面后仍可用。请按需在本机设置中启用无人值守，或继续使用桌面采集。当前设置未改变。"
		}
		if _, e := backgroundDialog(message, windows.MB_ICONWARNING); e != nil {
			return errors.Join(wc.ErrSetup, e)
		}
		return wc.ErrSetup
	}
	return nil
}

func backgroundDialog(message string, style uint32) (int32, error) {
	title, e := windows.UTF16PtrFromString("Tailnet Observer · 开机后台采集")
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
	case "compare":
		id, err := wc.PendingID()
		if err != nil {
			return err
		}
		_, err = backgroundDialog("只在已配对的接收端核对本机和下列申请编号，再由管理员批准。\n\n"+id+"\n\n同一节点已有 Full 授权时，先核对旧授权的用途。不要同时启动两个采集器。", windows.MB_ICONINFORMATION)
		return err
	case "pause":
		msg = "停用后台采集和开机启动？现有授权和待发数据保留，之后可以恢复。"
	case "resume":
		msg = "恢复后台采集和开机启动？沿用这台设备的后台授权，只向原接收端发送。"
	case "remove":
		msg = "移除开机采集服务？原有后台队列不再使用。请另在接收端撤销这项授权，历史仍保留。"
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
		prompt := "向 " + label + " 申请新的后台采集授权？\n\n此服务随 Windows 启动，无需登录桌面。批准后会持续上报本机可见的设备、路径、计数和连接质量。即使退出桌面也会继续。不会接管桌面凭据、主动测量或更改 VPN。\n\n请在监控页选择「核对申请」，再到接收端批准。"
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
