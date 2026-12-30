//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

// Use the real readiness loop at the service boundary. A warm observation
// never earns extra time, even if it happens to see the same service PID.
type updateReadinessHost struct {
	*mockWindows
	t       *testing.T
	starts  int
	fresh   bool
	delays  []time.Duration
	failure error
}

func (h *updateReadinessHost) change(ctx context.Context, from winUnit, op winChange, auto bool) (winUnit, error) {
	u, err := h.mockWindows.change(ctx, from, op, auto)
	if err == nil && op == restartCommittedCore {
		h.starts++
		h.fresh = true
	}
	return u, err
}

func (h *updateReadinessHost) observe(ctx context.Context, u winUnit, opts winObservation) (identity, string, error) {
	if !h.fresh {
		if opts.startup != nil {
			h.t.Fatal("extended an existing service's check")
		}
		return h.mockWindows.observe(ctx, u, opts)
	}
	h.fresh = false
	if !opts.preserve || opts.startup == nil || *opts.startup != h.live || h.starts > len(h.delays) {
		h.t.Fatal("missing or unexpected startup identity")
	}
	start := time.Now()
	return pollWindowsIdentity(ctx, u, opts, func(c context.Context) (identity, string, error) {
		if h.starts == 1 && h.failure != nil {
			return identity{}, "", h.failure
		}
		if time.Since(start) < h.delays[h.starts-1] {
			return identity{}, "", errStarting
		}
		return h.mockWindows.observe(c, u, opts)
	}, h.unit)
}

func TestUpdateReadinessAcrossInstallations(t *testing.T) {
	for _, kind := range []windowsfull.ManagedKind{"", windowsfull.ManagedOwner, windowsfull.ManagedClean} {
		for _, tc := range []struct {
			name          string
			delay         time.Duration
			failure, want error
			elapsed       time.Duration
		}{
			{"slow-new", 48 * time.Second, nil, nil, 48 * time.Second},
			{"startup-and-slow-rollback", 61 * time.Second, nil, errWinFullStarting, 108 * time.Second},
			{"silent-and-slow-rollback", 0, errLocal, errWinFullSilent, 60 * time.Second},
			{"login", 0, errPending, errPending, 48 * time.Second},
			{"identity", 0, errWinStartupConflict, errWinStartupConflict, 48 * time.Second},
		} {
			name := string(kind)
			if name == "" {
				name = "retained"
			}
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				var l *refreshLab
				var m *managedLab
				if kind == "" {
					l = newRefreshLab(t)
				} else {
					m = newManagedLab(t, kind, false)
					l = m.refreshLab
				}
				// The original migration window has long since expired.
				l.at.UTC += 86400
				l.at.Uptime += 24 * time.Hour
				synctest.Test(t, func(t *testing.T) {
					h := &updateReadinessHost{mockWindows: l.mockWindows, t: t, delays: []time.Duration{tc.delay, 48 * time.Second}, failure: tc.failure}
					l.e.m.host = h
					start := time.Now()
					var err error
					if m == nil {
						err = l.action(t, "update-start")
					} else {
						err = m.engine.beginManaged(t.Context(), m.plan(t))
					}
					if !errors.Is(err, tc.want) || time.Since(start) != tc.elapsed || h.fresh {
						t.Fatalf("elapsed=%v starts=%d err=%v", time.Since(start), h.starts, err)
					}
					if tc.want != nil {
						if h.starts != 2 || errors.Is(err, errRestore) {
							t.Fatalf("old service was not verified on first restoration: %v", err)
						}
						if m == nil {
							l.restoredCore(t)
						} else {
							m.done(t, false)
						}
						return
					}
					if h.starts != 1 {
						t.Fatal("unexpected restart")
					}
					if m == nil {
						if err := l.action(t, "update-confirm"); err != nil {
							t.Fatal(err)
						}
					} else {
						r, ok, err := m.engine.private.managedPending()
						if err != nil || !ok || m.engine.keep(t.Context(), r) != nil {
							t.Fatal("confirmation failed")
						}
						m.done(t, true)
					}
				})
			})
		}
	}
}

func TestUpdateReadinessDeadlineAndRetry(t *testing.T) {
	for _, clock := range []string{"UTC", "uptime", "expired", "reboot", "caller"} {
		t.Run(clock, func(t *testing.T) {
			l := newRefreshLab(t)
			r := coreRefresh{Start: l.at}
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				const remaining = 5 * time.Second
				wantWait, wantErr := remaining, errExpired
				switch clock {
				case "UTC":
					l.at.UTC += int64((window - remaining) / time.Second)
				case "uptime":
					l.at.Uptime += window - remaining
				case "expired":
					l.at.Uptime += window
					wantWait = 0
				case "reboot":
					l.at.Boot = hash([]byte("another boot"))
					wantWait = 0
				case "caller":
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, remaining)
					defer stop()
					wantErr = context.DeadlineExceeded
				}
				start := time.Now()
				err := l.e.afterRestart(ctx, r, true, l.live, func(c context.Context, expected *identity) error {
					if wantWait == 0 || expected == nil || *expected != l.live {
						t.Fatal("invalid readiness check")
					}
					<-c.Done()
					return c.Err()
				})
				if !errors.Is(err, wantErr) || time.Since(start) != wantWait {
					t.Fatalf("elapsed=%s error=%v", time.Since(start), err)
				}
				// The independent rescue command must still be able to restore.
				for attempt := 1; attempt <= maxAttempts; attempt++ {
					r.Retries = attempt
					if err := l.e.afterRestart(t.Context(), r, false, l.live, func(c context.Context, expected *identity) error {
						if (expected != nil) != (attempt == 1) {
							t.Fatal("reused an extended restoration window")
						}
						return c.Err()
					}); err != nil {
						t.Fatal(err)
					}
				}
			})
		})
	}
}

