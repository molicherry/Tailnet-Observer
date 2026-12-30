//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

// Kept in its own protected directory. A clean installation has no stock
// journal and must never acquire a fabricated migration or handoff record.
const managedJournal = windowsfull.MaintenancePending

type managedRecord struct {
	coreRefresh
	Kind                    windowsfull.ManagedKind
	ID, Layout, Process     string
	Identity                identity
	Before, Stopped, Format string
	// Absent from earlier receipts. Bind the verified active recovery
	// image to this trial, without depending on older media at rollback.
	OwnerGuard string `json:",omitempty"`
}

func (r managedRecord) owned() bool { return r.Kind == windowsfull.ManagedOwner }

func (r managedRecord) validUpdate() bool {
	return r.validGeneration(windowsfull.MaintenanceCommitted)
}

func (r managedRecord) validGeneration(record string) bool {
	var full, clean string
	switch record {
	case windowsfull.MaintenanceCommitted:
		full, clean = windowsupdate.Full, windowsupdate.Clean
	case windowsfull.Release25dCommitted:
		full, clean = release.Managed25dFull, windowsfull.Clean25d
	case windowsfull.PathCommitted:
		full, clean = windowsfull.ManagedPathFull, windowsfull.CleanPath
	case windowsfull.QualityCommitted:
		full, clean = windowsfull.ManagedQualityFull, windowsfull.CleanQuality
	default:
		return false
	}
	current := record == windowsfull.MaintenanceCommitted
	if (current || record == windowsfull.Release25dCommitted) && r.owned() {
		if !digest.MatchString(r.OwnerGuard) {
			return false
		}
	} else if r.OwnerGuard != "" {
		return false
	}
	i := r.Identity
	if !runID.MatchString(r.ID) || !runID.MatchString(r.Process) || !digest.MatchString(r.Layout) ||
		!digest.MatchString(i.Node) || !digest.MatchString(i.Network) || !digest.MatchString(i.Addresses) || !digest.MatchString(i.Device) ||
		i.Policy.SSH || !i.Policy.Unattended || !digest.MatchString(r.Before) || (r.Stopped != "" && !digest.MatchString(r.Stopped)) ||
		(r.Format != "file" && r.Format != "tpm") || (r.Ready != "" && r.Stopped == "") {
		return false
	}
	if r.owned() {
		saved := r.Source.Trial.Original.Identity
		pair := r.coreRefresh.valid(full)
		if !current {
			pair = release.EarlierFull(r.Old.Manifest, full) && r.coreRefresh.validPair(full)
		}
		return pair && i.Node == saved.Node && i.Network == saved.Network && i.Device == saved.Device
	}
	pair := !windowsfull.CleanSource(clean) && windowsfull.CleanSource(r.Old.Manifest) && r.Next.Manifest == clean
	if !current {
		pair = windowsfull.EarlierClean(r.Old.Manifest, clean) && r.Next.Manifest == clean
	}
	return r.Kind == windowsfull.ManagedClean && r.Source == (winRecord{}) && r.Old.valid() && r.Next.valid() &&
		pair && r.Old.Daemon != r.Next.Daemon &&
		r.Old.Kit != r.Next.Kit && r.Start.valid() && (r.Ready == "" || runID.MatchString(r.Ready)) && r.Retries >= 0 && r.Retries <= maxAttempts
}

func (v winVault) managedPending() (managedRecord, bool, error) {
	return v.readManaged(managedJournal)
}

func (v winVault) readManaged(name string) (managedRecord, bool, error) {
	if name != managedJournal && name != windowsfull.MaintenanceCommitted {
		return managedRecord{}, false, errInvalid
	}
	return v.readManagedGeneration(name, false)
}

