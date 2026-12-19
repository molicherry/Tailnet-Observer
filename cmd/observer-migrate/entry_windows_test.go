//go:build windows && amd64 && observer_migration

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestWinTrialCLI(t *testing.T) {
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
		{"rollback", demoRun}, {"confirm", demoRun}, {"begin", "--relogin", "--baseline-verified", "--recovery-console"},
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
}
