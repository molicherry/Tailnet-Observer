package main

import (
	"context"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/ipn"
	"tailscale.com/types/key"
)

func packetFixture(t *testing.T) (*Desktop, *fakeLocal, string, string) {
	t.Helper()
	d, f, rev := testDesktop(t, "Running", ipn.Prefs{WantRunning: true, CorpDNS: true})
	target := pathMember{id: "private-peer", name: "demo", ip: netip.MustParseAddr("100.64.0.33"), pub: key.NewNode().Public(), online: true}
	f.state.pathPeers = []pathMember{target}
	d.last.state = f.state
	d.monitor = &desktopMonitor{child: &monitorChild{owner: f.state}, status: MonitorView{State: "running", Registration: "approved"}}
	t.Cleanup(func() { d.monitor = nil })
	view := d.monitorView()
	d.actions.packet = func(ctx context.Context, s controlState, m pathMember, dns bool) (linkcheck.Report, error) {
		if !sameOwner(f.state, s) || m != target || ctx.Err() != nil {
			t.Error("wrong worker target")
		}
		now := time.Now().UnixMilli()
		r := linkcheck.Report{Method: linkcheck.Version, Status: linkcheck.Complete, Started: now, Ended: now,
			Path: protocol.PathTypeUnknown, DNS: linkcheck.DNS{Status: linkcheck.NotChecked},
			Echoes: []linkcheck.Echo{{Bytes: 44, Outcome: linkcheck.Reply, RTTUS: 111}, {Bytes: 1228, Outcome: linkcheck.PacketTooBig}, {Bytes: 44, Outcome: linkcheck.Reply, RTTUS: 121}}}
		if dns {
			r.DNS = linkcheck.DNS{Status: linkcheck.Resolved, IPv4: linkcheck.Exact, IPv6: linkcheck.Missing}
		}
		return r, nil
	}
	p := d.packetPanel(d.last, view)
	if p == nil || len(p.Devices) != 1 || p.Result != nil || !p.DNS || len(p.Devices[0].Key) != 32 {
		t.Fatal("missing local choice")
	}
	return d, f, rev, p.Devices[0].Key
}

func TestPacketDesktopActiveApprovalAndSnapshot(t *testing.T) {
	for _, mode := range []string{"ip", "dns"} {
		d, f, rev, ref := packetFixture(t)
		d.actions.confirm = func(ctx context.Context, message string) (bool, error) {
			if !strings.Contains(message, "demo") || strings.Contains(message, "private-") || !strings.Contains(message, "1228") || strings.Contains(message, "上游 DNS") != (mode == "dns") {
				t.Fatal("prompt scope")
			}
			return true, nil
		}
		action := "packet:" + mode + ":" + ref
		if code := d.Control(action, rev); code != "packet-complete" || f.writes != 0 {
			t.Fatal(code)
		}
		if d.Control(action, rev) != "refresh" {
			t.Fatal("replay")
		}
		d.last = &observation{state: f.state, revision: "fresh", at: time.Now()}
		v := d.monitorView()
		p := d.packetPanel(d.last, v)
		if p == nil || p.Last != ref || p.Result == nil || !p.Result.Valid(mode == "dns") {
			t.Fatal("missing result")
		}
		raw, e := json.Marshal(p)
		if e != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "100.64.") || strings.Contains(string(raw), "nodekey") {
			t.Fatal("exposed identifiers")
		}
		d.packetLast.at = time.Now().Add(-5 * time.Minute)
		if d.packetPanel(d.last, v).Result != nil || d.packetLast != nil {
			t.Fatal("old result")
		}
	}
}

func TestPacketDesktopRejectsStaleAndUnsolicited(t *testing.T) {
	for _, scenario := range []string{"literal", "second", "wrong-method", "denied", "offline", "dns-disabled", "changed", "during", "worker", "revoke", "time", "no-profile", "extra-dns", "stale", "other", "budget"} {
		t.Run(scenario, func(t *testing.T) {
			d, f, rev, ref := packetFixture(t)
			act := "packet:ip:" + ref
			calls := 0
			run := d.actions.packet
			d.actions.packet = func(ctx context.Context, s controlState, m pathMember, dns bool) (linkcheck.Report, error) {
				calls++
				r, e := run(ctx, s, m, scenario == "extra-dns")
				switch scenario {
				case "during":
					f.state.pathPeers[0].pub = key.NewNode().Public()
				case "worker":
					r.Method = "other"
				case "time":
					r.Started -= 61000
					r.Ended -= 61000
				case "budget":
					r = linkcheck.Refused(linkcheck.Budget)
				case "revoke":
					d.monitor.status.Registration = "rejected"
				}
				return r, e
			}
			want := "unavailable"
			switch scenario {
			case "literal":
				act = "packet:ip:100.64.0.33"
			case "second":
				act += ":second"
			case "wrong-method":
				act = "packet:trace:" + ref
			case "denied":
				f.reject = true
				want = "cancelled"
			case "offline":
				f.atPrompt = func() { f.state.pathPeers[0].online = false }
				want = "refresh"
			case "dns-disabled":
				act = "packet:dns:" + ref
				d.last.state.prefs.dns = false
			case "changed":
				f.atPrompt = func() { f.state.pathPeers[0].pub = key.NewNode().Public() }
				want = "refresh"
			case "no-profile":
				d.monitor.child = nil
			case "stale":
				d.last.at = time.Now().Add(-2 * time.Minute)
				want = "refresh"
			case "other":
				f.atPrompt = func() { f.state.profile = "changed" }
				want = "refresh"
			case "time", "during", "revoke":
				want = "refresh"
			case "extra-dns", "worker":
				want = "packet-unavailable"
			case "budget":
				want = "packet-budget"
			}
			if got := d.Control(act, rev); got != want || d.packetLast != nil || f.writes != 0 {
				t.Fatal(got, want)
			}
			if calls != 0 && scenario != "during" && scenario != "revoke" && scenario != "time" && scenario != "extra-dns" && scenario != "worker" && scenario != "budget" {
				t.Fatal("unexpected launch")
			}
		})
	}
}

func TestPacketCancelDoesNotStopMonitor(t *testing.T) {
	d, _, rev, ref := packetFixture(t)
	started := make(chan struct{})
	d.actions.packet = func(ctx context.Context, s controlState, m pathMember, dns bool) (linkcheck.Report, error) {
		close(started)
		<-ctx.Done()
		return linkcheck.Report{}, ctx.Err()
	}
	status := make(chan string, 1)
	go func() { status <- d.Control("packet:ip:"+ref, rev) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("not started")
	}
	if d.Control("packet-cancel", "stale") != "refresh" || d.Control("disconnect", rev) != "unavailable" || d.Control("packet-cancel", rev) != "packet-canceling" {
		t.Fatal("unsafe concurrent action")
	}
	select {
	case v := <-status:
		if v != "cancelled" {
			t.Fatal(v)
		}
	case <-time.After(time.Second):
		t.Fatal("not stopped")
	}
	if d.monitor.child == nil || d.packetLast != nil || d.Control("packet-cancel", rev) != "refresh" {
		t.Fatal("monitor or authority")
	}
}