func (v winVault) readManagedGeneration(name string, previous bool) (managedRecord, bool, error) {
	record := name
	if previous {
		if name != windowsfull.QualityCommitted && name != windowsfull.PathCommitted && name != windowsfull.Release25dCommitted {
			return managedRecord{}, false, errInvalid
		}
	} else {
		if name != managedJournal && name != windowsfull.MaintenanceCommitted {
			return managedRecord{}, false, errInvalid
		}
		record = windowsfull.MaintenanceCommitted
	}
	sealed, err := v.read(name, 32768)
	defer clear(sealed)
	if errors.Is(err, os.ErrNotExist) {
		return managedRecord{}, false, nil
	}
	if err != nil {
		return managedRecord{}, false, errPrivate
	}
	data, err := protectWin(sealed, managedJournal, false)
	defer clear(data)
	var r managedRecord
	if err != nil || len(data) > 16384 || json.Unmarshal(data, &r) != nil || !r.validGeneration(record) {
		return managedRecord{}, false, errInvalid
	}
	encoded, e := json.Marshal(r)
	defer clear(encoded)
	if e != nil || !bytes.Equal(data, encoded) {
		return managedRecord{}, false, errInvalid
	}
	return r, true, nil
}

func (v winVault) putManaged(r managedRecord, replace bool) error {
	if !r.validUpdate() {
		return errInvalid
	}
	if replace {
		old, ok, e := v.managedPending()
		if e != nil || !ok || old.ID != r.ID || (old.Stopped != "" && old.Stopped != r.Stopped) || (old.Ready != "" && old.Ready != r.Ready) {
			return errInvalid
		}
		old.Stopped, old.Ready, old.Retries = r.Stopped, r.Ready, r.Retries
		if old != r {
			return errInvalid
		}
	}
	raw, e := json.Marshal(r)
	defer clear(raw)
	if e != nil || len(raw) > 16384 {
		return errInvalid
	}
	data, e := protectWin(raw, managedJournal, true)
	defer clear(data)
	if e != nil || v.publish(managedJournal, data, replace) != nil {
		return errPrivate
	}
	if other, ok, e := v.managedPending(); e != nil || !ok || other != r {
		return errPrivate
	}
	return nil
}

func (v winVault) finishManaged(r managedRecord, keep bool) error {
	check, ok, e := v.managedPending()
	if e != nil || !ok || check != r || keep && (r.Ready == "" || r.Retries != 0) {
		return errInvalid
	}
	dest := r.ID + ".reverted"
	if keep {
		dest = windowsfull.MaintenanceCommitted
	}
	return moveRefreshFile(filepath.Join(v.dir, managedJournal), filepath.Join(v.dir, dest))
}

func (r managedRecord) backupName(stopped bool) string {
	if stopped {
		return r.ID + ".after-stop"
	}
	return r.ID + ".before-stop"
}

// Never restore an old identity behind a live core. The snapshots only
// provide evidence for supervised recovery. Rollback uses the current store.
func (e managedEngine) snapshot(ctx context.Context, r *managedRecord, stopped bool) error {
	if !runID.MatchString(r.ID) {
		return errInvalid
	}
	b, err := e.m.host.sharedStore(ctx)
	defer clear(b)
	if err != nil || ctx.Err() != nil || len(b) == 0 {
		return errors.Join(errStore, err)
	}
	format := windowsFormat(b)
	if format != "file" && format != "tpm" || stopped && format != r.Format {
		return errStore
	}
	if err = e.private.sealed(r.backupName(stopped), b, false); err != nil {
		return errBackup
	}
	if stopped {
		r.Stopped = hash(b)
	} else {
		r.Format, r.Before = format, hash(b)
	}
	return ctx.Err()
}

func (e managedEngine) backups(ctx context.Context, r managedRecord) error {
	for _, after := range []bool{false, true} {
		sum := r.Before
		if after {
			if r.Stopped == "" {
				continue
			}
			sum = r.Stopped
		}
		data, err := e.private.unseal(r.backupName(after), windowsfull.MaxTrialState)
		ok := err == nil && ctx.Err() == nil && hash(data) == sum && windowsFormat(data) == r.Format
		clear(data)
		if !ok {
			return errBackup
		}
	}
	return ctx.Err()
}
