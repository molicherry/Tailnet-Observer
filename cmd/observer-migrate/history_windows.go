//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

// Only a preflight may depend on historical media. A subsequent failure
// must never prevent the current watchdog from restoring its own source.
func (h nativeWindows) previousUpdate(ctx context.Context, source string, live refreshImage, saved winRecord) (err error) {
	kind := windowsfull.ManagedKind(source)
	p := h.paths
	history, err := p.QualityHistory(ctx, live.Manifest)
	if err != nil {
		return errState
	}
	if kind == "" {
		var guards windowsfull.TrialLock
		defer func() { err = errors.Join(err, guards.Close()) }()
		if history == windowsfull.ManagedQuality || guards.VerifyBaseRecovery(ctx, p, live.Manifest, h.key) != nil {
			return errKit
		}
	}
	if history == windowsfull.NoQualityUpdate {
		return ctx.Err()
	}

	archive := h
	archive.paths.FullDir = p.QualityBackup()
	var disk refreshDisk = archive
	if kind == windowsfull.ManagedClean {
		disk = cleanDisk{archive}
	}
	old, err := disk.inspect(ctx, liveImage)
	if err != nil || !old.valid() {
		return errKit
	}
	if history == windowsfull.RetainedQuality {
		if kind == windowsfull.ManagedClean {
			return errRegistration
		}
		return h.vault.verifyQualityReceipt(ctx, old, live, saved)
	}
	if kind != windowsfull.ManagedClean && kind != windowsfull.ManagedOwner {
		return errRegistration
	}
	var guard windowsfull.TrialLock
	defer func() { err = errors.Join(err, guard.Close()) }()
	dir := filepath.Dir(p.QualityMaintenance().Recovery)
	v := winVault{dir: p.QualityMaintenanceVault(), access: h.vault.access}
	if v.access.directory(ctx, v.dir, false) != nil || v.access.directory(ctx, dir, false) != nil ||
		guard.VerifyMaintenance(ctx, dir, h.key) != nil || windowsfull.ManifestDigest(ctx, dir) != windowsfull.QualityMaintenanceManifest {
		return errPrivate
	}
	r, ok, err := v.readManagedGeneration(windowsfull.QualityCommitted, true)
	if err != nil || !ok || r.Kind != kind || r.Old != old || r.Next != live || r.Ready == "" || r.Retries != 0 ||
		(r.owned() && r.record(true, saved.Trial.Invocation) != saved) {
		return errState
	}
	return (managedEngine{private: v}).backups(ctx, r)
}

// The previous operator committed by renaming the protected pending
// envelope. Its purpose string remains the original pending filename.
// Never accept more than one candidate or infer success from an archive.
func (v winVault) qualityReceipt(ctx context.Context) (name string, err error) {
	if v.access.directory(ctx, v.dir, false) != nil {
		return "", errPrivate
	}
	d, err := os.Open(v.dir)
	if err != nil {
		return "", errPrivate
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	for n := 0; n < 4096 && ctx.Err() == nil; {
		names, e := d.Readdirnames(64)
		if e == io.EOF {
			if name == "" {
				return "", errState
			}
			return name, ctx.Err()
		}
		if e != nil || len(names) == 0 {
			return "", errPrivate
		}
		n += len(names)
		for _, candidate := range names {
			if !strings.HasPrefix(candidate, "core-update-") || !strings.HasSuffix(candidate, ".committed") {
				continue
			}
			sum := strings.TrimSuffix(strings.TrimPrefix(candidate, "core-update-"), ".committed")
			if name != "" || !digest.MatchString(sum) {
				return "", errState
			}
			name = candidate
		}
	}
	return "", errors.Join(errPrivate, ctx.Err())
}

func (v winVault) verifyQualityReceipt(ctx context.Context, old, live refreshImage, saved winRecord) error {
	name, err := v.qualityReceipt(ctx)
	if err != nil {
		return err
	}
	sealed, err := v.read(name, 32768)
	defer clear(sealed)
	if err != nil || name != "core-update-"+hash(sealed)+".committed" {
		return errPrivate
	}
	data, err := protectWin(sealed, refreshJournal, false)
	defer clear(data)
	var r coreRefresh
	if err != nil || len(data) > 16384 || json.Unmarshal(data, &r) != nil || !release.PreQualitySource(r.Old.Manifest) ||
		!r.validPair(windowsfull.ManagedQualityFull) || r.Old != old || r.Next != live || r.Ready == "" || r.Retries != 0 ||
		r.record(true, saved.Trial.Invocation) != saved {
		return errState
	}
	encoded, err := json.Marshal(r)
	defer clear(encoded)
	if err != nil || !bytes.Equal(encoded, data) {
		return errInvalid
	}
	return ctx.Err()
}
