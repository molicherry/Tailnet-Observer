//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

func TestSuccessiveRetainedUpdate(t *testing.T) {
	for _, source := range []struct{ name, id string }{
		{"quality", windowsfull.ManagedQualityFull},
		{"path", windowsfull.ManagedPathFull},
		{"25d", release.Managed25dFull},
	} {
		t.Run(source.name, func(t *testing.T) { testRetainedHistory(t, source.id) })
	}
}
func testRetainedHistory(t *testing.T, source string) {
	for _, finish := range []string{"update-confirm", "update-rollback", "step-interrupted", "bad-history"} {
		t.Run(finish, func(t *testing.T) {
			l := newRefreshLab(t)
			l.set[0].Manifest = source
			l.set[1].Manifest, l.e.target = windowsupdate.Full, windowsupdate.Full
			old, next := l.set[0], l.set[1]
			if finish == "bad-history" {
				l.previousErr = errState
				for _, op := range []string{"update-check", "update-start"} {
					if !errors.Is(l.action(t, op), errState) || len(l.transitions) != 0 || l.moves != 0 {
						t.Fatal("previous receipt rejection did not stop before switching")
					}
				}
				l.restoredCore(t)
				return
			}
			if err := l.action(t, "update-check"); err != nil {
				t.Fatal(err)
			}
			if finish == "step-interrupted" {
				l.stopAt = 2
				if l.action(t, "update-start") == nil {
					t.Fatal("interruption ignored")
				}
				l.restoredCore(t)
				return
			}
			if err := l.action(t, "update-start"); err != nil {
				t.Fatal(err)
			}
			l.previousErr = errState // a later archive failure must not block rollback
			if err := l.action(t, finish); err != nil {
				t.Fatal(err)
			}
			if finish == "update-rollback" {
				l.restoredCore(t)
			} else if l.set != (refreshSet{next, {}, old}) {
				t.Fatal("lost immediate predecessor")
			}
		})
	}
}

func TestSuccessiveManagedUpdate(t *testing.T) {
	t.Run("quality", func(t *testing.T) { testManagedHistory(t, windowsfull.ManagedQualityFull, windowsfull.CleanQuality) })
	t.Run("path", func(t *testing.T) { testManagedHistory(t, windowsfull.ManagedPathFull, windowsfull.CleanPath) })
	t.Run("25d", func(t *testing.T) { testManagedHistory(t, release.Managed25dFull, windowsfull.Clean25d) })
}
func testManagedHistory(t *testing.T, full, clean string) {
	for _, kind := range []windowsfull.ManagedKind{windowsfull.ManagedClean, windowsfull.ManagedOwner} {
		for _, finish := range []string{"confirm", "rollback", "bad-history"} {
			t.Run(string(kind)+"/"+finish, func(t *testing.T) {
				ctx := t.Context()
				source := full
				if kind == windowsfull.ManagedClean {
					source = clean
				}
				m := managedGeneration(t, kind, source)
				if finish == "bad-history" {
					m.previousErr = errState
					if _, err := m.engine.prepareManaged(ctx, m.kind, m.id); !errors.Is(err, errState) || len(m.transitions) != 0 || m.moves != 0 {
						t.Fatal("invalid previous update must fail before stopping", err)
					}
					m.done(t, false)
					return
				}
				r := m.started(t)
				if finish == "confirm" {
					if err := m.engine.keep(ctx, r); err != nil {
						t.Fatal(err)
					}
					if err := m.engine.current(ctx, kind); err != nil {
						t.Fatal(err)
					}
				} else {
					m.previousErr = errState
					if err := m.engine.restoreManaged(ctx, r, true); err != nil {
						t.Fatal(err)
					}
				}
				m.done(t, finish == "confirm")
			})
		}
	}
}

