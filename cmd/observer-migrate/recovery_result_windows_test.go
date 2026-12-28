package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The original process can already be running when its first identity
// check fails. Only a later guard sweep can finish that recovery.
type slowOriginal struct {
	*mockWindows
	next error
}

func TestWinOriginalReadiness(t *testing.T) {
	for _, kind := range []string{"startup", "local-api", "pending-login", "pending-then-local", "changed", "wrong-identity", "trial", "cancel", "caller-deadline", "late-success", "ready"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := syntheticWindows(t, true)
				u := h.u
				u.full = kind == "trial"
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				if kind == "caller-deadline" {
					shorter, cancel := context.WithTimeout(ctx, time.Second)
					defer cancel()
					ctx = shorter
				}
				start := time.Now()
				n := 0
				probe := func(ctx context.Context) (identity, string, error) {
					n++
					switch kind {
					case "pending-login":
						return identity{}, "", errPending
					case "pending-then-local":
						if n == 1 {
							return identity{}, "", errPending
						}
						return identity{}, "", errLocal
					case "local-api":
						return identity{}, "", errLocal
					case "wrong-identity":
						return identity{}, "", errIdentity
					case "cancel":
						stop()
					case "late-success":
						<-ctx.Done()
						return h.base.Identity, h.base.Version, nil
					case "ready":
						if n > 1 {
							return h.base.Identity, h.base.Version, nil
						}
					}
					return identity{}, "", errStarting
				}
				sample := func(ctx context.Context) (winUnit, error) {
					if kind == "changed" {
						return winUnit{}, nil
					}
					return u, ctx.Err()
				}
				id, v, err := pollWindowsIdentity(ctx, u, winObservation{preserve: true}, probe, sample)
				elapsed := time.Since(start)
				if kind == "ready" {
					if err != nil || id != h.base.Identity || v != h.base.Version || elapsed != 300*time.Millisecond {
						t.Fatal("lost verified result", err, elapsed)
					}
					return
				}
				if id != (identity{}) || v != "" || err == nil {
					t.Fatal("unverified observation returned data")
				}
				if (err == errWinOriginalTimeout) != (kind == "startup" || kind == "local-api") {
					t.Fatal("unsafe readiness classification", err)
				}
				want := 12 * time.Second
				switch kind {
				case "changed":
					want = 300 * time.Millisecond
					if err != errNative {
						t.Fatal("changed service was retried")
					}
				case "wrong-identity", "cancel":
					want = 0
				case "caller-deadline":
					want = time.Second
				}
				if elapsed != want {
					t.Fatalf("readiness check took %v, want %v", elapsed, want)
				}
			})
		})
	}
}

func (h *slowOriginal) observe(ctx context.Context, u winUnit, options winObservation) (identity, string, error) {
	if h.next != nil && !u.full && u.running {
		err := h.next
		h.next = nil
		return identity{}, "", err
	}
	return h.mockWindows.observe(ctx, u, options)
}

func TestWinRecoveryProgress(t *testing.T) {
	h := &slowOriginal{mockWindows: syntheticWindows(t, true)}
	h.sameDevice()
	h.must(t, "begin", awaitingIdentity)
	tx := h.must(t, "verify", verified)
	cmd := command{action: "rollback", id: tx.ID}
	h.next = errIdentity
	pending, err := winAction(t.Context(), h, h.vault, cmd)
	if !errors.Is(err, errRestore) || pending.Phase != recovering || pending.Attempts != 1 || !h.u.running || h.u.full {
		t.Fatal("did not reproduce a pending recovery of a running original", err)
	}
	before, n := h.u, len(h.transitions)
	var out bytes.Buffer
	if !errors.Is(winReport(&out, cmd, pending, err), errRestore) ||
		!strings.Contains(out.String(), "windows status") || !strings.Contains(out.String(), "1 of 3") ||
		strings.Contains(out.String(), "stable identity verified") {
		t.Error("pending result does not distinguish a running recovery from a final failure")
	}
	got := h.must(t, "watch", restored)
	if got.Attempts != 1 || h.u != before || len(h.transitions) != n || h.restored != 0 {
		t.Fatal("guard replayed the original service switch or replaced the store")
	}
	out.Reset()
	if winReport(&out, command{action: "status"}, got, nil) != nil ||
		!strings.Contains(out.String(), "1 failed") || !strings.Contains(out.String(), "stable identity verified") {
		t.Error("final report hid the unsuccessful first check")
	}
}

