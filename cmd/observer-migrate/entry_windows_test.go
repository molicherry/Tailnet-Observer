//go:build windows && amd64 && observer_migration

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestRefreshCLI(t *testing.T) {
	for _, a := range [][]string{{"update-check"}, {"update-start", "--recovery-console"}, {"update-rollback", "--recovery-console"}, {"update-confirm", "--business-verified"}} {
		if c, ok := trialCommand(a); !ok || c.action != a[0] {
			t.Fatal("rejected", a)
		}
		for _, bad := range [][]string{append(a, "extra"), a[:len(a)-1], {a[0], "--yes"}} {
			if _, ok := trialCommand(bad); ok {
				t.Fatal("unexpected consent", bad)
			}
		}
	}
}

func TestWinTrialCLI(t *testing.T) {
	for _, args := range [][]string{{"plan", "--preserve-identity"}, {"begin", "--recovery-console", "--baseline-verified", "--preserve-identity"}} {
		if c, ok := trialCommand(args); !ok || !c.preserve || c.action != args[0] {
			t.Fatal("missing dedicated same-device mode")
		}
		if _, ok := parse(args); ok {
			t.Fatal("same-device mode leaked into regular CLI")
		}
	}
	for _, args := range [][]string{
		{"status"}, {"plan"}, {"guard"}, {"begin", "--recovery-console", "--baseline-verified", "--relogin"},
		{"verify", demoRun, demoNode}, {"confirm", demoRun, "--business-verified"}, {"rollback", demoRun, "--recovery-console"},
	} {
		if _, ok := trialCommand(args); !ok {
			t.Fatal("missing explicit command", args[0])
		}
	}
	for _, args := range [][]string{
		nil, {"watch"}, {"check-original"}, {"guard-stop"}, {"plan", "--path"}, {"begin"}, {"guard", "--command"}, {"verify", demoRun, "https://example.invalid"},
		{"wizard", "--confirm"}, {"wizard", "--relogin"}, {"wizard", "path"},
		{"wizard", "--restore-only", "--confirm"}, {"wizard-restore"},
		{"rollback", demoRun}, {"confirm", demoRun}, {"begin", "--relogin", "--baseline-verified", "--recovery-console"},
		{"begin", "--preserve-identity"}, {"plan", "--preserve-identity", "path"}, {"begin", "--recovery-console", "--baseline-verified", "--preserve-identity", "--relogin"},
		{"begin", "--recovery-console", "--baseline-verified", "--relogin", "--preserve-identity"}, {"guard", "--preserve-identity"},
	} {
		if _, ok := trialCommand(args); ok {
			t.Fatal("accepted invalid option")
		}
	}
	var out bytes.Buffer
	if windowsTrialEntry == nil || runWindowsTrial([]string{"--help"}, &out) != nil || !strings.Contains(out.String(), "--business-verified") {
		t.Fatal("dedicated entry missing")
	}
	if trialPublicKey != "" {
		t.Fatal("test program must not carry a release key")
	}
	if err := runWindowsTrial([]string{"plan"}, &out); !errors.Is(err, errTrialDenied) {
		t.Fatal("missing trust anchor did not block live operation")
	}
	if cmd, ok := trialCommand([]string{"wizard"}); !ok || cmd.action != "wizard" {
		t.Fatal("missing interactive setup")
	}
	if cmd, ok := trialCommand([]string{"wizard", "--restore-only"}); !ok || cmd.action != "wizard-restore" {
		t.Fatal("missing restore-only setup")
	}
}