func verifySingleCoreReceipt(ctx context.Context, v winVault, old, next refreshImage, saved winRecord) error {
	receipts, err := v.coreReceipts(ctx)
	if err != nil {
		return err
	}
	if _, err = receipts.consume(old, next, saved); err != nil || len(receipts) != 0 {
		return errState
	}
	return nil
}

func TestHistoricalCoreReceiptIsNotAnUpgradeTarget(t *testing.T) {
	ctx := t.Context()
	l := newRefreshLab(t)
	r, err := l.e.prepare(ctx, l.before)
	if err != nil {
		t.Fatal(err)
	}
	r.Next.Manifest = windowsfull.ManagedQualityFull
	r.Ready = l.u.instance
	if !r.validPair(windowsfull.ManagedQualityFull) || r.valid(windowsfull.ManagedQualityFull) {
		t.Fatal("previous release allowed as a live destination")
	}
	previous := r.record(true, r.Ready)
	check := func() error { return verifySingleCoreReceipt(ctx, l.vault, r.Old, r.Next, previous) }
	if check() == nil {
		t.Fatal("accepted missing history")
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := protectWin(data, refreshJournal, true)
	if err != nil {
		t.Fatal(err)
	}
	name := "core-update-" + hash(envelope) + ".committed"
	if err = l.vault.publish(name, envelope, false); err != nil {
		t.Fatal(err)
	}
	if err = check(); err != nil {
		t.Fatal("rejects previous release", err)
	}
	for i := 0; i < 3; i++ {
		old, next, saved := r.Old, r.Next, previous
		switch i {
		case 0:
			old.Kit = hash([]byte("different predecessor"))
		case 1:
			next.Daemon = hash([]byte("different daemon"))
		case 2:
			saved.Kit = hash([]byte("different handoff"))
		}
		if verifySingleCoreReceipt(ctx, l.vault, old, next, saved) == nil {
			t.Fatal("mismatched transition", i)
		}
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, err = l.vault.coreReceipts(cancelled); err == nil {
		t.Fatal("ignored cancellation")
	}
	other := "core-update-" + hash([]byte("other")) + ".committed"
	if err = l.vault.publish(other, envelope, false); err != nil {
		t.Fatal(err)
	}
	if check() == nil {
		t.Fatal("ambiguous archive")
	}
	if err = os.Remove(filepath.Join(l.vault.dir, name)); err != nil {
		t.Fatal(err)
	}
	if check() == nil {
		t.Fatal("wrong archive digest")
	}
}

func TestHistoricalManagedRecordsAreReadOnly(t *testing.T) {
	for _, kind := range []windowsfull.ManagedKind{windowsfull.ManagedOwner, windowsfull.ManagedClean} {
		t.Run(string(kind), func(t *testing.T) {
			m := newManagedLab(t, kind, false)
			r := m.started(t)
			if r.validGeneration(windowsfull.QualityCommitted) {
				t.Fatal("current update misidentified as historic")
			}
			if r.owned() {
				r.OwnerGuard = ""
				r.Next.Manifest = windowsfull.ManagedQualityFull
			} else {
				r.Next.Manifest = windowsfull.CleanQuality
			}
			if !r.validGeneration(windowsfull.QualityCommitted) || r.validUpdate() {
				t.Fatal("historical record opened as a live transaction")
			}
			v := newWinVault(t)
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			sealed, err := protectWin(data, managedJournal, true)
			if err != nil {
				t.Fatal(err)
			}
			if err = v.publish(windowsfull.QualityCommitted, sealed, false); err != nil {
				t.Fatal(err)
			}
			got, ok, err := v.readManagedGeneration(windowsfull.QualityCommitted, true)
			if err != nil || !ok || got != r {
				t.Fatal("cannot verify previous update", err)
			}
			if _, _, err = v.readManaged(windowsfull.QualityCommitted); err == nil {
				t.Fatal("reopened previous release")
			}
			if _, _, err = v.readManagedGeneration(managedJournal, true); err == nil {
				t.Fatal("pending transaction was treated as a receipt")
			}
		})
	}
}
