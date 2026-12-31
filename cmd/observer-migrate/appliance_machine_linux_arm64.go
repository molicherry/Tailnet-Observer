package main

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type bbMachine struct {
	journal
	boot     bbBoot
	preserve bool
}

func bbNative(preserve bool) bbMachine {
	return bbMachine{journal{bbControl}, bbBoot{bbInit, bbOperator}, preserve}
}

func (bbMachine) now() (stamp, error) { return bbNow() }

func bbProbe(b baseline, patched, preserve bool) linuxProbe {
	return linuxProbe{patched: patched, preserve: preserve, want: fullVersion, busyBox: &b}
}

func (m bbMachine) preflight(ctx context.Context) (baseline, error) {
	var empty baseline
	if persistentDir(m.dir) != nil || bbBootPolicy(ctx) != nil || !bbMissing("/run/systemd/system") {
		return empty, errBBBoot
	}
	if bbCheckKit(ctx, kitDir, bbAgent, busyBoxManifest) != nil {
		return empty, errKit
	}
	stock, on, e := m.boot.read("")
	if e != nil || on {
		return empty, errBBBoot
	}
	p, e := bbFind(ctx, bbOriginalSpec())
	if e != nil || p.pid == 0 || !bbCheckPID(p) {
		return empty, errConflict
	}
	b, e := bbOriginal(ctx, stock)
	if e != nil {
		return empty, e
	}
	defer b.clear()
	base := baseline{Enabled: true, Installation: b.installation, Invocation: p.instance}
	if m.preserve {
		base.Daemon = b.daemon
	}
	base.Identity, base.Version, e = bbProbe(base, false, m.preserve).observe(ctx, p.pid, p.verify)
	if e != nil {
		return empty, e
	}
	if m.preserve {
		if e = base.bbCheckProfile(b.state); e != nil {
			return empty, e
		}
	}
	return base, nil
}

func (m bbMachine) backup(ctx context.Context, t transaction, stopped bool) (string, error) {
	if !runID.MatchString(t.ID) || t.Phase != switching || stopped && (!t.valid() || bbReleased(ctx) != nil || !bbGuardLive(t)) {
		return "", errConflict
	}
	link, on, e := m.boot.read(t.ID)
	if e != nil || on != stopped {
		return "", errBBBoot
	}
	b, e := bbOriginal(ctx, link)
	if e != nil {
		return "", e
	}
	defer b.clear()
	if t.Original.Installation != b.installation {
		return "", errChanged
	}
	if t.preserves() {
		if e = t.Original.bbCheckProfile(b.state); e != nil {
			return "", e
		}
	}
	dir := filepath.Join(m.dir, t.ID)
	if !stopped {
		if bbPrivateDir(dir) != nil || bbPrivateDir(dir+"/watch") != nil {
			return "", errBackup
		}
	} else if safeDir(dir, true) != nil {
		return "", errBackup
	}
	if e = bbPersist(ctx, filepath.Join(dir, bbBackupName(stopped)), b); e != nil {
		return "", e
	}
	again, e := bbOriginal(ctx, link)
	defer again.clear()
	if e != nil || again.installation != b.installation || again.sum() != b.sum() {
		return "", errChanged
	}
	if stopped && bbReleased(ctx) != nil {
		return "", errConflict
	}
	return b.sum(), nil
}

// Do not arm a stop until a different process has locked the watchdog
// directory, acknowledged readiness and verified the switching intent.
func (m bbMachine) stopOriginal(ctx context.Context, t transaction) error {
	link, e := m.intact(ctx, t, false, false)
	if e != nil {
		return e
	}
	p, e := bbFind(ctx, bbOriginalSpec())
	if e != nil || p.pid == 0 || p.instance != t.Original.Invocation || !bbCheckPID(p) {
		return errConflict
	}
	if e = bbEnsureGuard(ctx, t); e != nil {
		return e
	}
	if e = bbPinSocket(ctx, t, p); e != nil {
		return e
	}
	if e = checkTrial(ctx, m, t); e != nil {
		return e
	}
	if e = m.boot.exchange(t.ID, link, true); e != nil {
		return e
	}
	if !bbGuardLive(t) || bbBootPolicy(ctx) != nil || !bbCheckPID(p) {
		return errBBGuard
	}
	if e = checkTrial(ctx, m, t); e != nil {
		return e
	}
	if e = p.stop(ctx); e != nil {
		return e
	}
	return bbReleaseFor(ctx, t, p.instance)
}

