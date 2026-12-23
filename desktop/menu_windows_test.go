package main

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

func TestTrayOnlyOffersRecentVerifiedActions(t *testing.T) {
	d := new(Desktop)
	for _, test := range []struct {
		age  time.Duration
		have bool
	}{{0, true}, {observationLifetime + time.Second, false}} {
		d.tray.Store(&trayView{time.Now().Add(-test.age), "Running", &ControlView{Actions: []string{"disconnect", "exit-choose", "devices", "account-switch", "untrusted"}}})
		menu := d.trayItems()
		for _, action := range []trayAction{trayDisconnect, trayDevices, trayChooseExit, trayAccountSwitch} {
			if (chosenMenuItem(menu, uintptr(action)) == action) != test.have {
				t.Fatal("stale or absent tray action")
			}
		}
		for _, id := range []uintptr{0, 12345, uintptr(trayDisconnect) + 256, uintptr(trayLogin), uintptr(trayLogout), uintptr(trayConnect), uintptr(trayMenu)} {
			if chosenMenuItem(menu, id) != trayNone {
				t.Fatal("invalid tray selection")
			}
		}
		for _, a := range []trayAction{traySettings, trayMonitor, trayVersions, trayConnections, trayFiles} {
			if chosenMenuItem(menu, uintptr(a)) != a || trayDestination(a) == "" {
				t.Fatal("missing navigation")
			}
		}
	}
}

