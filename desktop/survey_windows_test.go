package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
	"tailscale.com/types/key"
)

const surveyCode = "0123456789abcdef0123456789abcdef"

func surveyFixture(t *testing.T) (*Desktop, *fakeLocal, string, *SurveyPanel, string) {
	t.Helper()
	d, f, rev, packet := packetFixture(t)
	f.state.surveyNetwork = "hidden-network"
	f.state.pathPeers = append(f.state.pathPeers, pathMember{id: "private-other", name: "station", ip: netip.MustParseAddr("100.64.10.34"), pub: key.NewNode().Public(), online: true})
	d.last.state = f.state
	d.monitor.child.owner = f.state
	d.actions.survey = func(ctx context.Context, s controlState, targets []pathMember) (relaysurvey.Report, error) {
		if !sameOwner(s, f.state) || s.surveyNetwork != f.state.surveyNetwork || ctx.Err() != nil || len(targets) < 1 || len(targets) > 2 {
			t.Error("wrong survey scope")
		}
		r := relaysurvey.Refused(relaysurvey.Complete)
		for i, target := range targets {
			if !slices.Contains(f.state.pathPeers, target) {
				t.Error("unexpected target")
			}
			r.Sites = append(r.Sites, relaysurvey.Observation{Position: i + 1, Outcome: relaysurvey.Complete, Attempts: 3, Samples: []time.Duration{10, 30, 20}})
		}
		return r, nil
	}
	p := d.surveyPanel(d.last, d.packetPanel(d.last, d.monitorView()))
	if p == nil || len(p.Devices) != 2 || p.Result != nil || p.Devices[0].Key == packet || p.Devices[1].Key == p.Devices[0].Key {
		t.Fatal("invalid selection")
	}
	return d, f, rev, p, packet
}

func refreshSurvey(d *Desktop, s controlState) *SurveyPanel {
	d.last = &observation{state: s, revision: "fresh", at: time.Now()}
	return d.surveyPanel(d.last, d.packetPanel(d.last, d.monitorView()))
}

func TestSurveyExplicitVisibleScopeOrderAndRedaction(t *testing.T) {
	for _, pair := range []bool{false, true} {
		d, f, rev, p, _ := surveyFixture(t)
		cmd := "survey:" + p.Devices[1].Key + ":"
		refs := []string{p.Devices[1].Key}
		if pair {
			cmd += p.Devices[0].Key + ":" + surveyCode
			refs = append(refs, p.Devices[0].Key)
		} else {
			cmd += ":"
		}
		d.actions.confirm = func(ctx context.Context, message string) (bool, error) {
			if !strings.Contains(message, "station") || !strings.Contains(message, "33433") || strings.Contains(message, surveyCode) ||
				strings.Contains(message, "demo") != pair || strings.Contains(message, "对照记录") != pair {
				t.Fatal("incorrect prompt")
			}
			return true, nil
		}
		if code := d.Control(cmd, rev); code != "survey-complete" || d.Control(cmd, rev) != "refresh" || f.writes != 0 {
			t.Fatal(code)
		}
		out := refreshSurvey(d, f.state)
		if out == nil || !slices.Equal(out.Last, refs) || out.Result == nil || !out.Result.Valid(len(refs)) || pair != (out.Comparison != "") {
			t.Fatal("missing matching local result")
		}
		raw, e := json.Marshal(out)
		if e != nil {
			t.Fatal(e)
		}
		for _, hidden := range []string{"100.64.", "private-other", "private-self", "private-peer", "nodekey", surveyCode, f.state.surveyNetwork} {
			if strings.Contains(string(raw), hidden) {
				t.Fatal("private identifier in result")
			}
		}
		if pair {
			var record relaysurvey.Comparison
			if json.Unmarshal([]byte(out.Comparison), &record) != nil || len(record.Relays) != 2 || strings.Contains(out.Comparison, "station") {
				t.Fatal("invalid user transfer")
			}
			control, ok := out.Result.Compare(surveyCode, f.state.surveyNetwork, "linux-self", []string{"private-peer", "private-other"})
			if !ok || control.Group != record.Group || control.Origin == record.Origin || control.Relays[0] != record.Relays[1] || control.Relays[1] != record.Relays[0] {
				t.Fatal("could not pair client and Linux CLI")
			}
			f.state.pathPeers[0].pub = key.NewNode().Public()
		} else {
			d.surveyLast.report.Ended = time.Now().Add(-5 * time.Minute).UnixMilli()
		}
		if fresh := refreshSurvey(d, f.state); fresh.Result != nil || fresh.Comparison != "" || fresh.Last != nil || d.surveyLast != nil {
			t.Fatal("stale view")
		}
	}
}

