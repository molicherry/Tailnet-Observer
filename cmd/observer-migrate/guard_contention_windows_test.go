package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// Use a real exclusive Windows handle and protected journal. The synthetic
// clock advances only when the competing foreground call is actually waiting.
func TestWinGuardContention(t *testing.T) {
	for _, scenario := range []string{"status", "verify", "stale", "expired", "cancel", "busy", "no-replay"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := syntheticWindows(t, true)
				before := h.must(t, "begin", waiting)
				n := len(h.transitions)
				lock, err := h.vault.lock(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				release := func() {
					if lock != nil {
						e := lock.Close()
						lock = nil
						if e != nil {
							t.Fatal(e)
						}
					}
				}
				defer release()
				start := time.Now()
				if scenario == "no-replay" {
					for _, action := range []string{"watch", "guard-stop", "begin", "plan", "confirm", "rollback"} {
						_, err := winAction(t.Context(), h, h.vault, command{action: action, id: before.ID})
						if !errors.Is(err, errExclusive) || time.Since(start) != 0 || len(h.transitions) != n {
							t.Fatalf("%s waited or ran despite an active writer: %v", action, err)
						}
					}
					return
				}

				cmd := command{action: "verify", id: before.ID, expected: demoNode}
				if scenario == "status" {
					cmd = command{action: "status"}
				}
				if scenario == "expired" {
					h.at.Uptime += window
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan struct{})
				var got transaction
				var cause error
				go func() {
					defer close(done)
					got, cause = winAction(ctx, h, h.vault, cmd)
				}()
				synctest.Wait()
				select {
				case <-done:
					t.Fatalf("command did not wait for the writer: %v", cause)
				default:
				}
				switch scenario {
				case "cancel":
					cancel()
				case "busy":
					// Keep the writer active through the entire wait budget.
				default:
					time.Sleep(125 * time.Millisecond)
					if scenario == "stale" || scenario == "status" {
						// Another operator verified this transaction while we waited.
						before.Phase, before.Candidate = verified, h.live.Node
						if err := h.vault.save(winRecord{before, h.kitSum}); err != nil {
							t.Fatal(err)
						}
					}
					release()
				}
				<-done
				elapsed := time.Since(start)
				if scenario != "expired" && len(h.transitions) != n {
					t.Fatal("unexpected service change")
				}
				record, err := h.vault.load()
				if err != nil || record.Trial.Start != before.Start || record.Trial.ID != before.ID {
					t.Fatal("waiting changed the transaction or the deadline", err)
				}
				switch scenario {
				case "cancel":
					if !errors.Is(cause, context.Canceled) || elapsed != 0 || record.Trial != before {
						t.Fatal("cancellation was not immediate", elapsed, cause)
					}
				case "busy":
					if !errors.Is(cause, errExclusive) || elapsed != 2*time.Second || record.Trial != before {
						t.Fatal("unexpected lock budget or journal write", elapsed, cause)
					}
				case "expired":
					if !errors.Is(cause, errExpired) || got.Phase != restored || record.Trial != got {
						t.Fatal("expired trial escaped recovery", cause)
					}
					h.checkOriginal(t)
				case "stale":
					if !errors.Is(cause, errState) || record.Trial != before || got != before {
						t.Fatal("stale verification ran after a new decision", cause)
					}
				default:
					if cause != nil || got.Phase != verified || got.Candidate != h.live.Node || record.Trial != got || elapsed >= 2*time.Second {
						t.Fatal("did not read and verify the current transaction", cause)
					}
				}
			})
		})
	}
}