func TestNetworkDevicesStayNative(t *testing.T) {
	st := &ipnstate.Status{BackendState: "Running", HaveNodeKey: true, Self: &ipnstate.PeerStatus{ID: "self", DNSName: "sample.test."}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{}}
	add := func(id, name string, online, expired bool) {
		st.Peer[key.NewNode().Public()] = &ipnstate.PeerStatus{ID: tailcfg.StableNodeID(id), DNSName: name, Online: online, Expired: expired, TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.7"), netip.MustParseAddr("192.0.2.2")}}
	}
	add("one", "verified.test.", true, false)
	add("two", "same.test.", true, false)
	add("three", "SAME.test.", true, false)
	add("four", "old.test.", true, true)
	add("five", "offline.test.", false, false)
	add("six", "bad\ninput.test.", true, false)
	now := time.Now()
	list := nativeOptions(st, now, false)
	if len(list) != 1 || list[0].label != "verified" {
		t.Fatal("ambiguous or offline probe choice")
	}
	devices := deviceLines(st, now)
	if len(devices) != 7 || devices[0].state != "本机" {
		t.Fatal("device list incomplete")
	}
	for _, p := range devices {
		if strings.Contains(p.name, "\n") || strings.Contains(p.addresses, "192.0.2.") {
			t.Fatal("unsafe device line")
		}
	}
	d, api, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
	devices[0].id = string(api.state.node)
	api.state.devices, api.state.peers = devices, list
	c := d.preview(t.Context(), Network{State: "Running"})
	b, err := json.Marshal(c)
	if err != nil || strings.Contains(string(b), "verified") || strings.Contains(string(b), "100.64.") ||
		!slices.Contains(c.Actions, "devices") || d.Control("devices", c.Revision) != "unavailable" || d.last == nil || d.last.revision != c.Revision || api.writes != 0 {
		t.Fatal("device disclosure or unexpected setting")
	}
	add("one", "other.test.", true, false)
	if deviceLines(st, now) != nil {
		t.Fatal("ambiguous identity selected for restoration")
	}
}

func TestMeasurementChangeRequiresLiveApprovedOwner(t *testing.T) {
	for _, scenario := range []string{"success", "cancel", "no-approval", "revoke", "peer-changed", "identity-changed", "stop-race", "missing-menu"} {
		t.Run(scenario, func(t *testing.T) {
			d, api, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
			api.state.peers = []exitChoice{{id: "target-1", label: "selected"}}
			begun := make(chan windowsfull.MonitorTarget, 4)
			d.monitor = &desktopMonitor{start: func(ctx context.Context, _ controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
				if scenario != "no-approval" {
					report(windowsfull.MonitorApproved)
				}
				begun <- target
				<-ctx.Done()
				return ctx.Err()
			}}
			next := func() windowsfull.MonitorTarget {
				select {
				case got := <-begun:
					return got
				case <-time.After(2 * time.Second):
					t.Fatal("missing collector")
					return windowsfull.MonitorTarget{}
				}
			}
			if !d.monitor.launch(d.ctx, api.state, windowsfull.MonitorTarget{}) || next().Focus != "" {
				t.Fatal("no passive start")
			}
			observe := func() *MonitorView {
				d.preview(t.Context(), Network{State: "Running"})
				return d.monitorView()
			}
			m := observe()
			if m.CanProbe != (scenario != "no-approval") || m.Probing {
				t.Fatal("incorrect measurement eligibility")
			}
			switch scenario {
			case "cancel":
				api.reject = true
			case "missing-menu":
				d.actions.choose = nil
			case "identity-changed":
				api.atPrompt = func() { api.state.profile = "changed" }
			case "peer-changed":
				api.atPrompt = func() { api.state.peers = []exitChoice{{id: "another", label: "selected"}} }
			case "revoke":
				api.atPrompt = func() { d.monitor.event(d.monitor.child, windowsfull.MonitorDenied) }
			case "stop-race":
				api.atPrompt = func() { d.monitor.halt(d.monitor.child) }
			}
			got := d.Control("monitor-probe", m.Revision)
			if api.writes != 0 || api.logoutCalls != 0 || api.loginCalls != 0 {
				t.Fatal("measurement touched VPN")
			}
			if scenario != "success" {
				d.stop(t.Context())
				if got == "monitoring" || len(begun) != 0 {
					t.Fatal("changed collector on unverified request")
				}
				return
			}
			if got != "monitoring" || next() != (windowsfull.MonitorTarget{Focus: "target-1"}) {
				t.Fatal("focused request missing")
			}
			m = observe()
			if m.CanProbe || !m.Probing || !m.CanPassive {
				t.Fatal("unable to revoke focus")
			}
			text, err := json.Marshal(m)
			if err != nil || strings.Contains(string(text), "target-1") || strings.Contains(string(text), "selected") {
				t.Fatal("peer identity exported")
			}
			if d.Control("monitor-passive", m.Revision) != "monitoring" || next() != (windowsfull.MonitorTarget{}) {
				t.Fatal("focus leaked into passive run")
			}
		})
	}
}

func TestNativeDeviceAddressIsExplicitAndPrivate(t *testing.T) {
	const v4 = "100.64.0.7"
	const v6 = "fd7a:115c:a1e0::7"
	for _, value := range []string{"", "—", "192.0.2.2", "127.0.0.1", "example.test", "::ffff:" + v4, v6 + "%1", "2001:db8::1"} {
		line := deviceLine{addresses: value}
		if deviceIP(line, false) != "" || deviceIP(line, true) != "" {
			t.Fatal("unexpected copy candidate")
		}
	}
	row := deviceLine{name: "Lab", state: "在线", addresses: v6 + "    " + v4}
	if deviceIP(row, false) != v4 || deviceIP(row, true) != v6 || copyDeviceIP(0, v4) {
		t.Fatal("address family or owner check failed")
	}
	d := &deviceDirectory{devices: []deviceLine{row, {name: "lab", state: "密钥过期", addresses: "—"}}}
	if !slices.Equal(d.filterRows(" lAb "), []int{0, 1}) || !slices.Equal(d.filterRows("FD7A:"), []int{0}) {
		t.Fatal("search lost distinct devices or IPv6 address")
	}
	d.filter = len(deviceFilters)
	if len(d.filterRows("")) != 0 {
		t.Fatal("invalid filter returned rows")
	}
}
