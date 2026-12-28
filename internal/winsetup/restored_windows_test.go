//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestRestoredEligibilityRequiresAllEvidence(t *testing.T) {
	i := observed(preserve)
	i.evidence, i.noGuard, i.ownership = journalPresent, false, productMissing
	i.supplement, i.private, i.recovery, i.stock.Destination = "missing", "present", "present", "present"
	r := recordedRun{strings.Repeat("a", 32), "restored", "1.106.6"}
	if !restoredEligible(i, r) {
		t.Fatal("verified, restored stock was not eligible")
	}
	for phase := range phases {
		run := r
		run.phase = phase
		if restoredEligible(i, run) != (phase == "restored") {
			t.Fatal("wrong admission", phase)
		}
	}
	for name, change := range map[string]func(*inspection, *recordedRun){
		"missing":          func(_ *inspection, r *recordedRun) { r.id = "" },
		"invalid":          func(_ *inspection, r *recordedRun) { r.id = strings.Repeat("Z", 32) },
		"other version":    func(_ *inspection, r *recordedRun) { r.version = "1.106.4" },
		"no guard":         func(i *inspection, _ *recordedRun) { i.noGuard = true },
		"no record":        func(i *inspection, _ *recordedRun) { i.evidence = preparedOnly },
		"committed owner":  func(i *inspection, _ *recordedRun) { i.ownership = productInstalled },
		"unknown owner":    func(i *inspection, _ *recordedRun) { i.ownership = productUncertain },
		"transfer":         func(i *inspection, _ *recordedRun) { i.transferInProgress = true },
		"slot unavailable": func(i *inspection, _ *recordedRun) { i.supplement = "unknown" },
		"full unavailable": func(i *inspection, _ *recordedRun) { i.stock.Destination = "missing" },
		"stock missing":    func(i *inspection, _ *recordedRun) { i.originalUnavailable = true },
		"stock signature":  func(i *inspection, _ *recordedRun) { i.stock.Signature = "unknown" },
		"stock state":      func(i *inspection, _ *recordedRun) { i.stock.StateFile = "missing" },
		"process":          func(i *inspection, _ *recordedRun) { i.stock.RunningImage = "unknown" },
		"stopped":          func(i *inspection, _ *recordedRun) { i.stock.Service = "stopped" },
		"full running":     func(i *inspection, _ *recordedRun) { i.stock.Layout = "other" },
		"disabled":         func(i *inspection, _ *recordedRun) { i.stock.Startup = "disabled" },
	} {
		t.Run(name, func(t *testing.T) {
			current, run := i, r
			change(&current, &run)
			if restoredEligible(current, run) {
				t.Fatal("unsafe handover")
			}
		})
	}
	if !strings.Contains(restoredQuestion, "单独") || !strings.Contains(restoredQuestion, "原版") {
		t.Fatal("missing consent boundary")
	}
}

func TestRestoredDirectoryIsOneClosedSet(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	id := strings.Repeat("b", 32)
	files := []string{"trial.record", "writer.lock", "wizard.lock", "recovery.pulse", id + "-before.bin", id + "-stopped.bin", id + ".closed"}
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range files {
		write(file)
	}
	if !windowsfull.RestoredInventory(ctx, dir, id) {
		t.Fatal("missing complete directory")
	}
	for _, file := range files {
		if err := os.Remove(filepath.Join(dir, file)); err != nil {
			t.Fatal(err)
		}
		if windowsfull.RestoredInventory(ctx, dir, id) {
			t.Fatal("accepted missing", file)
		}
		write(file)
	}
	for _, file := range []string{"core-update.pending", "other", strings.Repeat("a", 32) + ".closed", id + ".handoff"} {
		write(file)
		if windowsfull.RestoredInventory(ctx, dir, id) {
			t.Fatal("accepted extra", file)
		}
		if err := os.Remove(filepath.Join(dir, file)); err != nil {
			t.Fatal(err)
		}
	}
	if windowsfull.RestoredInventory(ctx, dir, strings.Repeat("a", 32)) {
		t.Fatal("different run")
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if windowsfull.RestoredInventory(c, dir, id) {
		t.Fatal("canceled inventory")
	}
}

func TestRestoredActivationAndCompensation(t *testing.T) {
	for _, start := range []struct {
		name       string
		s          guardState
		supplement string
		ok         bool
	}{
		{"original", guardState{instance: "old"}, "missing", true},
		{"published", guardState{instance: "old"}, "present", true},
		{"configured", guardState{instance: "old", configured: true}, "present", true},
		{"stopped mid-switch", guardState{configured: true}, "present", true},
		{"original stopped", guardState{}, "missing", false},
		{"unexpected", guardState{active: true, instance: "other"}, "present", false},
		{"new without slot", guardState{configured: true}, "missing", false},
		{"completed", guardState{instance: "current", active: true, configured: true}, "present", false},
	} {
		t.Run(start.name, func(t *testing.T) {
			if canUpdateRestored(start.s, start.s.configured, start.supplement) != start.ok ||
				canUpdateRestored(start.s, !start.s.configured, start.supplement) {
				t.Fatal("wrong guard admission")
			}
			if !start.ok {
				return
			}
			for _, mode := range []string{"verified", "failed", "changed", "canceled", "busy", "new instance"} {
				f := guardFixture{t: t, state: start.s}
				c, cancel := context.WithCancel(t.Context())
				g := f.control()
				checked := 0
				err := activateRestored(c, g, start.s, func(context.Context) error {
					checked++
					if !f.state.ready(true) || f.locked {
						t.Fatal("checked before new guard owned the service")
					}
					switch mode {
					case "verified":
						return nil
					case "changed":
						f.state.instance = "concurrent"
					case "canceled":
						cancel()
						return nil
					case "busy":
						f.busy = true
					case "new instance":
						f.state.instance = "other"
						return nil
					}
					return errRestoreProof
				})
				cancel()
				if checked != 1 || f.locked {
					t.Fatal("bad proof lifetime")
				}
				switch mode {
				case "verified":
					if err != nil || !f.state.ready(true) {
						t.Fatal(mode, err)
					}
				case "failed", "canceled":
					if !errors.Is(err, errGuardReverted) || !f.state.ready(false) {
						t.Fatal(mode, err)
					}
				default:
					if !errors.Is(err, errGuardUnknown) || !f.state.ready(true) {
						t.Fatal("replaced a concurrent service", mode, err)
					}
				}
			}
		})
	}
}

func TestRestoredOnlyFixedReasons(t *testing.T) {
	for i := windowsfull.RestoredKit; i <= windowsfull.RestoredPrivate; i++ {
		if i.WindowsMigrationExit() != int(i) || !strings.HasPrefix(problemMessage(errors.Join(errors.New("redact me"), i)), "REC") ||
			strings.Contains(problemMessage(i), "redact me") {
			t.Fatal("unclassified child error", int(i))
		}
	}
	for _, bad := range []windowsfull.RestoredIssue{-1, 0, 1, 4, 30, 38, 255} {
		if problemMessage(bad) != "" || bad.WindowsMigrationExit() != 1 {
			t.Fatal("accepted unexpected code", int(bad))
		}
	}
}
