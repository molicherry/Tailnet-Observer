package main

import (
	"context"

	"golang.org/x/sys/windows"
)

func prompt(action, device string) string {
	switch action {
	case "monitor-startup-on":
		return "随客户端启动监控采集？\n\n仅对当前 Windows 用户、Tailscale 账号和已配对的接收端生效。现在和以后打开客户端时，确认服务端授权后将自动采集并上报节点与链路信息。\n\n不会自动进行主动测量、共享文件或更改 Windows 启动项。可在「监控采集」中关闭。"
	case "monitor-startup-off":
		return "记住手动启动？以后打开客户端时不自动采集。当前任务保持原状，需要立即停止时请选择「停止采集」。"
	case "monitor-start":
		return "启动本机监控采集？仅使用当前用户已配对的 Full 配置。经私网服务批准后，每 10 至 30 秒采集节点与链路信息，默认 30 秒。断报时可能在本机暂存。退出桌面会停止本轮采集。"
	case "monitor-probe":
		if deviceLabel.MatchString(device) {
			return "仅本轮向 “" + device + "” 测量延迟和探测丢包率？\n\n本窗口的采集器将重新启动，核实私网授权后，每 5 分钟最多发送一次 ICMP 回显。可能维持 NAT 映射或影响选路。超时也可能由防火墙造成，不能推算业务丢包。\n\n可随时恢复被动采集，退出桌面自动清除选择。"
		}
	case "monitor-passive":
		return "停止主动测量并恢复被动采集？仅重新启动本窗口的采集器，不会断开 VPN。"
	case "monitor-stop":
		return "停止本窗口本次采集？保留配对和待传记录，VPN 和其他进程继续运行。此操作不改变「随客户端启动」设置。"
	case "login":
		return "在默认浏览器打开 Tailscale 官方登录页面？批准后本机将使用该账号连接 VPN。"
	case "logout":
		return "退出本机 Tailscale 账号？这会断开 VPN，后续需要重新登录。依赖此连接的远程桌面或 SSH 可能中断。"
	case "connect":
		return "按当前设置连接本机 VPN？原先配置的路由、出口和 DNS 可能随之生效。"
	case "disconnect":
		return "断开本机 VPN 并保留登录？依赖此连接的远程桌面或 SSH 可能中断。"
	case "dns-on":
		return "使用 Tailnet 下发的 DNS 配置？本机的域名解析可能改变。"
	case "dns-off":
		return "停止使用 Tailnet 下发的 DNS？本机可能无法再解析部分内部名称。"
	case "routes-on":
		return "接受 Tailnet 的子网路由？匹配的本机流量可能改经其他设备转发。"
	case "routes-off":
		return "停止接受子网路由？本机可能失去通过 VPN 访问其他子网的能力。"
	case "shields-on":
		return "阻止来自其他 Tailnet 设备的传入连接？远程桌面、SSH 和共享服务可能立即中断。"
	case "shields-off":
		return "允许符合 Tailnet 访问策略的设备连接本机？这可能使本机已有的网络服务可被访问。"
	case "exit-lan-on":
		return "使用出口节点时允许访问本地局域网？部分目标将直接经本地网络访问。"
	case "exit-lan-off":
		return "使用出口节点时关闭本地局域网访问？本地打印机等设备可能无法连接。"
	case "unattended-on":
		return "允许系统服务在用户注销后继续使用此账号维持 VPN？这会影响此电脑的其他用户。"
	case "unattended-off":
		return "关闭无人值守？注销 Windows 后 VPN 和依赖它的远程访问可能中断。"
	case "exit-choose":
		if deviceLabel.MatchString(device) {
			return "使用 “" + device + "” 作为本机的出口节点？互联网流量将通过它转发，连接和公网地址可能发生变化。"
		}
	case "exit-clear":
		return "停止通过出口节点转发互联网流量，并清除该出口的本地网络访问选项？"
	case "advertise-on":
		return "将这台电脑发布为出口节点？经网络管理员批准后，其他获准设备可以通过本机访问互联网。"
	case "advertise-off":
		return "停止将这台电脑发布为出口节点？正在使用它的设备可能失去互联网连接。"
	}
	return ""
}

// Only prompt with an active window belonging to this process. A hidden
// WebView, a background refresh and a remote site cannot approve a change.
func activeWindow(ctx context.Context) (windows.HWND, error) {
	var pid uint32
	h := windows.GetForegroundWindow()
	if h == 0 || ctx.Err() != nil {
		return 0, errControl
	}
	tid, err := windows.GetWindowThreadProcessId(h, &pid)
	if err != nil || tid == 0 || pid != windows.GetCurrentProcessId() {
		return 0, errControl
	}
	return h, nil
}

func confirmLocal(ctx context.Context, text string) (bool, error) {
	h, err := activeWindow(ctx)
	if err != nil || text == "" {
		return false, errControl
	}
	return (&localReview{ctx: ctx, message: text}).show(h)
}

func choosePeer(ctx context.Context, choices []exitChoice, purpose string) (int, error) {
	if len(choices) == 0 || len(choices) > 128 {
		return -1, errControl
	}
	request := choiceRequest{accept: "下一步"}
	switch purpose {
	case "exit-choose":
		request.title = "选择出口节点"
		request.intro = "选择一台在线出口设备，下一步可以核对路由影响。"
	case "monitor-probe":
		request.title = "选择测量对端"
		request.intro = "选择一台在线设备，下一步核对延迟和探测丢包率测量。"
	case "monitor-pair":
		request.title = "添加第二台测量对端"
		request.intro = "选择另一台在线设备，下一步将同时核对两台设备。"
	default:
		return -1, errControl
	}
	for _, v := range choices {
		if !safeShortName(v.label) {
			return -1, errControl
		}
		request.items = append(request.items, choiceItem{title: v.label, note: "在线"})
	}
	return chooseLocal(ctx, request)
}

func newDesktop() *Desktop {
	return &Desktop{
		pathPresets: &userPresets{},
		updates:     newUpdateController(),
		monitor: &desktopMonitor{start: installedMonitor, configure: promptEnrollment, compare: compareEnrollment,
			find: installedReceivers, pick: chooseLocal},
		actions: &localActions{survey: installedSurvey, packet: installedPacket, read: readManaged, confirm: confirmLocal, key: promptJoinKey, choose: choosePeer, tools: nativeTools()},
	}
}
