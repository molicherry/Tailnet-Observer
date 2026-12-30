//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

var (
	errRegistration = errors.New("Windows Installer ownership could not be verified")
	errUnattended   = errors.New("unattended operation must be enabled before updating")
	errSwitchBusy   = errors.New("another update is pending")
)

// An MSI update can operate only on the existing automatic Full service. Its
// operator never calls any of the stock migration, repair or uninstall steps.
type managedEngine struct {
	refreshEngine
	private      winVault
	registration func(context.Context, windowsfull.ManagedKind, refreshImage, bool, string) (string, error)
	guard        func(context.Context) error
}

func (e managedEngine) service(ctx context.Context, layout string) (winUnit, error) {
	u, err := e.m.host.unit(ctx)
	if err != nil || !u.valid() || !u.full || !u.automatic || layout != "" && u.layout != layout {
		return winUnit{}, errNative
	}
	return u, ctx.Err()
}

func (e managedEngine) identity(ctx context.Context, u winUnit, startup *identity) (identity, error) {
	if !u.running {
		return identity{}, errNative
	}
	id, _, err := e.m.host.observe(ctx, u, winObservation{preserve: true, startup: startup})
	if err != nil {
		return identity{}, errors.Join(errIdentity, err)
	}
	if !id.Policy.Unattended {
		return identity{}, errUnattended
	}
	if id.Policy.SSH || !digest.MatchString(id.Node) || !digest.MatchString(id.Network) || !digest.MatchString(id.Device) || !digest.MatchString(id.Addresses) {
		return identity{}, errIdentity
	}
	if end, err := e.service(ctx, u.layout); err != nil || end != u {
		return identity{}, errNative
	}
	return id, ctx.Err()
}

// Re-read the live service and store, never inherit proof of login from the
// old migration. The installation proof is now the machine MSI. The previous
// signed core and its replay-protected writer receipt remain mandatory.
func (e managedEngine) baseline(ctx context.Context, kind windowsfull.ManagedKind, old refreshImage) (r managedRecord, err error) {
	if !old.valid() || !(kind == windowsfull.ManagedOwner && release.RefreshSource(old.Manifest) || kind == windowsfull.ManagedClean && windowsfull.CleanSource(old.Manifest)) {
		return r, errKit
	}
	r.OwnerGuard, err = e.registration(ctx, kind, old, false, "")
	if err != nil {
		return r, err
	}
	if (kind == windowsfull.ManagedOwner && !digest.MatchString(r.OwnerGuard)) || (kind == windowsfull.ManagedClean && r.OwnerGuard != "") {
		return r, errRegistration
	}
	unpin, err := e.disk.pin(ctx, old)
	if err != nil {
		return r, errKit
	}
	defer func() { err = errors.Join(err, unpin()) }()
	r.Old, r.Kind = old, kind
	u, err := e.service(ctx, "")
	if err != nil {
		return r, err
	}
	r.Layout, r.Process = u.layout, u.instance
	if r.Identity, err = e.identity(ctx, u, nil); err != nil {
		return r, err
	}
	if r.owned() {
		v, err := e.m.vault.load()
		if err != nil || !v.valid() || v.Trial.Phase != committed || !v.Trial.preserves() || !v.Trial.Original.Enabled || v.Kit != old.Kit || v.Trial.Original.Daemon != old.Daemon {
			return r, errState
		}
		i := v.Trial.Original.Identity
		if i.Node != r.Identity.Node || i.Network != r.Identity.Network || i.Device != r.Identity.Device {
			return r, errIdentity
		}
		if err = e.m.frozen(ctx, v.Trial, requireFrozen); err != nil {
			return r, err
		}
		r.Source = v
	}
	if err := e.m.host.previousUpdate(ctx, string(kind), old, r.Source); err != nil {
		return r, err
	}
	data, err := e.m.host.sharedStore(ctx)
	defer clear(data)
	if err != nil || windowsFormat(data) == "" {
		return r, errors.Join(errStore, err)
	}
	return r, ctx.Err()
}

func (e managedEngine) prepareManaged(ctx context.Context, kind windowsfull.ManagedKind, id string) (managedRecord, error) {
	if _, committed, err := e.private.readManaged(windowsfull.MaintenanceCommitted); err != nil || committed {
		return managedRecord{}, errState
	}
	if !runID.MatchString(id) {
		return managedRecord{}, errInvalid
	}
	if _, pending, err := e.private.managedPending(); err != nil || pending {
		return managedRecord{}, errors.Join(errSwitchBusy, err)
	}
	set, err := e.images(ctx)
	if err != nil || set[priorImage] != (refreshImage{}) || !set[stagedImage].valid() {
		return managedRecord{}, errKit
	}
	r, err := e.baseline(ctx, kind, set[liveImage])
	if err != nil {
		return managedRecord{}, err
	}
	r.Next = set[stagedImage]
	r.Start, err = e.m.now()
	if err != nil {
		return managedRecord{}, errExpired
	}
	r.ID = id
	if err = e.snapshot(ctx, &r, false); err != nil {
		return managedRecord{}, err
	}
	if !r.validUpdate() {
		return managedRecord{}, errKit
	}
	return r, ctx.Err()
}

