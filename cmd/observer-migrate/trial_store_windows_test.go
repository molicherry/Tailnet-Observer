//go:build windows && amd64 && integration && migrationlab

// This experiment only owns fresh directories under testing.T.TempDir. The
// records contain synthetic service slots and anonymous transaction metadata.
// Never connect the fixture to SCM or to a real Tailscale state directory.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

type trialStore struct{ dir string }

const (
	journalFile = "transaction.json"
	serviceFile = "slot.json"
	beforeFile  = "original.fixture"
	afterFile   = "stopped.fixture"
)

func newTrialStore(parent string) (trialStore, error) {
	target := filepath.Join(parent, "synthetic-handoff")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return trialStore{}, errInvalid
	}
	sid := user.User.Sid.String()
	descriptor, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return trialStore{}, errInvalid
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: descriptor}
	sa.Length = uint32(unsafe.Sizeof(sa))
	name, err := windows.UTF16PtrFromString(target)
	if err != nil || windows.CreateDirectory(name, &sa) != nil {
		return trialStore{}, errInvalid
	}
	return trialStore{dir: target}, nil
}

// No sharing. A failed second open is evidence only for an actual sharing
// violation. An unrelated file-system error must fail the experiment.
func (d trialStore) lock() (*os.File, error) {
	path := filepath.Join(d.dir, "writer.lock")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, errInvalid
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func validTrialFile(name string) bool {
	switch name {
	case journalFile, serviceFile, beforeFile, afterFile:
		return true
	}
	return false
}

func (d trialStore) read(name string) ([]byte, error) {
	if !validTrialFile(name) {
		return nil, errInvalid
	}
	f, err := os.OpenInRoot(d.dir, name)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, 8193))
	if errors.Join(err, f.Close()) != nil || len(data) == 0 || len(data) > 8192 {
		return nil, errInvalid
	}
	return data, nil
}