func TestWinRecoveryFollow(t *testing.T) {
	for _, kind := range []string{"restored", "busy", "second-failure", "rescue", "deadline", "cancel", "late", "missing", "different-id", "changed-backup", "changed-start", "phase", "reset", "bad-count", "unreadable", "write-error", "identity", "login", "other-action"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := &slowOriginal{mockWindows: syntheticWindows(t, true)}
				h.sameDevice()
				h.must(t, "begin", awaitingIdentity)
				tx := h.must(t, "verify", verified)
				cmd := command{action: "rollback", id: tx.ID}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				h.next = errWinOriginalTimeout
				if kind == "identity" {
					h.next = errIdentity
				}
				if kind == "login" {
					h.next = errPending
				}
				if kind == "other-action" {
					cmd.action = "verify"
				}
				start := time.Now()
				reads, writes := 0, 0
				var original winUnit
				n := len(h.transitions)
				operate := func(ctx context.Context, action command) (transaction, error) {
					if writes == 0 {
						if action != cmd {
							t.Fatal("unexpected operator command")
						}
						writes++
						// Simulate the same pending result under a different CLI action.
						x, err := winAction(ctx, h, h.vault, command{action: "rollback", id: tx.ID})
						if x.Phase != recovering || x.Attempts != 1 || !errors.Is(err, errRestore) || !h.u.running || h.u.full {
							t.Fatal("first observation did not leave a pending original", err)
						}
						original = h.u
						if kind == "write-error" {
							return x, errors.Join(err, errPrivate)
						}
						return x, err
					}
					if action != (command{action: "status"}) {
						t.Fatal("operator replayed a mutation")
					}
					reads++
					if kind == "busy" && reads <= 3 {
						return transaction{}, errExclusive
					}
					if kind == "unreadable" {
						return transaction{}, errInvalid
					}
					if kind == "cancel" {
						cancel()
					}
					if kind == "late" {
						<-ctx.Done()
						tx.Phase, tx.Attempts = restored, 1
						return tx, nil
					}
					// Independent five-second guard sweep. The operator is not
					// holding the original command lock during this interval.
					if reads%5 == 0 && kind != "deadline" {
						if kind == "rescue" || kind == "second-failure" && reads == 5 {
							h.next = errWinOriginalTimeout
						}
						g, err := winAction(ctx, h, h.vault, command{action: "watch"})
						if err != nil && !errors.Is(err, errRestore) || g.ID != tx.ID {
							t.Fatal("guard could not advance the same transaction", err)
						}
					}
					x, err := winAction(ctx, h, h.vault, action)
					switch kind {
					case "missing":
						return transaction{}, nil
					case "different-id":
						x.ID = strings.Repeat("1", 32)
					case "changed-backup":
						x.Before = hash([]byte("new backup"))
					case "changed-start":
						x.Start.UTC++
					case "phase":
						x.Phase = committed
					case "reset":
						x.Attempts = 0
					case "bad-count":
						x.Attempts, x.Phase = maxAttempts, restored
					}
					return x, err
				}
				got, err := winOperator(ctx, cmd, operate)
				if got.ID != cmd.id || got.Start != tx.Start || got.Before != tx.Before ||
					writes != 1 || len(h.transitions) != n+3 || h.restored != 0 || original != h.u {
					t.Fatal("unrelated transaction or repeated service or state change")
				}
				var out bytes.Buffer
				reportErr := winReport(&out, cmd, got, err)
				if (reportErr == nil) != (err == nil) || strings.Contains(out.String(), tx.Original.Identity.Node) ||
					strings.Contains(out.String(), tx.Original.Identity.Addresses) {
					t.Fatal("unsafe recovery result")
				}
				switch kind {
				case "restored", "busy", "second-failure":
					want := 1
					if kind == "second-failure" {
						want = 2
					}
					if err != nil || got.Phase != restored || got.Attempts != want || reads != want*5 {
						t.Fatal("same-run completion not observed", reads, err)
					}
					if !strings.Contains(out.String(), "failed attempt") || !strings.Contains(out.String(), "stable identity verified") {
						t.Fatal("did not report successful recovery and prior failure")
					}
				case "rescue":
					if got.Phase != rescue || got.Attempts != maxAttempts || !errors.Is(err, errRestore) || reads != 10 ||
						!strings.Contains(out.String(), "Recovery stopped") {
						t.Fatal("did not stop at manual recovery", err)
					}
				default:
					if !errors.Is(err, errRestore) || got.Phase != recovering || got.Attempts != 1 {
						t.Fatal("lost initial failure", err)
					}
					want := time.Second
					switch kind {
					case "identity", "login", "write-error", "other-action":
						want = 0
					case "deadline", "late":
						want = 30 * time.Second
						if !strings.Contains(out.String(), "readiness check timed out") {
							t.Fatal("readiness timeout missing from the pending result")
						}
					case "cancel":
						if !errors.Is(err, context.Canceled) {
							t.Fatal("lost cancellation")
						}
					default:
						if !errors.Is(err, errWinResultUnknown) || strings.Contains(out.String(), "phase=") ||
							!strings.Contains(out.String(), "could not be verified") {
							t.Fatal("reported a stale record as current")
						}
					}
					if time.Since(start) != want {
						t.Fatal("unexpected status wait", time.Since(start))
					}
				}
			})
		})
	}
}