// Only preflight may depend on an older archive. The protected journal
// fixes the selected slot and signed guard before any service is stopped.
func (e managedEngine) checkRegistration(ctx context.Context, r managedRecord, gap bool) error {
	if r.owned() && !digest.MatchString(r.OwnerGuard) {
		return errRegistration
	}
	have, err := e.registration(ctx, r.Kind, r.Old, gap, r.OwnerGuard)
	if err != nil {
		return err
	}
	if have != r.OwnerGuard {
		return errRegistration
	}
	return ctx.Err()
}

func (e managedEngine) authenticate(ctx context.Context, r managedRecord) (refreshSet, error) {
	if !r.validUpdate() {
		return refreshSet{}, errInvalid
	}
	set, err := e.images(ctx)
	gap := set == (refreshSet{{}, r.Next, r.Old})
	if err != nil || !gap && set != (refreshSet{r.Old, r.Next, {}}) && set != (refreshSet{r.Next, {}, r.Old}) {
		return refreshSet{}, errKit
	}
	if err = e.checkRegistration(ctx, r, gap); err != nil {
		return refreshSet{}, err
	}
	if r.owned() {
		v, err := e.m.vault.load()
		if err != nil || !r.includes(v) {
			return refreshSet{}, errState
		}
	}
	if err = e.backups(ctx, r); err != nil {
		return refreshSet{}, err
	}
	return set, ctx.Err()
}

func (e managedEngine) observeManaged(ctx context.Context, r managedRecord, u winUnit, next bool, startup *identity) error {
	if u.layout != r.Layout || !u.full || !u.automatic {
		return errNative
	}
	id, err := e.identity(ctx, u, startup)
	if err != nil || id != r.Identity {
		return errors.Join(errIdentity, err)
	}
	if r.owned() {
		return e.m.frozen(ctx, r.record(next, u.instance).Trial, requireFrozen)
	}
	return e.storeShape(ctx, r)
}

func (e managedEngine) storeShape(ctx context.Context, r managedRecord) error {
	b, err := e.m.host.sharedStore(ctx)
	defer clear(b)
	if err != nil || windowsFormat(b) != r.Format {
		return errors.Join(errStore, err)
	}
	return ctx.Err()
}

func (e managedEngine) window(ctx context.Context, r managedRecord) error {
	if err := e.guard(ctx); err != nil {
		return errWinGuard
	}
	return e.live(ctx, r.coreRefresh)
}

// Reconstruct both rename positions from their actual authenticated bytes.
// Rollback can run after a reboot or program interruption at every boundary.
// Saving the stopped snapshot before the first rename is required for launch.
func (e managedEngine) applyManaged(ctx context.Context, r *managedRecord, next bool) (instance string, err error) {
	set, err := e.authenticate(ctx, *r)
	if err != nil {
		return "", err
	}
	u, err := e.service(ctx, r.Layout)
	if err != nil {
		return "", err
	}
	if next && (!u.running || u.instance != r.Process || set[liveImage] != r.Old || r.Stopped != "") {
		return "", errNative
	}
	bound := false
	if r.owned() {
		bound, err = e.m.receiptOwner(ctx, r.coreRefresh)
		if err != nil {
			return "", err
		}
	}
	if u.running {
		if set[liveImage] == (refreshImage{}) || r.owned() && bound != (set[liveImage] == r.Next) {
			return "", errState
		}
		if !next && set[liveImage] == r.Old {
			return u.instance, e.observeManaged(ctx, *r, u, false, nil)
		}
		if next {
			if err = e.observeManaged(ctx, *r, u, false, nil); err != nil {
				return "", err
			}
			if err = e.window(ctx, *r); err != nil {
				return "", err
			}
		}
		if u, err = e.m.host.change(ctx, u, stopCore, true); err != nil || u.running || u.layout != r.Layout {
			return "", errNative
		}
	}
	if next {
		if err = e.snapshot(ctx, r, true); err != nil {
			return "", err
		}
		if err = e.private.putManaged(*r, true); err != nil {
			return "", err
		}
	}
	if err = e.storeShape(ctx, *r); err != nil {
		return "", err
	}
	if err = e.changeDirs(ctx, r.coreRefresh, set, next); err != nil {
		return "", err
	}
	image := r.Old
	if next {
		image = r.Next
	}
	release, err := e.disk.pin(ctx, image)
	if err != nil {
		return "", errKit
	}
	defer func() { err = errors.Join(err, release()) }()
	if err = e.checkRegistration(ctx, *r, false); err != nil {
		return "", err
	}
	if r.owned() {
		if err = e.m.rebindReceipt(ctx, r.coreRefresh, next, func(ctx context.Context, _ transaction) (winUnit, error) { return e.service(ctx, r.Layout) }); err != nil {
			return "", err
		}
	}
	if next {
		if err = e.window(ctx, *r); err != nil {
			return "", err
		}
	}
	u, err = e.service(ctx, r.Layout)
	if err != nil || u.running {
		return "", errNative
	}
	u, err = e.m.host.change(ctx, u, restartCommittedCore, true)
	if err != nil {
		return "", errNative
	}
	err = e.afterRestart(ctx, r.coreRefresh, next, r.Identity, func(wait context.Context, startup *identity) error {
		return e.observeManaged(wait, *r, u, next, startup)
	})
	return u.instance, err
}

