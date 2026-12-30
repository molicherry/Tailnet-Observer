package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

// The optional update engine works with three fixed sibling directories.
// Reconstruct state from verified images rather than trusting an unrecorded
// step counter after power loss. A missing image is not an empty directory.
type refreshSlot uint8

const (
	liveImage refreshSlot = iota
	stagedImage
	priorImage
)

type refreshDisk interface {
	inspect(context.Context, refreshSlot) (refreshImage, error)
	move(context.Context, refreshSlot, refreshSlot) error
	pin(context.Context, refreshImage) (func() error, error)
}

func (h nativeWindows) slot(slot refreshSlot) string {
	switch slot {
	case liveImage:
		return h.paths.FullDir
	case stagedImage:
		return h.paths.RefreshNext()
	case priorImage:
		return h.paths.RefreshBackup()
	}
	return ""
}

func (h nativeWindows) verifySlot(ctx context.Context, s refreshSlot, lock *windowsfull.TrialLock) (refreshImage, error) {
	p := h.paths
	p.FullDir = h.slot(s)
	if p.FullDir == "" || ctx.Err() != nil {
		return refreshImage{}, errKit
	}
	if windowsfull.TrialLocation(ctx, p.FullDir, true) == "missing" {
		return refreshImage{}, nil
	}
	kit, daemon, err := lock.VerifyPreservedTrial(ctx, p, h.key)
	if err != nil {
		return refreshImage{}, errKit
	}
	i := refreshImage{windowsfull.ManifestDigest(ctx, p.FullDir), kit, daemon}
	if !i.valid() || !lock.ProtectedFull() {
		return refreshImage{}, errKit
	}
	return i, ctx.Err()
}

func (h nativeWindows) inspect(ctx context.Context, s refreshSlot) (refreshImage, error) {
	var l windowsfull.TrialLock
	result, err := h.verifySlot(ctx, s, &l)
	return result, errors.Join(err, l.Close())
}

func (h nativeWindows) pin(ctx context.Context, expected refreshImage) (func() error, error) {
	var l windowsfull.TrialLock
	current, err := h.verifySlot(ctx, liveImage, &l)
	if err != nil || current != expected || !current.valid() {
		return nil, errors.Join(errKit, l.Close())
	}
	return l.Close, nil
}

func (h nativeWindows) move(ctx context.Context, from, to refreshSlot) error {
	src, dst := h.slot(from), h.slot(to)
	if src == "" || dst == "" || (from == liveImage) == (to == liveImage) ||
		windowsfull.TrialLocation(ctx, src, true) != "present" || windowsfull.TrialLocation(ctx, dst, true) != "missing" || ctx.Err() != nil {
		return errKit
	}
	return moveRefreshFile(src, dst)
}

type refreshSet [3]refreshImage

type refreshEngine struct {
	m      *winMachine
	disk   refreshDisk
	target string
}

func (e refreshEngine) images(ctx context.Context) (refreshSet, error) {
	var set refreshSet
	for n := range set {
		i, err := e.disk.inspect(ctx, refreshSlot(n))
		if err != nil {
			return refreshSet{}, errKit
		}
		set[n] = i
	}
	return set, ctx.Err()
}

func (e refreshEngine) unit(ctx context.Context, r coreRefresh) (winUnit, error) {
	u, err := e.m.checked(ctx, r.Source.Trial)
	if err != nil || !u.full || !u.automatic {
		return winUnit{}, errNative
	}
	return u, nil
}

// A committed machine may have rebooted since the original migration.
// Re-attest its current process, never treat a saved PID as authority.
func (e refreshEngine) observe(ctx context.Context, r coreRefresh, next bool, u winUnit) (winRecord, error) {
	return e.attest(ctx, r, next, u, nil)
}

func (e refreshEngine) attest(ctx context.Context, r coreRefresh, next bool, u winUnit, startup *identity) (winRecord, error) {
	if !u.running || !u.valid() || !u.full || !u.automatic {
		return winRecord{}, errNative
	}
	v := r.record(next, u.instance)
	id, err := e.m.inspectFull(ctx, v.Trial, startup)
	if err != nil || id != v.Trial.Original.Identity {
		return winRecord{}, errors.Join(errIdentity, err)
	}
	if err := e.m.frozen(ctx, v.Trial, requireFrozen); err != nil {
		return winRecord{}, err
	}
	return v, ctx.Err()
}