func (d trialStore) write(name string, data []byte) (err error) {
	if !validTrialFile(name) || len(data) == 0 || len(data) > 8192 {
		return errInvalid
	}
	f, err := os.CreateTemp(d.dir, "pending-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(f.Name()))
		}
	}()
	n, writeErr := f.Write(data)
	if e := errors.Join(writeErr, f.Sync(), f.Close()); e != nil || n != len(data) {
		return errors.Join(errInvalid, e)
	}
	src, err := windows.UTF16PtrFromString(f.Name())
	if err != nil {
		return errInvalid
	}
	dst, err := windows.UTF16PtrFromString(filepath.Join(d.dir, name))
	if err != nil {
		return errInvalid
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if name == serviceFile || name == journalFile {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	if err := windows.MoveFileEx(src, dst, flags); err != nil {
		return err
	}
	check, err := d.read(name)
	if err != nil || !bytes.Equal(data, check) {
		return errInvalid
	}
	return nil
}

func (d trialStore) load() (transaction, error) {
	raw, err := d.read(journalFile)
	if err != nil {
		return transaction{}, err
	}
	return decodeJournal(raw)
}

type trialSlot struct {
	Image   string
	Store   string
	Startup string
	Running bool
}

func (s trialSlot) valid() bool {
	paired := s.Image == "original" && s.Store == "original" || s.Image == "full" && s.Store == "isolated"
	return paired && (s.Startup == "automatic" || s.Startup == "manual" || s.Startup == "disabled")
}

func (d trialStore) state() (trialSlot, error) {
	data, err := d.read(serviceFile)
	var s trialSlot
	if err != nil || json.Unmarshal(data, &s) != nil || !s.valid() {
		return trialSlot{}, errInvalid
	}
	want, err := json.Marshal(s)
	if err != nil || !bytes.Equal(want, data) {
		return trialSlot{}, errInvalid
	}
	return s, nil
}

func (d trialStore) putSlot(s trialSlot) error {
	if !s.valid() {
		return errInvalid
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return d.write(serviceFile, data)
}

func trialStartup(auto bool) string {
	if auto {
		return "automatic"
	}
	return "manual"
}

func originalSlot(auto bool) trialSlot {
	return trialSlot{"original", "original", trialStartup(auto), true}
}

// One named service slot, never two simultaneously running cores. Simulated
// backups are immutable, scoped to one run and do not contain a credential.
type windowsTrial struct {
	*lab
	store trialStore
	cut   func(string)
}

func (m *windowsTrial) checkpoint(point string) {
	if m.cut != nil {
		m.cut(point)
	}
}

func (m *windowsTrial) save(tx transaction) error {
	if !tx.valid() {
		return errInvalid
	}
	data, err := json.Marshal(tx)
	if err != nil {
		return err
	}
	if err = m.store.write(journalFile, data); err != nil {
		return err
	}
	m.disk = tx
	point := "saved-" + tx.Phase
	if tx.Phase == switching && tx.Stopped != "" {
		point += "-stopped"
	}
	m.checkpoint(point)
	return nil
}

func fixtureSnapshot(tx transaction, stopped bool) []byte {
	return []byte(fmt.Sprintf("synthetic\nv1\n%s\n%s\n%t\n%t\n", tx.ID, tx.Original.Installation, tx.Original.Enabled, stopped))
}

func (m *windowsTrial) checkBackups(tx transaction) error {
	for _, c := range []struct {
		name, digest string
		stopped      bool
	}{{beforeFile, tx.Before, false}, {afterFile, tx.Stopped, true}} {
		if c.stopped && tx.Stopped == "" {
			continue
		}
		data, err := m.store.read(c.name)
		if err != nil || !bytes.Equal(data, fixtureSnapshot(tx, c.stopped)) || hash(data) != c.digest {
			return errInvalid
		}
	}
	return nil
}

func (m *windowsTrial) backup(ctx context.Context, tx transaction, stopped bool) (string, error) {
	s, err := m.store.state()
	if err != nil || ctx.Err() != nil || s.Image != "original" || s.Running == stopped {
		return "", errInvalid
	}
	name := beforeFile
	if stopped {
		if s.Startup != "disabled" {
			return "", errInvalid
		}
		name = afterFile
	}
	data := fixtureSnapshot(tx, stopped)
	if err := m.store.write(name, data); err != nil {
		return "", err
	}
	if stopped {
		m.checkpoint("second-copy")
	}
	return hash(data), nil
}

func (m *windowsTrial) preflight(ctx context.Context) (baseline, error) {
	s, err := m.store.state()
	if err != nil || ctx.Err() != nil || s != originalSlot(m.base.Enabled) {
		return baseline{}, errState
	}
	return m.base, nil
}

func (m *windowsTrial) transition(ctx context.Context, from, to trialSlot, point string) error {
	current, err := m.store.state()
	if err != nil || ctx.Err() != nil || current != from {
		return errState
	}
	if current.Image != to.Image && (current.Running || to.Running || current.Startup != "disabled") {
		return errState
	}
	if err := m.store.putSlot(to); err != nil {
		return err
	}
	m.mutations++
	m.checkpoint(point)
	return nil
}

func (m *windowsTrial) stopOriginal(ctx context.Context, tx transaction) error {
	if tx.Phase != switching || m.checkBackups(tx) != nil {
		return errInvalid
	}
	current := originalSlot(tx.Original.Enabled)
	disabled := trialSlot{"original", "original", "disabled", true}
	if err := m.transition(ctx, current, disabled, "disabled"); err != nil {
		return err
	}
	return m.transition(ctx, disabled, trialSlot{"original", "original", "disabled", false}, "stopped")
}

func (m *windowsTrial) startFull(ctx context.Context, tx transaction) (string, error) {
	if tx.Stopped == "" || m.checkBackups(tx) != nil {
		return "", errInvalid
	}
	stopped := trialSlot{"original", "original", "disabled", false}
	candidate := trialSlot{"full", "isolated", "manual", false}
	if err := m.transition(ctx, stopped, candidate, "bound"); err != nil {
		return "", err
	}
	live := candidate
	live.Running = true
	if err := m.transition(ctx, candidate, live, "started"); err != nil {
		return "", err
	}
	return demoRun, nil
}

func (m *windowsTrial) inspect(ctx context.Context, tx transaction) (identity, error) {
	s, err := m.store.state()
	if err != nil || ctx.Err() != nil || s.Image != "full" || !s.Running || m.checkBackups(tx) != nil {
		return identity{}, errInvalid
	}
	return m.lab.inspect(ctx, tx)
}

func (m *windowsTrial) enableFull(ctx context.Context, tx transaction) error {
	if tx.Phase != committing || m.disk != tx {
		return errState
	}
	before := trialSlot{"full", "isolated", "manual", true}
	after := before
	after.Startup = trialStartup(tx.Original.Enabled)
	return m.transition(ctx, before, after, "startup")
}

func (m *windowsTrial) prepareRevert(ctx context.Context, tx transaction) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return m.checkBackups(tx)
}

func (m *windowsTrial) restore(ctx context.Context, tx transaction) error {
	if tx.Phase != recovering || m.checkBackups(tx) != nil {
		return errRestore
	}
	s, err := m.store.state()
	if err != nil {
		return errRestore
	}
	if s.Image == "full" {
		if tx.Stopped == "" {
			return errRestore
		}
		held := trialSlot{"full", "isolated", "disabled", false}
		if err = m.transition(ctx, s, held, "restoring"); err != nil {
			return err
		}
		s = trialSlot{"original", "original", "disabled", false}
		if err = m.transition(ctx, held, s, "rebound"); err != nil {
			return err
		}
	}
	original := originalSlot(tx.Original.Enabled)
	if s != original {
		if err = m.transition(ctx, s, original, "resumed"); err != nil {
			return err
		}
	}
	if actual, e := m.store.state(); e != nil || actual != original {
		return errRestore
	}
	return nil
}

func (m *windowsTrial) step(ctx context.Context, action string) error {
	tx, err := m.store.load()
	if err != nil && !(action == "begin" && errors.Is(err, os.ErrNotExist)) {
		return errInvalid
	}
	m.disk = tx
	return execute(ctx, m, &tx, command{action: action, id: tx.ID, expected: demoNode})
}
