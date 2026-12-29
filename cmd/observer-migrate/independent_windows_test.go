//go:build windows && amd64 && observer_migration

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

type partialReceipt struct{}

func (partialReceipt) Write(data []byte) (int, error) { return len(data) - 1, nil }

func TestIndependentWizardOnlyReportsFreshBusinessConfirmation(t *testing.T) {
	for _, version := range []string{"1.104.7", "1.106.6"} {
		for _, choice := range []struct {
			name    string
			answers []bool
			phase   string
		}{
			{"cancel", []bool{false}, ""},
			{"keep-stock", []bool{true, false}, ""},
			{"different-identity", []bool{true, true, false}, restored},
			{"business-declined", []bool{true, true, true, false}, restored},
			{"committed", []bool{true, true, true, true}, committed},
		} {
			t.Run(version+"/"+choice.name, func(t *testing.T) {
				h := syntheticWindows(t, true)
				h.sameDevice()
				h.base.Version = version
				w := testWizard(t, h, choice.answers...)
				w.independent = true
				ask := w.ask
				var prompts []string
				w.ask = func(s string) (bool, error) {
					prompts = append(prompts, s)
					return ask(s)
				}
				got, err := w.open(t.Context())
				if err != nil || got.Phase != choice.phase || len(prompts) != len(choice.answers) {
					t.Fatalf("unexpected outcome %s %v", got.Phase, err)
				}
				if len(prompts) == 4 && !strings.Contains(prompts[3], "卸载原版 Tailscale") {
					t.Fatal("missing explicit removal warning")
				}
				var stdout bytes.Buffer
				err = writeOwnershipReceipt(&stdout, got)
				if got.Phase == committed {
					if err != nil || stdout.String() != windowsfull.OwnershipReceipt(got.ID, version) || stdout.Len() != 70 ||
						strings.Contains(stdout.String(), got.ID) || strings.Contains(stdout.String(), got.Original.Identity.Node) ||
						!errors.Is(writeOwnershipReceipt(partialReceipt{}, got), errState) {
						t.Fatal("bad, identifying or partial receipt")
					}
					if _, e := w.open(t.Context()); !errors.Is(e, errState) {
						t.Fatal("reused committed request")
					}
					h.must(t, "rollback", restored)
				} else if err == nil || stdout.Len() != 0 {
					t.Fatal("receipt without approval")
				}
				h.checkOriginal(t)
			})
		}
	}
}

func TestIndependentWizardRejectsExistingRecovery(t *testing.T) {
	for _, phase := range []string{awaitingIdentity, verified, restored} {
		h := syntheticWindows(t, true)
		h.sameDevice()
		h.must(t, "begin", awaitingIdentity)
		if phase == verified {
			h.must(t, "verify", verified)
		}
		if phase == restored {
			h.must(t, "rollback", restored)
		}
		w := testWizard(t, h)
		w.independent = true
		before := len(h.transitions)
		if tx, err := w.open(t.Context()); !errors.Is(err, errState) || tx.Phase != phase || len(h.transitions) != before {
			t.Fatal("accepted an existing migration", phase)
		}
		if phase != restored {
			h.must(t, "rollback", restored)
		}
		h.checkOriginal(t)
	}
}

func TestIndependentWizardCommandIsNotAnUninstallCommand(t *testing.T) {
	c, ok := trialCommand([]string{"wizard", "--prepare-independent"})
	if !ok || c.action != "wizard-independent" {
		t.Fatal("missing interactive independent route")
	}
	for _, args := range [][]string{{"wizard-independent"}, {"wizard", "--prepare-independent", "--restore-only"}, {"wizard", "--prepare-independent", "--confirm"}, {"--prepare-independent"}, {"uninstall"}, {"wizard", "--uninstall"}} {
		if _, ok := trialCommand(args); ok {
			t.Fatal("accepted unsafe command", args)
		}
	}
}