func (e managedEngine) recordInstance(ctx context.Context, r managedRecord, next bool, pid string) error {
	if !runID.MatchString(pid) {
		return errNative
	}
	if r.owned() {
		if err := e.m.vault.save(r.record(next, pid)); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (e managedEngine) restoreManaged(ctx context.Context, r managedRecord, manual bool) error {
	if r.Retries >= maxAttempts && !manual {
		return errRestore
	}
	if manual {
		r.Retries = 0
	}
	r.Retries++
	if err := e.private.putManaged(r, true); err != nil {
		return err
	}
	pid, err := e.applyManaged(ctx, &r, false)
	if err != nil {
		return errors.Join(errRestore, err)
	}
	if err = e.recordInstance(ctx, r, false, pid); err != nil {
		return errors.Join(errRestore, err)
	}
	return e.private.finishManaged(r, false)
}

func (e managedEngine) beginManaged(ctx context.Context, r managedRecord) error {
	if err := e.window(ctx, r); err != nil {
		return err
	}
	if err := e.private.putManaged(r, false); err != nil {
		return err
	}
	pid, err := e.applyManaged(ctx, &r, true)
	if err == nil {
		err = e.recordInstance(ctx, r, true, pid)
	}
	if err == nil {
		err = e.window(ctx, r)
	}
	if err == nil {
		r.Ready = pid
		err = e.private.putManaged(r, true)
	}
	if err == nil {
		return nil
	}
	// Always reload the last durable version, including when readback of a
	// journal write itself failed. Never base rollback on a newer in-memory copy.
	rescue, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	persisted, ok, readErr := e.private.managedPending()
	if readErr != nil || !ok || persisted.ID != r.ID {
		return errors.Join(err, errRestore)
	}
	return errors.Join(err, e.restoreManaged(rescue, persisted, false))
}

func (e managedEngine) ready(ctx context.Context, r managedRecord) (winUnit, error) {
	if r.Retries != 0 || r.Ready == "" || e.live(ctx, r.coreRefresh) != nil {
		return winUnit{}, errExpired
	}
	u, err := e.service(ctx, r.Layout)
	if err != nil || !u.running || u.instance != r.Ready {
		return winUnit{}, errNative
	}
	return u, ctx.Err()
}

func (e managedEngine) keep(ctx context.Context, r managedRecord) (err error) {
	u, err := e.ready(ctx, r)
	if err != nil {
		return err
	}
	set, err := e.authenticate(ctx, r)
	if err != nil || set != (refreshSet{r.Next, {}, r.Old}) {
		return errors.Join(errKit, err)
	}
	release, err := e.disk.pin(ctx, r.Next)
	if err != nil {
		return errKit
	}
	defer func() { err = errors.Join(err, release()) }()
	if r.owned() {
		v, x := e.m.vault.load()
		if x != nil || v != r.record(true, u.instance) {
			return errState
		}
	}
	if err = e.observeManaged(ctx, r, u, true, nil); err != nil {
		return err
	}
	if err = e.window(ctx, r); err != nil {
		return err
	}
	return e.private.finishManaged(r, true)
}

// Read-only reopening after a successful managed update. A valid MSI and
// target image alone do not turn a pending or interrupted attempt into a
// committed one. This path never creates a writer lock or updates a record.
func (e managedEngine) current(ctx context.Context, kind windowsfull.ManagedKind) error {
	if err := e.private.access.directory(ctx, e.private.dir, false); err != nil {
		return errPrivate
	}
	if _, ok, err := e.private.managedPending(); err != nil || ok {
		return errSwitchBusy
	}
	r, ok, err := e.private.readManaged(windowsfull.MaintenanceCommitted)
	if err != nil || !ok || r.Kind != kind || r.Ready == "" || r.Retries != 0 {
		return errState
	}
	set, err := e.authenticate(ctx, r)
	if err != nil || set != (refreshSet{r.Next, {}, r.Old}) {
		return errors.Join(errKit, err)
	}
	if r.owned() {
		v, err := e.m.vault.load()
		if err != nil || v != r.record(true, r.Ready) {
			return errState
		}
	}
	u, err := e.service(ctx, r.Layout)
	if err != nil || !u.running {
		return errNative
	}
	return ctx.Err()
}