func TestSurveyRejectsReplacedSelectionOrMissingConsent(t *testing.T) {
	for _, mode := range []string{"packet", "address", "empty", "same", "code", "third", "refused", "revoked", "after", "key", "user", "account", "clock", "worker", "budget", "disabled", "time", "invalid", "partial"} {
		t.Run(mode, func(t *testing.T) {
			d, f, rev, p, other := surveyFixture(t)
			k := p.Devices[0].Key
			cmd := "survey:" + k + "::"
			want := "unavailable"
			started := false
			switch mode {
			case "packet":
				cmd = "survey:" + other + "::"
			case "address":
				cmd = "survey:100.64.0.33::"
			case "empty":
				cmd = "survey::" + k + ":"
			case "same":
				cmd = "survey:" + k + ":" + k + ":"
			case "code":
				cmd += "invalid"
			case "third":
				cmd += ":" + other
			case "refused":
				f.reject = true
				want = "cancelled"
			case "revoked":
				d.monitor.status.Registration = "rejected"
			case "after", "time":
				want = "refresh"
			case "key":
				f.atPrompt = func() { f.state.pathPeers[0].pub = key.NewNode().Public() }
				want = "refresh"
			case "user":
				f.atPrompt = func() { f.state.user = "other-user" }
				want = "refresh"
			case "account":
				f.atPrompt = func() { f.state.surveyNetwork = "other-network" }
				want = "refresh"
			case "clock":
				d.last.at = time.Now().Add(-3 * time.Minute)
				want = "refresh"
			case "worker", "invalid":
				want = "survey-unavailable"
			case "budget", "disabled", "partial":
				want = "survey-" + mode
			}
			run := d.actions.survey
			d.actions.survey = func(ctx context.Context, s controlState, targets []pathMember) (relaysurvey.Report, error) {
				started = true
				r, err := run(ctx, s, targets)
				switch mode {
				case "after":
					f.state.surveyNetwork = "replaced-network"
				case "worker":
					err = errors.New("fixture")
				case "budget", "disabled":
					r = relaysurvey.Refused(mode)
				case "time":
					r.Ended += 1000
				case "invalid":
					r.Sites[0].Samples[0] = 0
				case "partial":
					r.Status = "partial"
					r.Sites[0] = relaysurvey.Observation{Position: 1, Outcome: relaysurvey.Timeout, Samples: []time.Duration{}}
				}
				return r, err
			}
			if got := d.Control(cmd, rev); got != want || f.writes != 0 || (d.surveyLast != nil) != (mode == "partial") {
				t.Fatal(got, want)
			}
			if started != slices.Contains([]string{"after", "time", "worker", "budget", "disabled", "partial", "invalid"}, mode) {
				t.Fatal("launch boundary")
			}
		})
	}
}

func TestSurveySpecificCancellation(t *testing.T) {
	for _, how := range []string{"request", "monitor"} {
		d, _, rev, p, _ := surveyFixture(t)
		started := make(chan struct{})
		monitor := make(chan struct{})
		d.monitor.child.done = monitor
		d.actions.survey = func(ctx context.Context, s controlState, targets []pathMember) (relaysurvey.Report, error) {
			close(started)
			<-ctx.Done()
			return relaysurvey.Report{}, ctx.Err()
		}
		result := make(chan string, 1)
		go func() { result <- d.Control("survey:"+p.Devices[0].Key+"::", rev) }()
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("worker not started")
		}
		if d.Control("packet-cancel", rev) != "refresh" || d.Control("survey-cancel", "stale") != "refresh" || d.Control("monitor-stop", rev) != "unavailable" {
			t.Fatal("unrelated cancellation")
		}
		if how == "request" {
			if got := d.Control("survey-cancel", rev); got != "survey-canceling" {
				t.Fatal(got)
			}
		} else {
			close(monitor)
		}
		select {
		case got := <-result:
			if got != "cancelled" || d.surveyLast != nil || d.monitor.child == nil {
				t.Fatal("authorization survived")
			}
		case <-time.After(time.Second):
			t.Fatal("didn't cancel")
		}
		d.monitor.child.done = nil
	}
}