// The watchdog can briefly own the writer lock after a rollback. Allow
// the read-only check to wait, never the switch, confirmation or rollback.
func TestUpdateRecheckDuringRecoverySweep(t *testing.T) {
	for _, scenario := range []string{"released", "busy", "deadline"} {
		t.Run(scenario, func(t *testing.T) {
			v := newWinVault(t)
			synctest.Test(t, func(t *testing.T) {
				holder, err := v.lock(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if holder != nil {
						if err := holder.Close(); err != nil {
							t.Error(err)
						}
					}
				}()
				start := time.Now()
				for _, action := range []string{"update-start", "update-confirm", "update-rollback", "watch", "guard-stop"} {
					if other, err := v.commandLock(t.Context(), action); other != nil || !errors.Is(err, errExclusive) || time.Since(start) != 0 {
						t.Fatal("writer waited for a busy lock", action, err)
					}
				}
				ctx := t.Context()
				want, elapsed := errExclusive, 2*time.Second
				switch scenario {
				case "released":
					want, elapsed = nil, 100*time.Millisecond
					time.AfterFunc(75*time.Millisecond, func() {
						if err := holder.Close(); err != nil {
							t.Error(err)
						}
						holder = nil
					})
				case "deadline":
					want, elapsed = context.DeadlineExceeded, 75*time.Millisecond
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, elapsed)
					defer cancel()
				}
				f, err := v.commandLock(ctx, "update-check")
				synctest.Wait()
				if f != nil {
					if e := f.Close(); e != nil {
						t.Error(e)
					}
				}
				if !errors.Is(err, want) || (f != nil) != (want == nil) || time.Since(start) != elapsed {
					t.Fatalf("unexpected recheck after %v: %v", time.Since(start), err)
				}
			})
		})
	}
}

// A retained 25d-generation image, two closed attempts and an intact
// incoming image must remain eligible. A live pending update must not.
func TestRetainedUpdateAfterTwoClosedAttempts(t *testing.T) {
	l := newRefreshLab(t)
	l.set[liveImage].Manifest = release.Managed25dFull
	l.set[stagedImage].Manifest, l.e.target = windowsupdate.Full, windowsupdate.Full
	original := l.set
	archives := func() map[string]string {
		files, err := filepath.Glob(filepath.Join(l.vault.dir, "core-update-*.reverted"))
		if err != nil {
			t.Fatal(err)
		}
		found := make(map[string]string)
		for _, name := range files {
			raw, err := os.ReadFile(name)
			if err != nil || len(raw) == 0 {
				t.Fatal("missing archive")
			}
			found[name] = hash(raw)
			clear(raw)
		}
		return found
	}
	for range 2 {
		l.at.UTC += 120
		l.at.Uptime += 2 * time.Minute
		l.trap = func(op winChange) error {
			l.pending = op == restartCommittedCore && l.set[liveImage] == original[stagedImage]
			return nil
		}
		if err := l.action(t, "update-start"); !errors.Is(err, errPending) || errors.Is(err, errRestore) {
			t.Fatalf("first trial result: %v", err)
		}
		l.restoredCore(t)
		if l.set != original {
			t.Fatal("changed staged kit after rollback")
		}
		n := len(l.transitions)
		if err := l.action(t, "update-check"); err != nil || n != len(l.transitions) {
			t.Fatal("re-attestation disturbed service", err)
		}
	}
	closed := archives()
	if len(closed) != 2 {
		t.Fatal("previous records not retained")
	}
	l.trap = nil
	synctest.Test(t, func(t *testing.T) {
		h := &updateReadinessHost{mockWindows: l.mockWindows, t: t, delays: []time.Duration{48 * time.Second}}
		l.e.m.host = h
		start := time.Now()
		if err := l.action(t, "update-start"); err != nil || time.Since(start) != 48*time.Second {
			t.Fatalf("new trial: %v", err)
		}
		n := len(l.transitions)
		for _, action := range []string{"update-check", "update-start"} {
			if err := l.action(t, action); !errors.Is(err, errState) || len(l.transitions) != n {
				t.Fatal("pending trial treated as closed")
			}
		}
		if err := l.action(t, "update-confirm"); err != nil || l.set[liveImage] != original[stagedImage] ||
			l.set[priorImage] != original[liveImage] || h.starts != 1 {
			t.Fatal("confirmation failed", err)
		}
	})
	after := archives()
	if len(after) != len(closed) {
		t.Fatal("rollback count changed")
	}
	for name, sum := range closed {
		if after[name] != sum {
			t.Fatal("prior archive changed")
		}
	}
}
