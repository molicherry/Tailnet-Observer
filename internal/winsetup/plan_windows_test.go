//go:build windows && amd64

package winsetup

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func observed(action route) inspection {
	i := inspection{programs: "missing", data: "missing", profile: "missing", recovery: "missing", private: "missing", noGuard: true}
	i.stock = windowsfull.OriginalEvidence{Workstation: true, Service: "missing", StateFile: "missing", Destination: "missing"}
	switch action {
	case preserve:
		i.programs, i.data = "present", "present"
		i.stock = windowsfull.OriginalEvidence{ServerX64: true, Service: "running", Startup: "automatic", Layout: "standard", RunningImage: "path_matched", FileVersion: "1.106.6", Signature: "verified_cached", StateFile: "present", Destination: "missing"}
	case resume:
		i.private, i.recovery, i.noGuard = "present", "present", false
		i.evidence = journalPresent
		i.stock.Destination = "present"
	case blocked:
		i.stock.Service = "unknown"
	}
	return i
}

func TestDecision(t *testing.T) {
	for _, r := range []route{clean, preserve, resume} {
		i := observed(r)
		for _, server := range []bool{true, false} {
			i.stock.Workstation, i.stock.ServerX64 = !server, server
			action, why := i.decision()
			if action != r || len(why) != 0 {
				t.Fatalf("wrong %s: %s %v", r, action, why)
			}
		}
	}
	for _, name := range release.WindowsOriginals() {
		i := observed(preserve)
		i.stock.FileVersion = name
		i.stock.Startup = "manual"
		if i.choice() != preserve {
			t.Fatal(name)
		}
	}
	for _, tc := range []struct {
		route  route
		why    string
		change func(*inspection)
	}{
		{clean, "platform", func(i *inspection) { i.stock.ServerX64 = true }},
		{resume, "platform", func(i *inspection) { i.stock.Workstation = false }},
		{clean, "recovery", func(i *inspection) { i.noGuard = false }},
		{preserve, "recovery", func(i *inspection) { i.private = "present" }},
		{preserve, "recovery_access", func(i *inspection) { i.recovery = "access_denied" }},
		{resume, "recovery_access", func(i *inspection) { i.evidence = undetermined }},
		{resume, "incomplete", func(i *inspection) { i.evidence = incomplete }},
		{resume, "prepared", func(i *inspection) { i.evidence = preparedOnly }},
		{clean, "residual", func(i *inspection) { i.programs = "present" }},
		{clean, "residual", func(i *inspection) { i.stock.StateFile = "access_denied" }},
		{clean, "residual", func(i *inspection) { i.data = "present" }},
		{preserve, "destination", func(i *inspection) { i.stock.Destination = "unknown" }},
		{preserve, "destination", func(i *inspection) { i.profile = "present" }},
		{preserve, "service", func(i *inspection) { i.stock.Service = "stopped" }},
		{preserve, "service", func(i *inspection) { i.stock.Startup = "disabled" }},
		{preserve, "service", func(i *inspection) { i.stock.Layout = "other" }},
		{preserve, "process", func(i *inspection) { i.stock.RunningImage = "unknown" }},
		{preserve, "signature", func(i *inspection) { i.stock.Signature = "untrusted" }},
		{preserve, "version", func(i *inspection) { i.stock.FileVersion = "1.106.7" }},
		{preserve, "state", func(i *inspection) { i.stock.StateFile = "empty" }},
	} {
		i := observed(tc.route)
		tc.change(&i)
		a, why := i.decision()
		if a != blocked || !slices.Equal(why, []string{tc.why}) || reasons[tc.why] == "" {
			t.Errorf("%s %s => %s %v", tc.route, tc.why, a, why)
		}
	}
}

func TestPreviewReportsOnlyPublicFacts(t *testing.T) {
	i := observed(preserve)
	i.stock.RunningImage, i.stock.StateFile = "access_denied", "access_denied"
	r := report(i, nil)
	if r.Action != blocked || !slices.Equal(r.Reasons, []string{"process_access", "state_access"}) || !strings.Contains(r.Message(), "管理员") {
		t.Fatal(r)
	}
	const opaque = "private-marker"
	i.stock.FileVersion, i.stock.Layout, i.stock.StateFile = opaque, opaque, opaque
	for _, err := range []error{nil, errors.New(opaque)} {
		r = report(i, err)
		b, e := json.Marshal(r)
		if e != nil || strings.Contains(string(b)+r.Message(), opaque) || !r.ReadOnly || r.Action != blocked || r.Original != "" {
			t.Fatal("untrusted field in report")
		}
	}
}

