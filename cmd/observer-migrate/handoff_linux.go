//go:build linux && amd64

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Neither path is an argument to the public operator. This is the only write
// of an original snapshot into an empty, separate, same-host VPN directory.
// A partial file remains private for inspection and is never overwritten.
func materializeInitialState(ctx context.Context, dir string, b snapshot, stopped string) error {
	if ctx.Err() != nil || !fileStore(b.state) || b.sum() != stopped || safeDir(dir, true) != nil {
		return errChanged
	}
	target := filepath.Join(dir, "tailscaled.state")
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
	if err != nil || writeSync(f, b.state) != nil || syncDir(dir) != nil {
		return errBackup
	}
	got, err := readFile(target, true, stateLimit)
	defer clear(got)
	if err != nil || !bytes.Equal(got, b.state) {
		return errBackup
	}
	return ctx.Err()
}

func (m linuxHost) stageSameDevice(ctx context.Context, t transaction) error {
	if !t.valid() || t.Schema != linuxPreserveSchema || t.Phase != switching || t.Stopped == "" ||
		m.masked(ctx) != nil || m.verifyBackups(ctx, t) != nil {
		return errBackup
	}
	b, err := originalFiles(ctx)
	if err != nil {
		return err
	}
	defer b.clear()
	h, err := fileHash(ctx, oldBinary, true)
	if err != nil || h != t.Original.Daemon || b.installation != t.Original.Installation || b.sum() != t.Stopped {
		return errChanged
	}
	if err = checkTrial(ctx, m, t); err != nil {
		return err
	}
	if freshDir() != nil || released(ctx) != nil {
		return errConflict
	}
	return materializeInitialState(ctx, newDir, b, t.Stopped)
}

// ExecStartPre runs inside systemd, separately from the operator. The operator
// still holds the lock for the first start. Never revive the retired clone
// after rollback, while recovering, or by rebooting during an unconfirmed trial.
func (m linuxHost) guardStart(ctx context.Context) error {
	if missing(m.dir) {
		if !missing(oldDir) || !missing(oldBinary) {
			return errConflict
		}
		return nil
	}
	if persistentDir(m.dir) != nil {
		return errPersistent
	}
	t, err := m.load()
	if err != nil || !t.valid() || m.masked(ctx) != nil {
		return errConflict
	}
	if t.Phase == committed {
		return privateFullState(newDir)
	}
	if t.Phase != switching || t.Invocation != "" || t.Stopped == "" || checkTrial(ctx, m, t) != nil {
		return errState
	}
	lock, lockErr := m.lock()
	if lockErr == nil {
		return errors.Join(errState, closeFile(lock))
	}
	if !errors.Is(lockErr, errBusy) {
		return errHost
	}
	if !t.preserves() {
		return freshDir()
	}
	b, err := originalFiles(ctx)
	if err != nil {
		return err
	}
	defer b.clear()
	state, err := readFile(newDir+"/tailscaled.state", true, stateLimit)
	defer clear(state)
	if err != nil || b.installation != t.Original.Installation || b.sum() != t.Stopped || !bytes.Equal(state, b.state) {
		return errChanged
	}
	return checkTrial(ctx, m, t)
}
