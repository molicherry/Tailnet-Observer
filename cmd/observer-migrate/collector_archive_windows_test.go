//go:build windows && amd64

package main

import (
	"encoding/json"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestCollectorUpgradeConsumesThreeSealedReceipts(t *testing.T) {
	ctx := t.Context()
	l := newRefreshLab(t)
	q, e := l.e.prepare(ctx, l.before)
	if e != nil {
		t.Fatal(e)
	}
	q.Next.Manifest = windowsfull.ManagedQualityFull
	q.Ready = l.u.instance
	advance := func(previous coreRefresh, id string) coreRefresh {
		n := previous
		n.Source = previous.record(true, previous.Ready)
		n.Old = previous.Next
		n.Next = refreshImage{id, hash([]byte(id + "kit")), hash([]byte(id + "daemon"))}
		return n
	}
	path := advance(q, windowsfull.ManagedPathFull)
	prior := advance(path, release.Managed25dFull)
	for _, order := range [][]coreRefresh{{q, path, prior}, {prior, q, path}, {path, prior, q}} {
		vault := newWinVault(t)
		for _, r := range order {
			storeTestCore(t, vault, r)
		}
		history, err := vault.coreReceipts(ctx)
		if err != nil || len(history) != 3 {
			t.Fatal("incomplete chain", err)
		}
		v := prior.record(true, prior.Ready)
		if _, err = history.consume(path.Old, path.Next, v); err == nil || len(history) != 3 {
			t.Fatal("out of order")
		}
		for _, r := range []coreRefresh{prior, path, q} {
			v, err = history.consume(r.Old, r.Next, v)
			if err != nil || v != r.Source {
				t.Fatal("broken history", err)
			}
		}
		if v != l.before || len(history) != 0 {
			t.Fatal("missing original")
		}
		storeTestCore(t, vault, prior)
		if _, err = vault.coreReceipts(ctx); err == nil {
			t.Fatal("duplicate generation")
		}
	}
}

func TestCollectorPreviousManagedGenerationReadOnly(t *testing.T) {
	for _, k := range []windowsfull.ManagedKind{windowsfull.ManagedClean, windowsfull.ManagedOwner} {
		t.Run(string(k), func(t *testing.T) {
			m := labForRelease(t, k, false, false, true)
			r := m.started(t)
			if r.owned() {
				r.Next.Manifest = release.Managed25dFull
				changed := r
				changed.OwnerGuard = ""
				if changed.validGeneration(windowsfull.Release25dCommitted) {
					t.Fatal("owner lost service evidence")
				}
			} else {
				r.Next.Manifest = windowsfull.Clean25d
			}
			if !r.validGeneration(windowsfull.Release25dCommitted) || r.validGeneration(windowsfull.PathCommitted) || r.validUpdate() {
				t.Fatal("mixed destinations")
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
			for _, n := range []string{windowsfull.Release25dCommitted, windowsfull.MaintenanceCommitted, managedJournal} {
				if err = v.publish(n, sealed, false); err != nil {
					t.Fatal(err)
				}
				if _, _, err = v.readManaged(n); err == nil {
					t.Fatal("reopened older receipt for execution")
				}
				got, ok, err := v.readManagedGeneration(n, true)
				if n == windowsfull.Release25dCommitted {
					if err != nil || !ok || got != r {
						t.Fatal("rejected previous generation", err)
					}
				} else if err == nil {
					t.Fatal("misclassified receipt")
				}
			}
		})
	}
}
