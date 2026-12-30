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
	"tailscale.com/types/key"
)

func receiverFixtures() []windowsfull.ReceiverOption {
	return windowsfull.ReceiverOptions("net", "private-self", []windowsfull.ReceiverPeer{
		{ID: "private-one", DNSName: "observer-server.lab.invalid.", IPs: []netip.Addr{netip.MustParseAddr("100.64.0.7")}, Eligible: true},
		{ID: "private-two", HostName: "observer-server-1", IPs: []netip.Addr{netip.MustParseAddr("100.64.0.8")}, Eligible: true},
		{ID: "private-three", HostName: "storage", IPs: []netip.Addr{netip.MustParseAddr("100.64.0.9")}, Eligible: true},
	})
}

func TestReceiverNativeShortList(t *testing.T) {
	opts := receiverFixtures()
	if len(opts) != 3 {
		t.Fatal("fixtures")
	}
	a, b, c := opts[0], opts[1], opts[2]
	for _, rc := range []struct {
		pins    [][32]byte
		first   windowsfull.ReceiverOption
		suggest bool
	}{
		{nil, a, false}, {[][32]byte{b.Pin}, b, true}, {[][32]byte{b.Pin, a.Pin}, a, false},
	} {
		q, order, err := receiverRequest(opts, windowsfull.ReceiverResult{Verified: rc.pins})
		if err != nil || !q.receiver || q.suggest != rc.suggest || len(order) != 3 || order[0] != rc.first || len(q.items) != 3 {
			t.Fatal("incorrect receiver selection")
		}
		for i, o := range order {
			row := q.items[i]
			if row.title != o.Name || !strings.Contains(row.note, o.IP.String()+":8080") || strings.Contains(row.note, "Observer 已响应") != slices.Contains(rc.pins, o.Pin) {
				t.Fatal("unverified peer labeled as receiver")
			}
		}
	}
	for _, bad := range []windowsfull.ReceiverResult{
		{Existing: true}, {Verified: [][32]byte{c.Pin}}, {Verified: [][32]byte{{1}}}, {Verified: [][32]byte{a.Pin, a.Pin}},
	} {
		if _, _, err := receiverRequest(opts, bad); err == nil {
			t.Fatal("unbound receiver")
		}
	}
}

func TestReceiverSnapshotOnlyShowsEligibleDevices(t *testing.T) {
	now := time.Now()
	past := now.Add(-time.Second)
	ip := netip.MustParseAddr("100.64.1.8")
	st := &ipnstate.Status{BackendState: "Running", TUN: true, Self: &ipnstate.PeerStatus{ID: "local"}, CurrentTailnet: &ipnstate.TailnetStatus{StableID: "network"},
		Peer: map[key.NodePublic]*ipnstate.PeerStatus{
			key.NewNode().Public(): {ID: "good", DNSName: "observer-server.lab.invalid.", Online: true, TailscaleIPs: []netip.Addr{ip}},
			key.NewNode().Public(): {ID: "stale", HostName: "observer-server-2", Online: true, KeyExpiry: &past, TailscaleIPs: []netip.Addr{ip.Next()}},
			key.NewNode().Public(): {ID: "offline", HostName: "storage", TailscaleIPs: []netip.Addr{ip.Prev()}},
			key.NewNode().Public(): {ID: "shared", HostName: "observer-server-3", Online: true, ShareeNode: true, TailscaleIPs: []netip.Addr{ip.Next().Next()}},
			key.NewNode().Public(): nil,
		}}
	got := receiverOptions(st, now)
	if len(got) != 1 || got[0].Name != "observer-server" || got[0].IP != ip || got[0].Pin != windowsfull.ReceiverPin("network", "local", "good", ip) {
		t.Fatal("wrong device list")
	}
	st.TUN = false
	if len(receiverOptions(st, now)) != 0 {
		t.Fatal("discovery outside TUN")
	}
}

