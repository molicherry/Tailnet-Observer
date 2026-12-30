package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func testWizard(t *testing.T, h *mockWindows, choices ...bool) winWizard {
	t.Helper()
	return winWizard{
		run: func(ctx context.Context, c command) (transaction, error) {
			if c.action != "status" && c.prior == nil {
				t.Fatal("unguarded wizard action")
			}
			return winAction(ctx, h, h.vault, c)
		},
		prepare: func(ctx context.Context, _ transaction) error { return h.guard(ctx) },
		node: func(context.Context, transaction) (string, error) {
			return "original-client", nil
		},
		ask: func(msg string) (bool, error) {
			t.Helper()
			if len(choices) == 0 || msg == "" {
				t.Fatal("unplanned prompt")
			}
			result := choices[0]
			choices = choices[1:]
			return result, nil
		},
	}
}

func TestWinWizard(t *testing.T) {
	for _, tc := range []struct {
		name    string
		choices []bool
		phase   string
	}{
		{"decline deployment", []bool{false}, ""},
		{"decline after preflight", []bool{true, false}, ""},
		{"wrong peer", []bool{true, true, false}, restored},
		{"business declined", []bool{true, true, true, false}, restored},
		{"keep", []bool{true, true, true, true}, committed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := syntheticWindows(t, true)
			h.sameDevice()
			h.base.Version = "1.106.6"
			tx, err := testWizard(t, h, tc.choices...).open(t.Context())
			if err != nil || tx.Phase != tc.phase || (tc.phase == "") != (len(h.transitions) == 0) {
				t.Fatalf("unexpected %s / %v", tx.Phase, err)
			}
			if (wizardResult(tx, err) == "") != (tc.phase == "") || wizardResult(tx, errWinGuard) == "" {
				t.Fatal("only a cancelled installation before switching can skip the result dialog")
			}
			if tc.phase == committed {
				if !h.u.full || !h.u.running || !h.u.automatic {
					t.Fatal("not committed")
				}
				if got, err := testWizard(t, h, false).open(t.Context()); err != nil || got != tx {
					t.Fatal("reopen changed installed core")
				}
				if got, err := testWizard(t, h, true).open(t.Context()); err != nil || got.Phase != restored || got.ID != tx.ID {
					t.Fatal("cannot roll back confirmed install")
				}
			}
			h.checkOriginal(t)
		})
	}
}

func TestWinWizardResumesOnlyItsTrial(t *testing.T) {
	for _, phase := range []string{awaitingIdentity, verified} {
		h := syntheticWindows(t, false)
		h.sameDevice()
		prior := h.must(t, "begin", awaitingIdentity)
		choices := []bool{true, true}
		if phase == verified {
			prior = h.must(t, "verify", verified)
			choices = choices[1:]
		}
		tx, err := testWizard(t, h, choices...).open(t.Context())
		if err != nil || tx.ID != prior.ID || tx.Start != prior.Start || tx.Phase != committed || h.u.automatic {
			t.Fatal("wrong resumed decision", phase, err)
		}
		h.must(t, "rollback", restored)
	}
	h := syntheticWindows(t, true)
	h.must(t, "begin", waiting)
	if _, err := testWizard(t, h).open(t.Context()); !errors.Is(err, errState) {
		t.Fatal("used the separate login mode")
	}
	h.must(t, "rollback", restored)
}

func TestWinWizardFailsClosed(t *testing.T) {
	t.Run("guard offline", func(t *testing.T) {
		h := syntheticWindows(t, true)
		h.sameDevice()
		h.offline = true
		if _, err := testWizard(t, h, true).open(t.Context()); !errors.Is(err, errWinGuard) || len(h.transitions) != 0 {
			t.Fatal("started without guard")
		}
	})
	t.Run("stale prompt", func(t *testing.T) {
		h := syntheticWindows(t, true)
		h.sameDevice()
		prior := h.must(t, "begin", awaitingIdentity)
		w := testWizard(t, h)
		w.ask = func(string) (bool, error) {
			// The independent operator has already restored the original service.
			h.must(t, "rollback", restored)
			return false, nil
		}
		current, err := w.open(t.Context())
		if !errors.Is(err, errState) || current.ID != prior.ID || current.Phase != restored {
			t.Fatal("stale response accepted", err)
		}
		h.checkOriginal(t)
	})
	t.Run("no identity", func(t *testing.T) {
		h := syntheticWindows(t, true)
		h.sameDevice()
		h.must(t, "begin", awaitingIdentity)
		w := testWizard(t, h)
		w.node = func(context.Context, transaction) (string, error) { return "foreign", nil }
		if tx, err := w.open(t.Context()); !errors.Is(err, errWizardRestored) || tx.Phase != restored || !strings.Contains(wizardResult(tx, err), "已恢复原版") {
			t.Fatal("wrong identity retained", err)
		}
	})
	t.Run("prompt expired", func(t *testing.T) {
		h := syntheticWindows(t, true)
		h.sameDevice()
		h.must(t, "begin", awaitingIdentity)
		h.must(t, "verify", verified)
		w := testWizard(t, h)
		w.ask = func(string) (bool, error) {
			h.at.UTC += int64(window / time.Second)
			h.at.Uptime += window
			return true, nil
		}
		if _, err := w.open(t.Context()); !errors.Is(err, errExpired) {
			t.Fatal("late confirmation", err)
		}
		h.checkOriginal(t)
	})
	if strings.Contains(wizardResult(transaction{Phase: committed}, errors.New("private")), "private") {
		t.Fatal("diagnostics exposed a raw error")
	}
}

func TestWinWizardRestoreOnly(t *testing.T) {
	for _, phase := range []string{"", awaitingIdentity, verified, committed, restored} {
		t.Run("from-"+phase, func(t *testing.T) {
			h := syntheticWindows(t, true)
			h.sameDevice()
			var tx transaction
			if phase != "" {
				tx = h.must(t, "begin", awaitingIdentity)
			}
			if phase == verified || phase == committed {
				tx = h.must(t, "verify", verified)
			}
			if phase == committed {
				tx = h.must(t, "confirm", committed)
			}
			if phase == restored {
				tx = h.must(t, "rollback", restored)
			}
			before := len(h.transitions)
			w := testWizard(t, h, false)
			w.restoreOnly = true
			w.prepare = nil
			w.node = nil
			if next, err := w.open(t.Context()); !errors.Is(err, errKit) || next != tx || len(h.transitions) != before {
				t.Fatal("unexpected change", err)
			}
			if phase != "" && phase != restored {
				w.ask = func(string) (bool, error) { return true, nil }
				if next, err := w.open(t.Context()); err != nil || next.Phase != restored || next.ID != tx.ID {
					t.Fatal("rollback failed", err)
				}
			}
			h.checkOriginal(t)
		})
	}
}
