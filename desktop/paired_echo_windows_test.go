package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/ipn"
)

func TestMeasurementBindingUsesThisViewsIdentity(t *testing.T) {
	now := time.Now().UTC()
	state := controlState{state: "Running", node: "local-node", profile: "private-account", user: "private-user",
		peers: []exitChoice{{id: "private-one", label: "studio"}, {id: "private-two", label: "office"}}}
	c := &monitorChild{owner: state, probing: true, focus: "private-one", second: "private-two"}
	c.echo.values = []windowsfull.EchoResult{{At: now, Outcome: "timeout"}}
	c.other.values = []windowsfull.EchoResult{{At: now, Outcome: "received", RTT: time.Millisecond}}
	m := &desktopMonitor{child: c, status: MonitorView{State: "running", Registration: "approved"}}
	baseline := &linkBaseline{at: now, owner: state, slots: map[string]string{
		"private-one": "AAAAAAAAAAAAAAAA", "private-two": "BBBBBBBBBBBBBBBB",
	}}
	d := &Desktop{monitor: m, last: &observation{state: state}, previous: baseline}
	current := func() (*ConnectionView, *MonitorView) {
		v := &ConnectionView{Rows: []ConnectionRow{
			{Slot: "CCCCCCCCCCCCCCCC", Name: "studio", Online: true},
			{Slot: "BBBBBBBBBBBBBBBB", Name: "office", Online: true},
			{Slot: "AAAAAAAAAAAAAAAA", Name: "studio", Online: true},
		}}
		return v, d.monitorSnapshot(v)
	}
	v, monitor := current()
	if v.Rows[0].Measurement != 0 || v.Rows[1].Measurement != 2 || v.Rows[2].Measurement != 1 ||
		len(monitor.Samples) != 1 || len(monitor.SecondSamples) != 1 ||
		monitor.Samples[0].Outcome != "timeout" || monitor.SecondSamples[0].RTTMs != 1 {
		t.Fatal("measurement followed row order or display name")
	}
	raw, err := json.Marshal(v)
	if err != nil || strings.Contains(string(raw), "private-") || strings.Count(string(raw), `"measurement":`) != 2 {
		t.Fatal("unexpected projection")
	}
	for _, test := range []string{"unlisted", "stale-view", "changed-name", "duplicate-id", "ineligible", "no longer approved", "owner", "stopping", "passive"} {
		t.Run(test, func(t *testing.T) {
			defer func(last observation, previous linkBaseline, child monitorChild, status MonitorView) {
				*d.last, *baseline, *c, m.status = last, previous, child, status
			}(*d.last, *baseline, *c, m.status)
			switch test {
			case "unlisted":
				baseline.slots = map[string]string{"private-two": "BBBBBBBBBBBBBBBB"}
			case "stale-view":
				baseline.owner.profile = "different"
			case "changed-name":
				d.last.state.peers = []exitChoice{{id: "private-one", label: "renamed"}}
			case "duplicate-id":
				d.last.state.peers = []exitChoice{state.peers[0], state.peers[0]}
			case "ineligible":
				d.last.state.peers = state.peers[1:]
			case "no longer approved":
				m.status.Registration = "rejected"
			case "owner":
				c.owner.user = "different"
			case "stopping":
				m.status.State = "stopping"
			case "passive":
				c.probing = false
			}
			v, preview := current()
			if v.Rows[0].Measurement != 0 || v.Rows[2].Measurement != 0 {
				t.Fatal("unverified attribution")
			}
			if !preview.CanPassive && (len(preview.Samples)+len(preview.SecondSamples) > 0 || v.Measuring != "" || v.SecondMeasuring != "" || v.Rows[1].Measurement != 0) {
				t.Fatal("preview after loss of scope")
			}
		})
	}
}

