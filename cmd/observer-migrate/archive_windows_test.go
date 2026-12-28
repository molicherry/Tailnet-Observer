//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func storeTestCore(t *testing.T, v winVault, r coreRefresh) {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := protectWin(data, refreshJournal, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = v.publish("core-update-"+hash(sealed)+".committed", sealed, false); err != nil {
		t.Fatal(err)
	}
}

func TestTwoGenerationsOfSealedCoreHistory(t *testing.T) {
	ctx := t.Context()
	l := newRefreshLab(t)
	first, err := l.e.prepare(ctx, l.before)
	if err != nil {
		t.Fatal(err)
	}
	first.Next.Manifest = windowsfull.ManagedQualityFull
	first.Ready = l.u.instance
	second := first
	second.Source = first.record(true, first.Ready)
	second.Old = first.Next
	second.Next = refreshImage{windowsfull.ManagedPathFull, hash([]byte("path kit")), hash([]byte("path daemon"))}
	saved := second.record(true, second.Ready)
	for _, reverse := range []bool{true, false} {
		v := newWinVault(t)
		a, b := first, second
		if reverse {
			a, b = b, a
		}
		storeTestCore(t, v, a)
		storeTestCore(t, v, b)
		receipts, err := v.coreReceipts(ctx)
		if err != nil || len(receipts) != 2 {
			t.Fatal("valid predecessor pair", err)
		}
		if _, err = receipts.consume(first.Old, first.Next, saved); err == nil || len(receipts) != 2 {
			t.Fatal("out-of-order history")
		}
		wrong := saved
		wrong.Trial.Original.Identity.Node = hash([]byte("unrelated identity"))
		if _, err = receipts.consume(second.Old, second.Next, wrong); err == nil || len(receipts) != 2 {
			t.Fatal("swapped node")
		}
		prior, err := receipts.consume(second.Old, second.Next, saved)
		if err != nil || prior != second.Source || len(receipts) != 1 {
			t.Fatal("newest archive", err)
		}
		if _, err = receipts.consume(second.Old, second.Next, saved); err == nil {
			t.Fatal("reused receipt")
		}
		original, err := receipts.consume(first.Old, first.Next, prior)
		if err != nil || original != l.before || len(receipts) != 0 {
			t.Fatal("first archive", err)
		}
	}
	for _, edit := range []string{"duplicate", "unready", "retry", "same", "rollback", "newer"} {
		t.Run(edit, func(t *testing.T) {
			v := newWinVault(t)
			storeTestCore(t, v, first)
			changed := second
			switch edit {
			case "duplicate":
				changed = first
				changed.Next.Kit = hash([]byte("different kit"))
			case "unready":
				changed.Ready = ""
			case "retry":
				changed.Retries = 1
			case "same":
				changed.Old.Manifest = windowsfull.ManagedPathFull
			case "rollback":
				changed.Old.Manifest, changed.Next.Manifest = changed.Next.Manifest, changed.Old.Manifest
			case "newer":
				changed.Next.Manifest = hash([]byte("unknown destination"))
			}
			storeTestCore(t, v, changed)
			if _, err := v.coreReceipts(ctx); err == nil {
				t.Fatal("unusable archive accepted")
			}
		})
	}
}

func TestPreviousPathOperatorIsReadOnly(t *testing.T) {
	for _, kind := range []windowsfull.ManagedKind{windowsfull.ManagedOwner, windowsfull.ManagedClean} {
		t.Run(string(kind), func(t *testing.T) {
			m := labForRelease(t, kind, false, true, false)
			r := m.started(t)
			if r.owned() {
				r.Next.Manifest = windowsfull.ManagedPathFull
				r.OwnerGuard = ""
			} else {
				r.Next.Manifest = windowsfull.CleanPath
			}
			if !r.validGeneration(windowsfull.PathCommitted) || r.validGeneration(windowsfull.QualityCommitted) || r.validUpdate() {
				t.Fatal("generation mismatch")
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
			for _, name := range []string{windowsfull.PathCommitted, windowsfull.QualityCommitted} {
				if err = v.publish(name, sealed, false); err != nil {
					t.Fatal(err)
				}
				got, ok, err := v.readManagedGeneration(name, true)
				if name == windowsfull.PathCommitted {
					if err != nil || !ok || got != r {
						t.Fatal("path receipt", err)
					}
				} else if err == nil {
					t.Fatal("accepted in earlier slot")
				}
				if _, _, err = v.readManaged(name); err == nil {
					t.Fatal("old generation became executable")
				}
			}
			r.OwnerGuard = hash([]byte("unexpected old guard"))
			if r.validGeneration(windowsfull.PathCommitted) {
				t.Fatal("historic record acquired fields from newer release")
			}
		})
	}
}

func TestManagedGuardBindingIsRequiredForOwners(t *testing.T) {
	m := labForRelease(t, windowsfull.ManagedOwner, false, false, true)
	r := m.plan(t)
	ctx := t.Context()
	if !r.validUpdate() || m.engine.checkRegistration(ctx, r, false) != nil {
		t.Fatal("guard not recorded")
	}
	missing := r
	missing.OwnerGuard = ""
	if missing.validUpdate() || m.engine.checkRegistration(ctx, missing, false) == nil {
		t.Fatal("lost guard binding")
	}
	swapped := r
	swapped.OwnerGuard = hash([]byte("other guard"))
	if m.engine.checkRegistration(ctx, swapped, false) == nil {
		t.Fatal("different registered service")
	}
	m.engine.registration = func(context.Context, windowsfull.ManagedKind, refreshImage, bool, string) (string, error) {
		return swapped.OwnerGuard, nil
	}
	if m.engine.checkRegistration(ctx, r, false) == nil {
		t.Fatal("guard changed between checks")
	}
	clean := labForRelease(t, windowsfull.ManagedClean, false, false, true)
	r = clean.plan(t)
	r.OwnerGuard = swapped.OwnerGuard
	if r.validUpdate() || clean.engine.checkRegistration(ctx, r, false) == nil {
		t.Fatal("clean install acquired guard")
	}
}