// Only the command that just started this instance may extend its readiness
// wait. An expired trial still has to be recoverable. Retries get no new
// startup allowance, even if a guard had to restart the old service again.
func (e refreshEngine) afterRestart(ctx context.Context, r coreRefresh, next bool, expected identity,
	check func(context.Context, *identity) error,
) error {
	if !next {
		if r.Retries != 1 {
			return check(ctx, nil)
		}
		return check(ctx, &expected)
	}
	wait, cancel, err := e.m.readinessContext(ctx, r.Start)
	if err != nil {
		return err
	}
	defer cancel()
	err = check(wait, &expected)
	if errors.Is(context.Cause(wait), errExpired) {
		return errExpired
	}
	return errors.Join(err, wait.Err())
}

func (e refreshEngine) prepare(ctx context.Context, v winRecord) (coreRefresh, error) {
	if !v.valid() || !v.Trial.preserves() || v.Trial.Phase != committed || !v.Trial.Original.Enabled {
		return coreRefresh{}, errState
	}
	if e.m.host.guard(ctx) != nil {
		return coreRefresh{}, errWinGuard
	}
	set, err := e.images(ctx)
	if err != nil || set[priorImage] != (refreshImage{}) {
		return coreRefresh{}, errKit
	}
	now, err := e.m.now()
	r := coreRefresh{Source: v, Old: set[liveImage], Next: set[stagedImage], Start: now}
	if err != nil || !r.valid(e.target) {
		return coreRefresh{}, errKit
	}
	if err := e.m.host.previousUpdate(ctx, "", r.Old, v); err != nil {
		return coreRefresh{}, err
	}
	u, err := e.unit(ctx, r)
	if err != nil {
		return coreRefresh{}, err
	}
	if _, err := e.observe(ctx, r, false, u); err != nil {
		return coreRefresh{}, err
	}
	return r, ctx.Err()
}

func (e refreshEngine) changeDirs(ctx context.Context, r coreRefresh, set refreshSet, next bool) error {
	// The only legal intermediate state has BOTH authenticated siblings
	// present and no service executable at the active path.
	source := refreshSet{r.Old, r.Next, {}}
	gap := refreshSet{{}, r.Next, r.Old}
	goal := refreshSet{r.Next, {}, r.Old}
	from, to := priorImage, stagedImage
	if !next {
		source, goal = goal, source
		from, to = to, from
	}
	if set == source {
		if e.disk.move(ctx, liveImage, from) != nil {
			return errKit
		}
		current, err := e.images(ctx)
		if err != nil || current != gap {
			return errKit
		}
		set = current
	}
	if set == gap {
		if e.disk.move(ctx, to, liveImage) != nil {
			return errKit
		}
		current, err := e.images(ctx)
		if err != nil {
			return errKit
		}
		set = current
	}
	if set != goal {
		return errKit
	}
	return ctx.Err()
}

func (e refreshEngine) apply(ctx context.Context, r coreRefresh, next bool) (v winRecord, err error) {
	set, err := e.images(ctx)
	if err != nil || set != (refreshSet{r.Old, r.Next, {}}) && set != (refreshSet{{}, r.Next, r.Old}) && set != (refreshSet{r.Next, {}, r.Old}) {
		return winRecord{}, errKit
	}
	u, err := e.unit(ctx, r)
	if err != nil {
		return winRecord{}, err
	}
	bound, err := e.m.receiptOwner(ctx, r)
	if err != nil {
		return winRecord{}, err
	}
	if next && (!u.running || set[liveImage] != r.Old || bound) {
		return winRecord{}, errState
	}
	if u.running {
		if set[liveImage] == (refreshImage{}) || bound != (set[liveImage] == r.Next) {
			return winRecord{}, errState
		}
		if !next && !bound {
			// An interruption before stop or after an already successful restoration.
			return e.observe(ctx, r, false, u)
		}
		if next {
			if _, err := e.observe(ctx, r, false, u); err != nil {
				return winRecord{}, err
			}
			if err := e.live(ctx, r); err != nil {
				return winRecord{}, err
			}
		}
		if u, err = e.m.host.change(ctx, u, stopCore, true); err != nil || u.running {
			return winRecord{}, errNative
		}
	}
	if err := e.changeDirs(ctx, r, set, next); err != nil {
		return winRecord{}, err
	}
	image := r.Old
	if next {
		image = r.Next
	}
	release, err := e.disk.pin(ctx, image)
	if err != nil {
		return winRecord{}, errKit
	}
	defer func() { err = errors.Join(err, release()) }()
	if err := e.m.bindStopped(ctx, r, next); err != nil {
		return winRecord{}, err
	}
	if next {
		if err := e.live(ctx, r); err != nil {
			return winRecord{}, err
		}
	}
	u, err = e.unit(ctx, r)
	if err != nil || u.running {
		return winRecord{}, errNative
	}
	u, err = e.m.host.change(ctx, u, restartCommittedCore, true)
	if err != nil {
		return winRecord{}, errNative
	}
	err = e.afterRestart(ctx, r, next, r.Source.Trial.Original.Identity, func(wait context.Context, startup *identity) error {
		var checkErr error
		v, checkErr = e.attest(wait, r, next, u, startup)
		return checkErr
	})
	return v, err
}

