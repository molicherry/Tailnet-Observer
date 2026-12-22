package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"golang.org/x/sys/windows"
	"tailscale.com/ipn/ipnstate"
)

type menuItem struct {
	act   trayAction
	label string
}

type trayView struct {
	at      time.Time
	state   string
	control *ControlView
}

// Never perform IO on the notification thread. When the overview is stale,
// offer navigation only. A menu choice is a hint to the foreground window,
// never permission to submit preferences or use a previous revision.
func (d *Desktop) trayItems() []menuItem {
	items := []menuItem{{trayShow, "打开 Tailnet Observer"}}
	if d != nil {
		if view := d.tray.Load(); view != nil && time.Since(view.at) <= observationLifetime && view.control != nil {
			if status := map[string]string{"Running": "已连接", "Starting": "正在连接", "Stopped": "已断开",
				"NeedsLogin": "等待登录", "expired": "密钥已过期", "NeedsMachineAuth": "等待批准", "NoState": "未登录"}[view.state]; status != "" {
				items = append(items, menuItem{trayNone, status + "  ·  " + view.at.Local().Format("15:04:05")})
			}
			for _, item := range []menuItem{
				{trayLogin, "登录 Tailscale…"}, {trayConnect, "连接…"}, {trayDisconnect, "断开连接…"},
				{trayDevices, "网络设备和地址…"}, {trayChooseExit, "选择出口节点…"},
				{trayClearExit, "停止使用出口节点…"}, {trayLogout, "退出账号…"},
			} {
				if slices.Contains(view.control.Actions, trayDestination(item.act)) {
					items = append(items, item)
				}
			}
		}
	}
	return append(items, menuItem{}, menuItem{traySettings, "VPN 设置"}, menuItem{trayMonitor, "监控与测量"},
		menuItem{trayVersions, "诊断和版本"}, menuItem{}, menuItem{trayHide, "隐藏到托盘"}, menuItem{trayExit, "退出桌面程序"})
}

func chosenMenuItem(items []menuItem, id uintptr) trayAction {
	for _, item := range items {
		if id == uintptr(item.act) {
			return item.act
		}
	}
	return trayNone
}

func trayDestination(a trayAction) string {
	switch a {
	case trayLogin:
		return "login"
	case trayConnect:
		return "connect"
	case trayDisconnect:
		return "disconnect"
	case trayLogout:
		return "logout"
	case trayDevices:
		return "devices"
	case trayChooseExit:
		return "exit-choose"
	case trayClearExit:
		return "exit-clear"
	case traySettings:
		return "settings"
	case trayMonitor:
		return "monitor"
	case trayVersions:
		return "diagnostics"
	}
	return ""
}

// Keep network addresses confined to the local native dialog. Never serialize
// this representation into the Wails bridge, enrollment form or diagnostics.
type deviceLine struct {
	name, state, addresses string
}

func deviceLines(st *ipnstate.Status, now time.Time) []deviceLine {
	if st == nil || st.Self == nil || st.Self.ID == "" || !st.HaveNodeKey || st.BackendState != "Running" {
		return nil
	}
	line := func(p *ipnstate.PeerStatus) deviceLine {
		v := deviceLine{name: "未命名设备", state: "离线", addresses: "—"}
		label, _, _ := strings.Cut(p.DNSName, ".")
		if label == "" {
			label = p.HostName
		}
		if deviceLabel.MatchString(label) {
			v.name = label
		}
		switch {
		case expired(p, now):
			v.state = "密钥过期"
		case p == st.Self:
			v.state = "本机"
		case p.Online:
			v.state = "在线"
		}
		var addrs []string
		for _, ip := range p.TailscaleIPs {
			if protocol.IsTailnetIP(ip) && ip.Zone() == "" && !ip.Is4In6() && len(addrs) < 2 {
				addrs = append(addrs, ip.String())
			}
		}
		if len(addrs) > 0 {
			v.addresses = strings.Join(addrs, "    ")
		}
		return v
	}
	all := []deviceLine{line(st.Self)}
	for _, p := range st.Peer {
		if p != nil && p.ID != "" && p.ID != st.Self.ID {
			all = append(all, line(p))
		}
	}
	slices.SortFunc(all[1:], func(a, b deviceLine) int {
		if a.name == b.name {
			return strings.Compare(a.addresses, b.addresses)
		}
		return strings.Compare(a.name, b.name)
	})
	return all
}

func showDevices(ctx context.Context, list []deviceLine) error {
	const page = 8
	if len(list) == 0 {
		return errControl
	}
	for offset := 0; offset < len(list); offset += page {
		parent, err := activeWindow(ctx)
		if err != nil {
			return err
		}
		end := min(len(list), offset+page)
		var body strings.Builder
		for _, d := range list[offset:end] {
			fmt.Fprintf(&body, "%s　%s\n%s\n\n", d.state, d.name, d.addresses)
		}
		flags := uint32(windows.MB_OK | windows.MB_ICONINFORMATION)
		if end < len(list) {
			flags = windows.MB_YESNO | windows.MB_ICONINFORMATION
			body.WriteString("查看下一页？")
		}
		text, err := windows.UTF16PtrFromString(body.String())
		if err != nil {
			return errControl
		}
		title, err := windows.UTF16PtrFromString(fmt.Sprintf("Tailnet Observer · 网络设备  %d–%d / %d", offset+1, end, len(list)))
		if err != nil {
			return errControl
		}
		result, err := windows.MessageBox(parent, text, title, flags)
		if result == 0 || err != nil || ctx.Err() != nil {
			return errControl
		}
		if result != 6 { // IDYES
			return nil
		}
	}
	return nil
}
