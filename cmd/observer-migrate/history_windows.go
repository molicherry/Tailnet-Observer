//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

// Only a preflight may depend on historical media. A subsequent failure
// must never prevent the current watchdog from restoring its own source.
func (h nativeWindows) previousUpdate(ctx context.Context, source string, live refreshImage, saved winRecord) (err error) {
	kind := windowsfull.ManagedKind(source)
	p := h.paths
	if kind != "" && kind != windowsfull.ManagedClean && kind != windowsfull.ManagedOwner {
		return errRegistration
	}
	media := make(map[string]refreshImage, windowsfull.HistoricalGenerations)
	steps, err := p.PreviousUpdates(ctx, live.Manifest, func(ctx context.Context, path string) (string, error) {
		archive := h
		archive.paths.FullDir = path
		var disk refreshDisk = archive
		if kind == windowsfull.ManagedClean {
			disk = cleanDisk{archive}
		}
		old, e := disk.inspect(ctx, liveImage)
		if e != nil || !old.valid() {
			return "", errKit
		}
		media[path] = old
		return old.Manifest, nil
	})
	if err != nil {
		return errors.Join(errState, err)
	}
	if kind == "" {
		var guards windowsfull.TrialLock
		defer func() { err = errors.Join(err, guards.Close()) }()
		if guards.VerifyBaseRecovery(ctx, p, live.Manifest, h.key) != nil {
			return errKit
		}
	}
	var receipts coreHistory
	if kind != windowsfull.ManagedClean {
		receipts, err = h.vault.coreReceipts(ctx)
		if err != nil {
			return err
		}
	}
	for _, step := range steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		old, ok := media[step.Backup]
		if !ok || old.Manifest != step.Old || live.Manifest != step.Next {
			return errState
		}
		if step.Managed {
			if kind == "" {
				return errRegistration
			}
			saved, err = h.previousManaged(ctx, kind, step, old, live, saved)
		} else {
			if kind == windowsfull.ManagedClean {
				return errRegistration
			}
			saved, err = receipts.consume(old, live, saved)
		}
		if err != nil {
			return err
		}
		live = old
	}
	// An extra receipt is an orphaned update, not a fresh installation.
	if len(receipts) != 0 {
		return errState
	}
	return ctx.Err()
}

func (h nativeWindows) previousManaged(ctx context.Context, kind windowsfull.ManagedKind, step windowsfull.PastUpdate, old, live refreshImage, saved winRecord) (prior winRecord, err error) {
	var guard windowsfull.TrialLock
	defer func() { err = errors.Join(err, guard.Close()) }()
	v := winVault{dir: step.Vault, access: h.vault.access}
	if v.access.directory(ctx, v.dir, false) != nil || v.access.directory(ctx, step.Operator, false) != nil ||
		guard.VerifyMaintenance(ctx, step.Operator, h.key) != nil || windowsfull.ManifestDigest(ctx, step.Operator) != step.OperatorManifest {
		return prior, errPrivate
	}
	r, ok, err := v.readManagedGeneration(step.Committed, true)
	if err != nil || !ok || r.Kind != kind || r.Old != old || r.Next != live || r.Ready == "" || r.Retries != 0 ||
		(r.owned() && r.record(true, saved.Trial.Invocation) != saved) {
		return prior, errState
	}
	if r.owned() && step.Committed == windowsfull.Release25dCommitted {
		if _, err = h.originalGuard(ctx, old, r.OwnerGuard); err != nil {
			return prior, err
		}
	}
	return r.Source, (managedEngine{private: v}).backups(ctx, r)
}

// Only the three historical releases can be targets here. Index by the
// authenticated destination, never by modification time or directory order.
type coreHistory map[string]coreRefresh

func (history coreHistory) consume(old, live refreshImage, saved winRecord) (winRecord, error) {
	r, ok := history[live.Manifest]
	if !ok || r.Old != old || r.Next != live || r.record(true, saved.Trial.Invocation) != saved {
		return winRecord{}, errState
	}
	delete(history, live.Manifest)
	return r.Source, nil
}

// Earlier operators committed by renaming the protected pending envelope.
// The DPAPI purpose remains the original pending filename.
func (v winVault) coreReceipts(ctx context.Context) (history coreHistory, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if v.access.directory(ctx, v.dir, false) != nil {
		return nil, errPrivate
	}
	d, err := os.Open(v.dir)
	if err != nil {
		return nil, errPrivate
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	history = make(coreHistory, windowsfull.HistoricalGenerations)
	for n := 0; n < 4096 && ctx.Err() == nil; {
		names, e := d.Readdirnames(64)
		if e == io.EOF {
			return history, ctx.Err()
		}
		if e != nil || len(names) == 0 {
			return nil, errPrivate
		}
		n += len(names)
		for _, candidate := range names {
			lower := strings.ToLower(candidate)
			if !strings.HasPrefix(lower, "core-update-") || !strings.HasSuffix(lower, ".committed") {
				continue
			}
			sum := strings.TrimSuffix(strings.TrimPrefix(candidate, "core-update-"), ".committed")
			if candidate != lower || len(history) >= windowsfull.HistoricalGenerations || !digest.MatchString(sum) {
				return nil, errState
			}
			r, e := v.readCoreReceipt(ctx, candidate)
			if e != nil {
				return nil, e
			}
			if _, dup := history[r.Next.Manifest]; dup {
				return nil, errState
			}
			history[r.Next.Manifest] = r
		}
	}
	return nil, errors.Join(errPrivate, ctx.Err())
}

func (v winVault) readCoreReceipt(ctx context.Context, name string) (coreRefresh, error) {
	if err := ctx.Err(); err != nil {
		return coreRefresh{}, err
	}
	sealed, err := v.read(name, 32768)
	defer clear(sealed)
	if err != nil || name != "core-update-"+hash(sealed)+".committed" {
		return coreRefresh{}, errPrivate
	}
	data, err := protectWin(sealed, refreshJournal, false)
	defer clear(data)
	var r coreRefresh
	if err != nil || len(data) > 16384 || json.Unmarshal(data, &r) != nil ||
		!release.EarlierFull(r.Old.Manifest, r.Next.Manifest) || !r.validPair(r.Next.Manifest) || r.Ready == "" || r.Retries != 0 {
		return coreRefresh{}, errState
	}
	encoded, err := json.Marshal(r)
	defer clear(encoded)
	if err != nil || !bytes.Equal(encoded, data) {
		return coreRefresh{}, errInvalid
	}
	return r, ctx.Err()
}
