//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestManagedWriterExcludesGuardAndCompetingSetup(t *testing.T) {
	// Keep the real Windows handles. Only the retry clock is synthetic.
	synctest.Test(t, exerciseManagedWriter)
}

func exerciseManagedWriter(t *testing.T) {
	d := newWinVault(t)
	base := filepath.Dir(d.dir)
	h := nativeWindows{paths: windowsfull.TrialPaths{Private: d.dir, FullDir: filepath.Join(base, "Full")}, vault: d}
	ctx := t.Context()
	held, release := make(chan struct{}), make(chan struct{})
	admit := make(chan error, 1)
	go func() {
		admit <- h.managedLock(ctx, "managed-check", func(v winVault) error {
			close(held)
			<-release
			return nil
		})
	}()
	select {
	case <-held:
	case err := <-admit:
		t.Fatal("opening vault", err)
	case <-time.After(5 * time.Second):
		t.Fatal("lock timeout")
	}
	// Model a deadline during the wait and an owner that stays busy for
	// the entire retry budget. A deadline simultaneous with an ACL read
	// can legitimately prevent that read. Exercise that case separately.
	for _, budget := range []time.Duration{250 * time.Millisecond, 3 * time.Second} {
		start := time.Now()
		short, stop := context.WithTimeout(ctx, budget)
		// The command deadline also covers preflight, before the 50 ms
		// retry clock starts. Keep the two timers strictly ordered.
		const preflight = time.Millisecond
		time.Sleep(preflight)
		var wg sync.WaitGroup
		for _, op := range []string{"watch", "managed-check", "managed-start", "managed-confirm", "managed-rollback"} {
			wg.Go(func() {
				err := h.managedLock(short, op, func(winVault) error { t.Error("entered concurrently", op); return nil })
				want, delay := errExclusive, 2*time.Second+preflight
				if op == "watch" {
					delay = preflight
				} else if budget < delay {
					want, delay = context.DeadlineExceeded, budget
				}
				if !errors.Is(err, want) || time.Since(start) != delay {
					t.Errorf("%s with budget %v returned %v after %v, want %v after %v", op, budget, err, time.Since(start), want, delay)
				}
			})
		}
		wg.Wait()
		stop()
	}
	expired, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	<-expired.Done()
	if !errors.Is(expired.Err(), context.DeadlineExceeded) {
		t.Fatal("missing storage deadline")
	}
	if err := h.managedLock(expired, "managed-rollback", func(winVault) error {
		t.Fatal("unverified storage admitted a writer")
		return nil
	}); !errors.Is(err, errPrivate) {
		t.Fatal("interrupted ACL verification did not fail closed", err)
	}
	close(release)
	if err := <-admit; err != nil {
		t.Fatal(err)
	}
	idle := false
	if err := h.managedSweep(ctx, false, func() error { idle = true; return nil }); err != nil || !idle {
		t.Fatal("did not retire idle guard", err)
	}
	if entries, err := os.ReadDir(d.dir); err != nil || len(entries) != 0 {
		t.Fatal("original vault touched", err)
	}
}

func TestManagedCommitRequiresLiveProof(t *testing.T) {
	for _, k := range []windowsfull.ManagedKind{windowsfull.ManagedOwner, windowsfull.ManagedClean} {
		for _, what := range []string{"policy", "address", "identity", "missing-guard", "registration", "archive", "failed-readback", "other-trial", "unattended", "record"} {
			t.Run(string(k)+"/"+what, func(t *testing.T) {
				ctx := t.Context()
				m := newManagedLab(t, k, false)
				r := m.started(t)
				if m.engine.current(ctx, k) == nil {
					t.Fatal("pending update considered complete")
				}
				switch what {
				case "policy":
					m.live.Policy.DNS = !m.live.Policy.DNS
				case "address":
					m.live.Addresses = hash([]byte("changed"))
				case "identity":
					m.live.Device = hash([]byte("changed"))
				case "missing-guard":
					m.offline = true
				case "registration":
					m.engine.registration = func(context.Context, windowsfull.ManagedKind, refreshImage, bool, string) (string, error) {
						return "", errRegistration
					}
				case "archive":
					m.set[priorImage] = refreshImage{}
				case "failed-readback":
					if err := os.Remove(filepath.Join(m.engine.private.dir, r.backupName(true))); err != nil {
						t.Fatal(err)
					}
				case "other-trial":
					r.ID = hash([]byte("different attempt"))[:32]
				case "unattended":
					m.live.Policy.Unattended = false
				case "record":
					if err := os.WriteFile(filepath.Join(m.engine.private.dir, managedJournal), []byte("damaged synthetic record"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if m.engine.keep(ctx, r) == nil {
					t.Fatal("unsafe commit")
				}
				if _, err := os.Stat(filepath.Join(m.engine.private.dir, windowsfull.MaintenanceCommitted)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("commit marker was published", err)
				}
			})
		}
	}
}

func TestManagedRollbackTracksCurrentState(t *testing.T) {
	for _, k := range []windowsfull.ManagedKind{windowsfull.ManagedOwner, windowsfull.ManagedClean} {
		m := newManagedLab(t, k, false)
		r := m.started(t)
		current := syntheticProfile + `"value":"written-during-trial"}`
		if k == windowsfull.ManagedOwner {
			m.writeSlot(t, r.record(true, r.Ready).Trial, 1, current)
		}
		m.raw = []byte(current)
		if err := m.engine.restoreManaged(t.Context(), r, false); err != nil {
			t.Fatal(err)
		}
		m.done(t, false)
		if string(m.raw) != current {
			t.Fatal("replayed old profile")
		}
	}
}

func TestManagedBoundedAttempts(t *testing.T) {
	ctx := t.Context()
	m := newManagedLab(t, windowsfull.ManagedOwner, false)
	r := m.started(t)
	m.set[priorImage] = refreshImage{}
	for i := 0; i < maxAttempts; i++ {
		if err := m.engine.restoreManaged(ctx, r, false); !errors.Is(err, errRestore) {
			t.Fatal(err)
		}
		saved, ok, err := m.engine.private.managedPending()
		if err != nil || !ok || saved.Retries != i+1 {
			t.Fatal("lost attempt", err)
		}
		r = saved
	}
	m.set[priorImage] = m.old
	if m.engine.restoreManaged(ctx, r, false) == nil || m.set[0] != m.next {
		t.Fatal("ignored bound")
	}
	if err := m.engine.restoreManaged(ctx, r, true); err != nil {
		t.Fatal(err)
	}
	m.done(t, false)
}
