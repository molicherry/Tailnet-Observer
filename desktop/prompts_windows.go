package main

import (
	"context"
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func prompt(action, device string) string {
	switch action {
	case "monitor-start":
		return "启动本机监控采集？仅使用当前用户已配对的 Full 配置，经对应私网服务批准后，每 30 秒采集节点与链路信息。断报时可能在本机暂存。退出桌面会停止本轮采集。"
	case "monitor-stop":
		return "停止本窗口启动的监控采集？保留配对和待传记录，VPN 和其他进程继续运行。"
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
	body, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return false, errControl
	}
	title, err := windows.UTF16PtrFromString("Observer Desktop · 本机 VPN")
	if err != nil {
		return false, errControl
	}
	code, err := windows.MessageBox(h, body, title, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING)
	if code == 0 || err != nil || ctx.Err() != nil {
		return false, errControl
	}
	const idYes = 6 // winuser.h IDYES
	return code == idYes, nil
}

func chooseExit(ctx context.Context, choices []exitChoice) (index int, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hwnd, err := activeWindow(ctx)
	if err != nil || len(choices) == 0 || len(choices) > 128 {
		return -1, errControl
	}
	menu, _, _ := createMenu.Call()
	if menu == 0 {
		return -1, errControl
	}
	defer func() {
		if ok, _, _ := destroyMenu.Call(menu); ok == 0 {
			err = errors.Join(err, errControl)
		}
	}()
	for i, c := range choices {
		if !deviceLabel.MatchString(c.label) {
			return -1, errControl
		}
		name, err := windows.UTF16PtrFromString(c.label)
		if err != nil {
			return -1, errControl
		}
		if ok, _, _ := appendMenu.Call(menu, 0, uintptr(i+1), uintptr(unsafe.Pointer(name))); ok == 0 {
			return -1, errControl
		}
	}
	var p point
	if ok, _, _ := getCursor.Call(uintptr(unsafe.Pointer(&p))); ok == 0 || ctx.Err() != nil {
		return -1, errControl
	}
	// Return only a one-based menu index. Do not dispatch WM_COMMAND.
	selected, _, _ := trackMenu.Call(menu, 0x182, uintptr(p.X), uintptr(p.Y), 0, uintptr(hwnd), 0)
	if selected == 0 {
		return -1, nil
	}
	if selected > uintptr(len(choices)) || ctx.Err() != nil {
		return -1, errControl
	}
	return int(selected) - 1, nil
}

func newDesktop() *Desktop {
	return &Desktop{monitor: &desktopMonitor{start: installedMonitor}, actions: &localActions{read: readManaged, confirm: confirmLocal, choose: chooseExit}}
}
