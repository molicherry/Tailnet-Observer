package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// Set only for the dedicated recovery built with this exact preserve release.
// The embedded digest is in addition to independent verification of both kits.
var qualityManifest string

const refreshJournal = "core-update.pending"

type refreshImage struct{ Manifest, Kit, Daemon string }

func (i refreshImage) valid() bool {
	return digest.MatchString(i.Manifest) && digest.MatchString(i.Kit) && digest.MatchString(i.Daemon)
}

type coreRefresh struct {
	Source    winRecord
	Old, Next refreshImage
	Start     stamp
	Ready     string
	Retries   int
}

func (r coreRefresh) valid(target string) bool {
	return !release.RefreshSource(target) && r.validPair(target)
}

// validPair also authenticates historical records. Only valid may authorize a
// live transition. A former target is never eligible as a new destination.
func (r coreRefresh) validPair(target string) bool {
	t := r.Source.Trial
	if release.RefreshSource(target) && !release.EarlierFull(r.Old.Manifest, target) {
		return false
	}
	return r.Source.valid() && t.preserves() && t.Phase == committed && t.Original.Enabled &&
		r.Old.valid() && r.Next.valid() && release.RefreshSource(r.Old.Manifest) &&
		r.Next.Manifest == target &&
		r.Old.Kit == r.Source.Kit && r.Old.Daemon == t.Original.Daemon && r.Old.Daemon != r.Next.Daemon && r.Old.Kit != r.Next.Kit &&
		r.Start.valid() && (r.Ready == "" || runID.MatchString(r.Ready)) && r.Retries >= 0 && r.Retries <= maxAttempts
}

func (r coreRefresh) record(next bool, instance string) winRecord {
	v := r.Source
	if next {
		v.Kit = r.Next.Kit
		v.Trial.Original.Daemon = r.Next.Daemon
	}
	v.Trial.Invocation = instance
	return v
}

func (r coreRefresh) includes(v winRecord) bool {
	return v.valid() && (r.record(false, v.Trial.Invocation) == v || r.record(true, v.Trial.Invocation) == v)
}

func (v winVault) pendingRefresh(target string) (coreRefresh, bool, error) {
	raw, err := v.unseal(refreshJournal, 16384)
	if errors.Is(err, os.ErrNotExist) {
		return coreRefresh{}, false, nil
	}
	defer clear(raw)
	var r coreRefresh
	if err != nil || json.Unmarshal(raw, &r) != nil || !r.valid(target) {
		return coreRefresh{}, false, errInvalid
	}
	b, e := json.Marshal(r)
	if e != nil || !bytes.Equal(raw, b) {
		return coreRefresh{}, false, errInvalid
	}
	return r, true, nil
}

func (v winVault) storeRefresh(r coreRefresh, target string, replace bool) error {
	if !r.valid(target) {
		return errInvalid
	}
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > 16384 {
		return errInvalid
	}
	defer clear(raw)
	data, err := protectWin(raw, refreshJournal, true)
	if err != nil {
		return errPrivate
	}
	defer clear(data)
	if err := v.publish(refreshJournal, data, replace); err != nil {
		return err
	}
	if read, present, err := v.pendingRefresh(target); err != nil || !present || read != r {
		return errPrivate
	}
	return nil
}

// The no-replace rename is the sole commit point. An interrupted operator
// always leaves the previous transaction or a recoverable pending marker.
func moveRefreshFile(src, dst string) error {
	a, e1 := windows.UTF16PtrFromString(src)
	b, e2 := windows.UTF16PtrFromString(dst)
	if e1 != nil || e2 != nil || windows.MoveFileEx(a, b, windows.MOVEFILE_WRITE_THROUGH) != nil {
		return errPrivate
	}
	return nil
}

func (v winVault) finishRefresh(r coreRefresh, target string, commit bool) error {
	pending, ok, err := v.pendingRefresh(target)
	if err != nil || !ok || pending != r || commit && (r.Ready == "" || r.Retries != 0) {
		return errInvalid
	}
	suffix := ".reverted"
	if commit {
		suffix = ".committed"
	}
	// Derive a unique audit filename from the sealed attempt, not from a path supplied by the caller.
	raw, err := v.read(refreshJournal, 32768)
	if err != nil {
		return errPrivate
	}
	defer clear(raw)
	return moveRefreshFile(filepath.Join(v.dir, refreshJournal), filepath.Join(v.dir, "core-update-"+hash(raw)+suffix))
}

// Authenticate the CURRENT store against exactly one of the two signed
// daemons. If a replacement already ran, the digest slots may have advanced
// and must be carried forward even on rollback.
func (m *winMachine) receiptOwner(ctx context.Context, r coreRefresh) (bool, error) {
	for _, next := range []bool{false, true} {
		t := r.record(next, r.Source.Trial.Invocation).Trial
		if err := m.frozen(ctx, t, requireFrozen); err == nil {
			return next, nil
		}
	}
	return false, errStore
}

func (m *winMachine) bindStopped(ctx context.Context, r coreRefresh, next bool) error {
	return m.rebindReceipt(ctx, r, next, m.checked)
}

// A converted installation has no stock program to measure. Its MSI, service
// layout and original guard are verified separately, with the same stopped
// service invariant immediately before replacing the handoff header.
func (m *winMachine) rebindReceipt(ctx context.Context, r coreRefresh, next bool, checked func(context.Context, transaction) (winUnit, error)) error {
	current, err := m.receiptOwner(ctx, r)
	if err != nil || current == next {
		return err
	}
	from := r.record(current, r.Source.Trial.Invocation).Trial
	to := r.record(next, r.Source.Trial.Invocation).Trial
	name := from.ID + ".handoff"
	data, err := m.vault.read(name, receiptSize)
	if err != nil || len(data) != receiptSize {
		return errStore
	}
	defer clear(data)
	kind := "file"
	if data[4] == 't' {
		kind = "tpm"
	}
	before, after := receiptHeader(from, kind), receiptHeader(to, kind)
	if len(before) != receiptHead || len(after) != receiptHead || !bytes.Equal(before, data[:receiptHead]) {
		return errStore
	}
	if u, err := checked(ctx, from); err != nil || !u.full || !u.automatic || u.running || ctx.Err() != nil {
		return errNative
	}
	copy(data[:receiptHead], after)
	if err := m.vault.publish(name, data, true); err != nil {
		return err
	}
	return m.frozen(ctx, to, requireFrozen)
}
