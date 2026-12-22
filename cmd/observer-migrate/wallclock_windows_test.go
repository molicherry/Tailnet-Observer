//go:build windows && amd64 && integration && migrationlab && migrationclock

package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// Only read the Windows boot identifier, uptime and UTC from the native host.
// Every service operation and every byte of original state stays synthetic.
type realClockHost struct{ *mockWindows }

func (realClockHost) clock() (stamp, error) { return (nativeWindows{}).clock() }

// Opt in explicitly. Keep all three independent, private journals active over
// the same wall-clock window. A completed decision must outlive the timer.
func TestWinRealTimeRecovery(t *testing.T) {
	runWindowsTrialClock(t, false)
}

func TestWinPreserveRealTimeRecovery(t *testing.T) {
	runWindowsTrialClock(t, true)
}

func runWindowsTrialClock(t *testing.T, preserve bool) {
	t.Helper()
	if window != 15*time.Minute {
		t.Fatal("unexpected trial window")
	}
	first, expected := waiting, demoNode
	if preserve {
		first, expected = awaitingIdentity, "original-client"
	}
	for _, phase := range []string{first, verified, committed} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			const interval = 5 * time.Second
			ctx, cancel := context.WithTimeout(t.Context(), window+time.Minute)
			defer cancel()
			h := realClockHost{syntheticWindows(t, phase != first)}
			if preserve {
				h.sameDevice()
			}
			var id string
			step := func(action string) (transaction, error) {
				t.Helper()
				tx, err := winAction(ctx, h, h.vault, command{action: action, id: id, expected: expected, preserve: preserve && action == "begin"})
				record, readErr := h.vault.load()
				if readErr != nil || !record.valid() || tx != record.Trial || record.Kit != h.kitSum {
					t.Fatalf("lost durable transaction at %s: %v %v", action, err, readErr)
				}
				return tx, err
			}
			start := time.Now()
			tx, err := step("begin")
			if err != nil || tx.Phase != first || tx.preserves() != preserve || tx.Before == tx.Stopped || !h.u.full || h.u.automatic {
				t.Fatal("begin", tx.Phase, err)
			}
			id = tx.ID
			h.pending = phase == waiting
			if preserve {
				h.writeSlot(t, tx, 1, syntheticUpdated)
				h.raw = []byte(syntheticUpdated)
			}
			if phase != first {
				tx, err = step("verify")
				if err != nil || tx.Phase != verified {
					t.Fatal("verify", tx.Phase, err)
				}
			}
			if phase == committed {
				tx, err = step("confirm")
				if err != nil || tx.Phase != committed {
					t.Fatal("confirm", tx.Phase, err)
				}
			}
			if tx.Phase != phase || h.u.automatic != (phase == committed) {
				t.Fatal("incorrect start policy")
			}
			baseline, active := len(h.transitions), h.u
			tick := time.NewTicker(interval)
			defer tick.Stop()
			var final transaction
			checks := 0
			for {
				select {
				case <-ctx.Done():
					t.Fatal("recovery did not finish within the observation window")
				case <-tick.C:
				}
				checks++
				before, clockErr := h.clock()
				got, watchErr := step("watch")
				after, nextErr := h.clock()
				if clockErr != nil || nextErr != nil || tx.Start.Boot != after.Boot || tx.Start.Boot != before.Boot ||
					got.Start != tx.Start || got.ID != id || got.Attempts != 0 {
					t.Fatal("clock or transaction changed")
				}
				elapsed := time.Since(start)
				if final.ID != "" {
					if got != final || watchErr != nil || len(h.transitions) != baseline || h.u != active {
						t.Fatal("next check repeated or modified the final decision")
					}
					if preserve {
						marker := ""
						if phase == committed {
							marker = id + ".handoff"
						}
						if h.vault.onlyHandoff(marker) != nil || string(h.raw) != syntheticUpdated || h.restored != 0 {
							t.Fatal("handoff retirement or latest write changed after the deadline")
						}
					}
					break
				}
				if got.Phase == restored {
					if phase == committed || !errors.Is(watchErr, errExpired) || tx.Start.live(after) ||
						elapsed < window-time.Second || elapsed > window+2*interval ||
						!slices.Equal(h.transitions[baseline:], []winChange{stopCore, originalCore, startCore}) {
						t.Fatal("incorrect expiry or recovery sequence", elapsed, watchErr)
					}
					h.checkOriginal(t)
				} else {
					if watchErr != nil || got != tx || len(h.transitions) != baseline || h.u != active {
						t.Fatal("unexpected change while monitoring", got.Phase, watchErr)
					}
					if tx.Start.live(before) {
						continue
					}
					if phase != committed {
						t.Fatal("unconfirmed trial was extended")
					}
				}
				final, active, baseline = got, h.u, len(h.transitions)
				t.Logf("checks=%d elapsed_ms=%d final=%s", checks, elapsed.Milliseconds(), final.Phase)
			}
		})
	}
}