func TestDesktopPairedEchoConsent(t *testing.T) {
	for _, tc := range []string{"accept", "cancel", "picker-cancel", "peer-gone", "first-renamed", "stale-account", "denied", "replaced-after-drain"} {
		t.Run(tc, func(t *testing.T) {
			d, api, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
			const first, second = "first-id", "next-id"
			api.state.peers = []exitChoice{{id: first, label: "studio"}, {id: second, label: "notebook"}}
			begun := make(chan windowsfull.MonitorTarget, 4)
			d.monitor = &desktopMonitor{start: func(ctx context.Context, _ controlState, target windowsfull.MonitorTarget, report func(byte) bool) error {
				report(windowsfull.MonitorApproved)
				begun <- target
				<-ctx.Done()
				if tc == "replaced-after-drain" && target.Focus == first && target.SecondFocus == "" {
					api.state.peers = []exitChoice{{id: first, label: "studio"}, {id: "another-id", label: "notebook"}}
				}
				return ctx.Err()
			}}
			next := func() windowsfull.MonitorTarget {
				select {
				case target := <-begun:
					return target
				case <-time.After(time.Second):
					t.Fatal("missing run")
					return windowsfull.MonitorTarget{}
				}
			}
			if !d.monitor.launch(d.ctx, api.state, windowsfull.MonitorTarget{Focus: first}) || next().Focus != first {
				t.Fatal("initial focus")
			}
			observe := func() *MonitorView { d.preview(t.Context(), Network{State: "Running"}); return d.monitorView() }
			v := observe()
			if !v.CanPair || v.Paired || !v.Probing || !v.CanPassive || v.CanProbe {
				t.Fatal("invalid pair action")
			}
			d.actions.choose = func(_ context.Context, menu []exitChoice, purpose string) (int, error) {
				if purpose != "monitor-pair" || len(menu) != 1 || menu[0].id != second {
					t.Fatal("other choices admitted")
				}
				if tc == "picker-cancel" {
					return -1, nil
				}
				return 0, nil
			}
			d.actions.confirm = func(_ context.Context, msg string) (bool, error) {
				if !strings.Contains(msg, "studio") || !strings.Contains(msg, "notebook") || strings.Contains(msg, first) || strings.Contains(msg, second) {
					t.Fatal("unsafe confirmation")
				}
				switch tc {
				case "cancel":
					return false, nil
				case "first-renamed":
					api.state.peers = []exitChoice{{id: first, label: "studio-different"}, {id: second, label: "notebook"}}
				case "peer-gone":
					api.state.peers = api.state.peers[:1]
				case "stale-account":
					api.state.profile = "other"
				case "denied":
					d.monitor.event(d.monitor.child, windowsfull.MonitorDenied)
				}
				return true, nil
			}
			got := d.Control("monitor-pair", v.Revision)
			if tc != "accept" {
				if got == "monitoring" || len(begun) != 0 || api.writes != 0 {
					t.Fatal("changed monitor after invalid choice")
				}
				if tc == "cancel" || tc == "picker-cancel" {
					if current := observe(); got != "pair-skipped" || !current.Probing || !current.CanPair {
						t.Fatal("canceled pair lost original")
					}
				}
				return
			}
			if got != "monitoring" || next() != (windowsfull.MonitorTarget{Focus: first, SecondFocus: second, EchoResults: true}) {
				t.Fatal("wrong pair")
			}
			v = observe()
			if !v.Paired || v.CanPair || v.CanProbe || !v.CanPassive {
				t.Fatal("continued adding peers")
			}
			var links ConnectionView
			v = d.monitorSnapshot(&links)
			if links.Measuring != "studio" || links.SecondMeasuring != "notebook" {
				t.Fatal("wrong labels")
			}
			b, err := json.Marshal(v)
			if err != nil || strings.Contains(string(b), "notebook") || strings.Contains(string(b), second) || strings.Contains(string(b), first) {
				t.Fatal("identity in monitor view")
			}
			d.actions.confirm = func(context.Context, string) (bool, error) { return true, nil }
			if d.Control("monitor-passive", v.Revision) != "monitoring" || next() != (windowsfull.MonitorTarget{}) || api.writes != 0 {
				t.Fatal("selections survived opt-out")
			}
		})
	}
}

func TestDesktopPairedEchoFrameSeparation(t *testing.T) {
	d, api, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
	c := &monitorChild{owner: api.state, focus: "private-one", probing: true}
	m := &desktopMonitor{child: c, status: MonitorView{State: "running", Registration: "approved"}}
	if m.event(c, windowsfull.MonitorSecondEcho) {
		t.Fatal("unauthorized stream")
	}
	c.second = "private-two"
	now := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Minute)
	emit := func(second bool, at time.Time, rtt time.Duration) {
		f, ok := (windowsfull.EchoResult{At: at, Outcome: "received", RTT: rtt}).Frame()
		if !ok {
			t.Fatal("frame")
		}
		if second {
			f[0] = windowsfull.MonitorSecondEcho
		}
		for _, b := range f {
			if !m.event(c, b) {
				t.Fatal("frame refused")
			}
		}
	}
	// Deliberately put both marker bytes inside each valid RTT payload.
	emit(true, now, 0x715171)
	emit(false, now, 0x517151)
	emit(false, now.Add(-time.Second), time.Millisecond)
	emit(true, now.Add(time.Second), 3*time.Millisecond)
	d.monitor = m
	v := d.monitorView()
	if !v.Paired || len(v.Samples) != 1 || len(v.SecondSamples) != 2 || v.Samples[0].RTTMs != float64(0x517151)/1e6 || v.SecondSamples[0].RTTMs != float64(0x715171)/1e6 || v.SecondSamples[1].RTTMs != 3 {
		t.Fatal("previews mixed")
	}
	d.last.state.profile = "other"
	if v := d.monitorView(); v.Paired || v.Probing || len(v.Samples)+len(v.SecondSamples) != 0 {
		t.Fatal("pair followed profile")
	}
	d.monitor = nil
}