func TestReceiverStartupNativeChoice(t *testing.T) {
	for _, mode := range []string{"first", "installer", "installer-manual", "multiple", "by-name", "manual", "explicit", "manual-https", "empty", "existing", "previous", "expired", "rejected", "cancel", "picker-error", "out-of-range", "lookup-error", "unknown-pin", "lost-peer", "other-profile", "other-account", "before-network", "other-network", "stale", "slow", "slow-cancel", "malformed-manual"} {
		t.Run(mode, func(t *testing.T) {
			d, api, revision := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
			options := receiverFixtures()
			d.setup = mode == "installer" || mode == "installer-manual"
			selection := d.last
			api.state.surveyNetwork = "net"
			api.state.receivers = options
			if mode == "empty" {
				api.state.receivers = nil
			}
			selection.state = api.state
			findCalls, pickCalls, manualCalls := 0, 0, 0
			started := make(chan windowsfull.MonitorTarget, 1)
			d.monitor = &desktopMonitor{
				start: func(ctx context.Context, s controlState, target windowsfull.MonitorTarget, _ func(byte) bool) error {
					started <- target
					<-ctx.Done()
					return ctx.Err()
				},
				find: func(_ context.Context, s controlState) (windowsfull.ReceiverResult, error) {
					findCalls++
					switch mode {
					case "lookup-error":
						return windowsfull.ReceiverResult{}, errControl
					case "existing":
						return windowsfull.ReceiverResult{Existing: true}, nil
					case "unknown-pin":
						return windowsfull.ReceiverResult{Verified: [][32]byte{{99}}}, nil
					case "multiple":
						return windowsfull.ReceiverResult{Verified: [][32]byte{options[0].Pin, options[1].Pin}}, nil
					case "by-name", "empty":
						return windowsfull.ReceiverResult{}, nil
					}
					return windowsfull.ReceiverResult{Verified: [][32]byte{options[1].Pin}}, nil
				},
				pick: func(_ context.Context, q choiceRequest) (int, error) {
					pickCalls++
					if len(started) > 0 || !q.receiver || q.suggest != (mode != "multiple" && mode != "by-name") {
						t.Fatal("implicit selection or early start")
					}
					switch mode {
					case "cancel":
						return -1, nil
					case "picker-error":
						return -1, errControl
					case "out-of-range":
						return 3, nil
					case "multiple":
						return 1, nil
					case "by-name":
						return 2, nil
					case "manual", "manual-https":
						return manualReceiver, nil
					case "lost-peer":
						api.state.receivers = options[:1]
					case "other-profile":
						api.state.profile = "changed"
					case "other-account":
						api.state.user = "changed"
					case "other-network":
						api.state.surveyNetwork = "other"
						api.state.receivers = nil
					case "slow", "slow-cancel":
						selection.at = time.Now().Add(-2 * observationLifetime)
						api.reject = mode == "slow-cancel"
					}
					return 0, nil
				},
				configure: func(_ context.Context, setup, renew bool) (windowsfull.MonitorTarget, bool, error) {
					manualCalls++
					req := windowsfull.MonitorTarget{IP: options[0].IP}
					if mode == "manual-https" {
						req.Domain = "collector.example"
					}
					if mode == "malformed-manual" {
						req = windowsfull.MonitorTarget{Discover: true}
					}
					return req, true, nil
				},
			}
			if mode == "expired" || mode == "rejected" {
				d.monitor.lastOwner = api.state
				d.monitor.status = MonitorView{State: "expired", Registration: "unknown"}
				if mode == "rejected" {
					d.monitor.status = MonitorView{State: "paused", Registration: "rejected"}
				}
			}
			v := d.monitorView()
			if v == nil || v.Action != "monitor-start" || !v.Configure || findCalls != 0 || pickCalls != 0 {
				t.Fatal("inspection must be passive")
			}
			wire, err := json.Marshal(v)
			if err != nil || strings.Contains(string(wire), "100.64") || strings.Contains(string(wire), "observer-server") || strings.Contains(string(wire), "private-") {
				t.Fatal("native selection leaked")
			}
			action := "monitor-start"
			switch mode {
			case "previous":
				selection.startup = startupChoice{mode: windowsfull.StartupOff, grant: [32]byte{1}}
			case "explicit", "installer-manual", "malformed-manual":
				action = "monitor-configure"
			case "before-network":
				api.state.surveyNetwork = "replacement"
			case "stale":
				revision = "invalid"
			}
			result := d.Control(action, revision)
			d.stop(t.Context())
			if api.writes != 0 || api.loginCalls != 0 || api.logoutCalls != 0 || findCalls > 1 || pickCalls > 1 || manualCalls > 1 {
				t.Fatal("repeated action or VPN settings changed")
			}
			var want windowsfull.MonitorTarget
			switch mode {
			case "lookup-error", "unknown-pin", "picker-error", "out-of-range", "cancel", "malformed-manual", "stale", "before-network", "other-profile", "other-account", "other-network", "lost-peer", "slow-cancel":
				if len(started) != 0 || result == "monitoring" {
					t.Fatal("unsafe launch")
				}
				if (mode == "stale" || mode == "before-network") && findCalls != 0 {
					t.Fatal("network before recheck")
				}
				if mode == "lookup-error" && result != "receiver-check" {
					t.Fatal("failed discovery indistinguishable")
				}
				if mode == "cancel" && result != "cancelled" {
					t.Fatal("dismissal")
				}
				return
			case "existing", "previous", "expired", "rejected":
				if (mode == "existing") != (findCalls == 1) || pickCalls+manualCalls != 0 || api.asks != 1 {
					t.Fatal("replacement or missing confirmation")
				}
			case "manual", "explicit", "installer-manual", "manual-https", "empty":
				if manualCalls != 1 || api.asks > 0 || (mode == "explicit" || mode == "installer-manual") && findCalls+pickCalls > 0 || mode == "empty" && pickCalls > 0 {
					t.Fatal("manual flow")
				}
				want.IP = options[0].IP
				if mode == "manual-https" {
					want.Domain = "collector.example"
				}
			default:
				if findCalls != 1 || pickCalls != 1 || manualCalls != 0 || (api.asks == 1) != (mode == "slow") || d.setup {
					t.Fatal("choice count")
				}
				i := 1
				if mode == "by-name" {
					i = 2
				}
				want.IP, want.Receiver = options[i].IP, options[i].Pin
			}
			if result != "monitoring" || len(started) != 1 || <-started != want {
				t.Fatalf("incorrect launch: %s", result)
			}
		})
	}
}

func TestReceiverWorkerResponseMustBeComplete(t *testing.T) {
	frame, err := (windowsfull.ReceiverResult{Verified: [][32]byte{{2}}}).Frame()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"complete", "older", "truncated", "extra", "error", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			r, err := readReceivers(t.Context(), controlState{}, func(ctx context.Context, _ controlState, query windowsfull.MonitorTarget, emit func(byte) bool) error {
				if query != (windowsfull.MonitorTarget{Discover: true}) {
					t.Fatal("not read-only")
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("no timeout")
				}
				bytes := slices.Clone(frame)
				switch mode {
				case "older":
					bytes = []byte{windowsfull.MonitorNoProfile}
				case "truncated":
					bytes = bytes[:len(bytes)-1]
				case "extra":
					bytes = append(bytes, 0)
				}
				for _, b := range bytes {
					if !emit(b) {
						return nil
					}
				}
				if mode == "error" {
					return errMonitor
				}
				if mode == "cancelled" {
					return context.Canceled
				}
				return nil
			})
			if mode == "complete" {
				if err != nil || len(r.Verified) != 1 {
					t.Fatal("missing result")
				}
			} else if err == nil {
				t.Fatal("partial reply interpreted as a missing destination")
			}
		})
	}
}
