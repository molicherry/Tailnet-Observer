package main

import (
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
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
				{trayLogin, "登录网络…"}, {trayConnect, "连接…"}, {trayDisconnect, "断开连接…"},
				{trayDevices, "网络设备和地址…"}, {trayChooseExit, "选择出口节点…"},
				{trayClearExit, "停止使用出口节点…"}, {trayAccountSwitch, "切换账号…"}, {trayLogout, "退出网络账号…"},
			} {
				if slices.Contains(view.control.Actions, trayDestination(item.act)) {
					if item.act == trayAccountSwitch || item.act == trayLogout && !slices.Contains(view.control.Actions, "account-switch") {
						items = append(items, menuItem{})
					}
					items = append(items, item)
				}
			}
		}
	}
	return append(items, menuItem{}, menuItem{trayConnections, "对端连接"}, menuItem{trayMonitor, "监控与测量"},
		menuItem{trayFiles, "文件与共享"}, menuItem{traySettings, "VPN 设置"}, menuItem{trayVersions, "诊断和版本"},
		menuItem{}, menuItem{trayHide, "隐藏到托盘"}, menuItem{trayExit, "退出桌面程序（停止采集和共享）"})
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
	case trayConnections:
		return "connections"
	case trayFiles:
		return "files"
	case trayAccountSwitch:
		return "account-switch"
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