// Verify both copies, the original boot entry and the original installation
// before every ownership change. Never replace an unknown live state file.
func (m bbMachine) intact(ctx context.Context, t transaction, expectOn bool, requireStopped bool) (string, error) {
	link, e := bbBackups(ctx, m.dir, t)
	if e != nil {
		return "", e
	}
	got, on, e := m.boot.read(t.ID)
	if e != nil || got != link || on != expectOn || bbBootPolicy(ctx) != nil {
		return "", errBBBoot
	}
	b, e := bbOriginal(ctx, link)
	defer b.clear()
	if e != nil || b.installation != t.Original.Installation || t.preserves() && b.daemon != t.Original.Daemon ||
		requireStopped && t.Stopped != "" && b.sum() != t.Stopped {
		return "", errChanged
	}
	return link, nil
}

// Only the first launch can consume a snapshot. Never open the stock store
// for writes or replay it over a Full profile that has since been updated.
func bbInitializeFull(ctx context.Context, root string, t transaction) error {
	if !t.valid() || t.Stopped == "" || t.Phase != switching || t.Invocation != "" || ctx.Err() != nil {
		return errState
	}
	dir := filepath.Join(root, t.ID, "full")
	if e := bbPrivateDir(dir); e != nil {
		return e
	}
	if !t.preserves() {
		return nil
	}
	s, e := bbLoadSnapshot(ctx, filepath.Join(root, t.ID, "stopped"), t.Stopped)
	defer s.clear()
	if e != nil || t.Original.bbCheckProfile(s.state) != nil || materializeInitialState(ctx, dir, s, t.Stopped) != nil {
		return errBackup
	}
	return nil
}

func (m bbMachine) launchCore(ctx context.Context, t transaction, initial bool) (bbProcess, error) {
	var none bbProcess
	if !t.valid() || t.Stopped == "" || initial && t.Phase != switching || !initial && t.Phase != committed || !bbGuardLive(t) {
		return none, errState
	}
	if _, e := m.intact(ctx, t, true, true); e != nil {
		return none, e
	}
	if bbCheckKit(ctx, kitDir, bbAgent, busyBoxManifest) != nil {
		return none, errKit
	}
	if bbReleaseFor(ctx, t, t.Invocation) != nil {
		return none, errConflict
	}
	if initial {
		if e := bbInitializeFull(ctx, m.dir, t); e != nil {
			return none, e
		}
		if e := checkTrial(ctx, m, t); e != nil {
			return none, e
		}
	} else if privateFullState(bbFullDir(t)) != nil {
		return none, errPersistent
	}
	if !bbGuardLive(t) || bbReleased(ctx) != nil {
		return none, errBBGuard
	}
	return bbCoreSpec(t).launch(ctx, nil)
}

// An explicit login request has already been mapped to errIdentity in a
// preserving probe. Only transient startup and local API errors may wait.
func bbTrialReady(t transaction, id identity, err error) (bool, error) {
	switch {
	case errors.Is(err, errPending):
		return !t.preserves(), nil
	case errors.Is(err, errLocal):
		return false, nil
	case err == nil && t.preserves() && id == t.Original.Identity:
		return true, nil
	default:
		return false, errIdentity
	}
}

func (m bbMachine) startFull(ctx context.Context, t transaction) (string, error) {
	p, e := m.launchCore(ctx, t, true)
	if e != nil {
		return "", e
	}
	ready, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for ready.Err() == nil {
		if e = checkTrial(ready, m, t); e != nil {
			return "", e
		}
		if !bbGuardLive(t) || p.verify() != nil {
			return "", errBBStart
		}
		if !bbMissing(socketPath) {
			// Record the new listener before deciding whether the trial is
			// acceptable. A rejected core may also leave a stale socket.
			if err := bbPinSocket(ready, t, p); err != nil {
				if !errors.Is(err, errLocal) {
					return "", err
				}
				if bbSleep(ready, 300*time.Millisecond) != nil {
					break
				}
				continue
			}
			id, _, err := bbProbe(t.Original, true, t.preserves()).observe(ready, p.pid, p.verify)
			ok, err := bbTrialReady(t, id, err)
			if err != nil {
				return "", err
			}
			if ok {
				return p.instance, bbPinSocket(ready, t, p)
			}
		}
		if bbSleep(ready, 300*time.Millisecond) != nil {
			break
		}
	}
	return "", errBBStart
}