func sampleKeys() Keys {
	return Keys{Setup: strings.Repeat("1a", 32), Migration: strings.Repeat("2b", 32), Installer: strings.Repeat("3c", 32)}
}

func TestSetupDecisionAndRepeat(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first route
		trace string
		fail  bool
	}{
		{"clean", clean, "read ask read clean ", false},
		{"preserve", preserve, "read ask read check preserve wizard ", false},
		{"reopen", resume, "read ask read wizard ", false},
		{"reject recovery", resume, "read ask ", false},
		{"swapped recovery", resume, "read ask read ", true},
		{"wrong choice", preserve, "read ask ", true},
		{"not supported", blocked, "read ", true},
		{"missing installer", clean, "read ", true},
		{"missing migration", preserve, "read ", true},
		{"missing recovery", resume, "read ", true},
		{"decline", preserve, "read ask ", false},
		{"prompt error", clean, "read ask ", true},
		{"replaced", preserve, "read ask read ", true},
		{"changed version", preserve, "read ask read ", true},
		{"relocated", clean, "read ask read ", true},
		{"cancel before", preserve, "", true},
		{"cancel after", preserve, "read ask read check preserve ", true},
		{"stage failed", preserve, "read ask read check preserve ", true},
		{"prepared retry", preserve, "read ask read check wizard ", false},
		{"unattended off", preserve, "read ask read check ", true},
		{"prepared blocked", preserve, "read ask read check ", true},
		{"inspect current", preserve, "read ask read info ", true},
		{"inspect recovery", resume, "read ask read info ", true},
		{"refresh", preserve, "read ask ", true},
		{"changed record", preserve, "read ask read ", true},
		{"not an operator", clean, "read ask ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			keys := sampleKeys()
			switch tc.name {
			case "missing installer":
				keys.Installer = ""
			case "missing migration", "missing recovery":
				keys.Migration = ""
			case "cancel before":
				cancel()
			}
			var trace string
			i := observed(tc.first)
			if strings.HasPrefix(tc.name, "prepared") || tc.name == "changed record" {
				i.private, i.recovery, i.stock.Destination = "present", "present", "present"
				i.evidence = preparedOnly
			}
			p := windowsfull.TrialPaths{FullDir: "initial"}
			f := flow{
				inspect: func(context.Context) (windowsfull.TrialPaths, inspection, error) { trace += "read "; return p, i, nil },
				choose: func(_ context.Context, r Report) (route, error) {
					trace += "ask "
					if r.Action != tc.first {
						t.Fatal("wrong warning")
					}
					switch tc.name {
					case "refresh":
						return recheck, nil
					case "inspect current", "inspect recovery", "not an operator":
						return details, nil
					case "changed record":
						i.evidence = journalPresent
					case "decline", "reject recovery":
						return "", nil
					case "wrong choice":
						return clean, nil
					case "prompt error":
						return r.Action, errPackage
					case "replaced", "swapped recovery":
						i = observed(clean)
					case "changed version":
						i.stock.FileVersion = "1.106.4"
					case "relocated":
						p.FullDir = "changed"
					}
					return r.Action, nil
				},
				info: func(context.Context, windowsfull.TrialPaths, inspection) error {
					trace += "info "
					return nil
				},
				check: func(context.Context, windowsfull.TrialPaths, inspection) error {
					trace += "check "
					if tc.name == "unattended off" || tc.name == "prepared blocked" {
						return windowsfull.ErrUnattendedOff
					}
					return nil
				},
				install: func(_ context.Context, _ windowsfull.TrialPaths, r route) error {
					trace += string(r) + " "
					switch tc.name {
					case "stage failed":
						return errPackage
					case "cancel after":
						cancel()
					}
					return nil
				},
				wizard: func(context.Context, windowsfull.TrialPaths, inspection) error { trace += "wizard "; return nil },
			}
			if err := f.start(ctx, keys); (err != nil) != tc.fail || trace != tc.trace {
				t.Fatalf("trace %q error %v", trace, err)
			}
		})
	}
}