func (e refreshEngine) live(ctx context.Context, r coreRefresh) error {
	now, err := e.m.now()
	if err != nil || !r.Start.live(now) {
		return errExpired
	}
	return ctx.Err()
}

func (e refreshEngine) rollback(ctx context.Context, r coreRefresh, manual bool) error {
	if r.Retries >= maxAttempts && !manual {
		return errRestore
	}
	if manual {
		r.Retries = 0
	}
	r.Retries++
	if err := e.m.vault.storeRefresh(r, e.target, true); err != nil {
		return err
	}
	v, err := e.apply(ctx, r, false)
	if err != nil {
		return errors.Join(errRestore, err)
	}
	if err := e.m.vault.save(v); err != nil {
		return err
	}
	return e.m.vault.finishRefresh(r, e.target, false)
}

func (e refreshEngine) start(ctx context.Context, r coreRefresh) error {
	if err := e.m.vault.storeRefresh(r, e.target, false); err != nil {
		return err
	}
	v, err := e.apply(ctx, r, true)
	if err == nil {
		err = e.m.vault.save(v)
	}
	if err == nil {
		err = e.live(ctx, r)
	}
	if err == nil {
		r.Ready = v.Trial.Invocation
		err = e.m.vault.storeRefresh(r, e.target, true)
	}
	if err == nil {
		return nil
	}
	rescue, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	return errors.Join(err, e.rollback(rescue, r, false))
}

func (e refreshEngine) verifyReady(ctx context.Context, v winRecord, r coreRefresh) error {
	if r.Ready == "" || r.Retries != 0 || r.record(true, r.Ready) != v || e.live(ctx, r) != nil {
		return errExpired
	}
	u, err := e.m.host.unit(ctx)
	if err != nil || !u.valid() || !u.running || !u.full || !u.automatic || u.instance != r.Ready {
		return errNative
	}
	return ctx.Err()
}

func (e refreshEngine) confirm(ctx context.Context, v winRecord, r coreRefresh) error {
	if e.m.host.guard(ctx) != nil {
		return errWinGuard
	}
	set, err := e.images(ctx)
	if err != nil || set != (refreshSet{r.Next, {}, r.Old}) {
		return errKit
	}
	u, err := e.unit(ctx, r)
	if err != nil {
		return err
	}
	check, err := e.observe(ctx, r, true, u)
	if err != nil || check != v {
		return errIdentity
	}
	if err := e.verifyReady(ctx, v, r); err != nil {
		return err
	}
	return e.m.vault.finishRefresh(r, e.target, true)
}

func (e refreshEngine) run(ctx context.Context, v winRecord, action string) (bool, error) {
	r, exists, err := e.m.vault.pendingRefresh(e.target)
	if err != nil {
		return true, err
	}
	if !exists {
		if action != "update-start" && action != "update-check" {
			if strings.HasPrefix(action, "update-") {
				return true, errState
			}
			return false, nil
		}
		r, err = e.prepare(ctx, v)
		if err != nil || action == "update-check" {
			return true, err
		}
		return true, e.start(ctx, r)
	}
	if !r.includes(v) {
		return true, errInvalid
	}
	switch action {
	case "status":
		return true, errPending
	case "update-rollback":
		return true, e.rollback(ctx, r, true)
	case "guard-stop", "watch":
		if action == "watch" && e.verifyReady(ctx, v, r) == nil {
			return true, nil
		}
		if r.Retries >= maxAttempts {
			return true, nil
		} // preserve evidence for the independent console
		err := e.rollback(ctx, r, false)
		if errors.Is(err, errRestore) && action == "watch" {
			return true, nil
		} // bounded retry on the next sweep
		return true, err
	case "update-confirm":
		if err := e.verifyReady(ctx, v, r); err != nil {
			return true, errors.Join(err, e.rollback(ctx, r, false))
		}
		return true, e.confirm(ctx, v, r)
	default:
		return true, errState
	}
}

func (h nativeWindows) refreshCommand(ctx context.Context, v winRecord, action string) (bool, error) {
	m := &winMachine{host: h, vault: h.vault, kit: v.Kit, preserve: true, daemon: v.Trial.Original.Daemon}
	return (refreshEngine{m, h, qualityManifest}).run(ctx, v, action)
}