func (m bbMachine) inspect(ctx context.Context, t transaction) (identity, error) {
	if _, on, e := m.boot.read(t.ID); e != nil || !on || !bbGuardLive(t) {
		return identity{}, errBBGuard
	}
	p, e := bbFind(ctx, bbCoreSpec(t))
	if e != nil || p.pid == 0 || p.instance != t.Invocation {
		return identity{}, errConflict
	}
	id, _, e := bbProbe(t.Original, true, t.preserves()).observe(ctx, p.pid, p.verify)
	if e == nil {
		e = bbPinSocket(ctx, t, p)
	}
	if e == nil {
		e = privateFullState(bbFullDir(t))
	}
	return id, e
}

func (m bbMachine) enableFull(ctx context.Context, t transaction) error {
	if t.Phase != committing || !bbGuardLive(t) || privateFullState(bbFullDir(t)) != nil {
		return errState
	}
	if bbCheckKit(ctx, kitDir, bbAgent, busyBoxManifest) != nil {
		return errKit
	}
	_, e := m.intact(ctx, t, true, true)
	return e
}

func (m bbMachine) prepareRevert(ctx context.Context, t transaction) error {
	if t.Phase != committed {
		return errState
	}
	if _, e := m.intact(ctx, t, true, true); e != nil {
		return e
	}
	return bbEnsureGuard(ctx, t)
}

func (m bbMachine) restore(ctx context.Context, t transaction) error {
	if t.Phase != recovering {
		return errState
	}
	p, e := bbFind(ctx, bbCoreSpec(t), bbOriginalSpec())
	if e != nil {
		return e
	}
	already := p.pid != 0 && p.spec.path == bbStock
	_, on, e := m.boot.read(t.ID)
	if e != nil {
		return e
	}
	link, e := m.intact(ctx, t, on, !already)
	if e != nil {
		return e
	}
	if e = bbStopWriter(ctx, t); e != nil {
		return e
	}
	if !already {
		released := t.Invocation
		if released == "" {
			released = t.Original.Invocation
		}
		if p.pid != 0 {
			if !on || t.Stopped == "" || t.Invocation != "" && t.Invocation != p.instance {
				return errConflict
			}
			released = p.instance
			if e = p.stop(ctx); e != nil {
				return e
			}
		}
		if e = bbReleaseFor(ctx, t, released); e != nil {
			return e
		}
		// Keep the watchdog boot entry until the original has actually
		// recovered. A power loss during restoration must resume recovery.
		if e = bbStartOriginal(ctx); e != nil {
			return e
		}
	}
	ready, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	for ready.Err() == nil {
		p, e = bbFind(ready, bbOriginalSpec())
		if e != nil {
			return e
		}
		if p.pid > 0 && bbCheckPID(p) {
			id, v, err := bbProbe(t.Original, false, t.preserves()).observe(ready, p.pid, p.verify)
			if err == nil {
				if v != t.Original.Version || id != t.Original.Identity {
					return errIdentity
				}
				// The launch script has run since the last installation check.
				// Bind the live pair again before releasing the recovery hook.
				if _, err = m.intact(ready, t, on, false); err != nil || p.verify() != nil || !bbCheckPID(p) {
					return errChanged
				}
				return m.boot.exchange(t.ID, link, false)
			}
			if errors.Is(err, errVersion) || errors.Is(err, errPreserve) {
				return errChanged
			}
		}
		if bbSleep(ready, time.Second) != nil {
			break
		}
	}
	return errRestore
}

// Only the reviewed start branch may run. Its stop branch is never invoked.
func bbStartOriginal(ctx context.Context) error {
	if !bbMissing(bbStockPID) {
		data, e := readFile(bbStockPID, true, 32)
		if e != nil || !bbVacantPID(data) {
			return errConflict
		}
	}
	if e := bbReleased(ctx); e != nil {
		return e
	}
	if got, e := fileHash(ctx, bbInit+"/tailscale", true); e != nil || got != bbScriptHash {
		return errBBBoot
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c := bbSpec{path: bbInit + "/tailscale", args: []string{"start"}}.command(ctx)
	if c.Run() != nil {
		return errRestore
	}
	return ctx.Err()
}

func bbVacantPID(data []byte) bool {
	id := strings.TrimSpace(string(data))
	pid, err := strconv.Atoi(id)
	return err == nil && pid > 1 && strconv.Itoa(pid) == id && bbMissing("/proc/"+id)
}
