//go:build linux && amd64 && integration && migrationlab

package main

// These tests require an isolated container, a private root-owned tmpfs and
// no host mounts other than the test executable. They never invoke systemctl,
// read a host identity or open a real daemon's socket.

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func labDir(t *testing.T) string {
	t.Helper()
	if os.Getuid() != 0 || os.TempDir() != "/lab" || safeDir("/lab", true) != nil {
		t.Fatal("use the isolated migration lab with a root-owned mode 0700 tmpfs at /lab")
	}
	dir := t.TempDir()
	if os.Chmod(dir, 0700) != nil || safeDir(dir, true) != nil {
		t.Fatal("unsafe fixture directory")
	}
	return dir
}

func TestLinuxLockContention(t *testing.T) {
	j := journal{labDir(t)}
	owner, err := j.lock()
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 12)
	for range cap(results) {
		go func() {
			f, err := j.lock()
			if err == nil {
				err = closeFile(f)
			}
			results <- err
		}()
	}
	for range cap(results) {
		if !errors.Is(<-results, errBusy) {
			t.Fatal("overlapping transaction")
		}
	}
	if closeFile(owner) != nil {
		t.Fatal("unlock")
	}
	next, err := j.lock()
	if err != nil || closeFile(next) != nil {
		t.Fatal("cannot recover lock", err)
	}
}

func TestLinuxSameDeviceInitialState(t *testing.T) {
	dir := labDir(t)
	b := snapshot{state: []byte("{\"_machinekey\":\"placeholder\"}"), defaults: []byte("default"), unit: []byte("unit")}
	if err := materializeInitialState(t.Context(), dir, b, hash(nil)); !errors.Is(err, errChanged) {
		t.Fatal("unverified snapshot accepted")
	}
	c, cancel := context.WithCancel(t.Context())
	cancel()
	if materializeInitialState(c, dir, b, b.sum()) == nil {
		t.Fatal("canceled snapshot written")
	}
	if err := materializeInitialState(t.Context(), dir, b, b.sum()); err != nil {
		t.Fatal(err)
	}
	if err := privateFullState(dir); err != nil {
		t.Fatal(err)
	}
	if err := materializeInitialState(t.Context(), dir, b, b.sum()); err == nil {
		t.Fatal("overwrote existing state")
	}
	other := labDir(t)
	if err := os.Symlink(filepath.Join(dir, "tailscaled.state"), filepath.Join(other, "tailscaled.state")); err != nil {
		t.Fatal(err)
	}
	if err := materializeInitialState(t.Context(), other, b, b.sum()); err == nil {
		t.Fatal("followed link")
	}
	got, err := os.ReadFile(filepath.Join(dir, "tailscaled.state"))
	if err != nil || !bytes.Equal(got, b.state) {
		t.Fatal("state contents changed")
	}
	sealed := snapshot{state: []byte("{\"data\":\"test\"}")}
	if err := materializeInitialState(t.Context(), labDir(t), sealed, sealed.sum()); err == nil {
		t.Fatal("sealed state accepted")
	}
}

func TestLinuxNewIdentityNeedsPrivateState(t *testing.T) {
	dir := labDir(t)
	if persistentDir(dir) == nil {
		t.Fatal("tmpfs must not hold the real migration journal")
	}
	if privateFullState(dir) == nil {
		t.Fatal("accepted missing state")
	}
	state := filepath.Join(dir, "tailscaled.state")
	if err := os.WriteFile(state, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if privateFullState(dir) == nil {
		t.Fatal("accepted empty state")
	}
	if err := os.WriteFile(state, []byte("opaque test data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := privateFullState(dir); err != nil {
		t.Fatal(err)
	}
	if os.Chmod(state, 0644) != nil || privateFullState(dir) == nil {
		t.Fatal("accepted public state")
	}
}

func TestLinuxPrivateBackupAndNoLinks(t *testing.T) {
	ctx := t.Context()
	base := labDir(t)
	dest := filepath.Join(base, "before")
	b := snapshot{state: []byte(`{"_machinekey":"fixture"}`), defaults: []byte("fixture settings"), unit: []byte("stub unit")}
	if b.persist(ctx, dest) != nil || b.persist(ctx, dest) == nil {
		t.Fatal("private exclusive backup")
	}
	path := filepath.Join(dest, "tailscaled.state")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private mode")
	}
	got, err := readFile(path, true, 512)
	if err != nil || !bytes.Equal(got, b.state) {
		t.Fatal("backup mismatch")
	}
	if sum, err := fileHash(ctx, path, false); err != nil || sum != hash(b.state) {
		t.Fatal("checksum")
	}
	if _, err = readFile(path, true, 1); err == nil {
		t.Fatal("read beyond limit")
	}
	if os.Chmod(path, 0644) != nil {
		t.Fatal("fixture mode")
	}
	if _, err = readFile(path, true, 512); err == nil {
		t.Fatal("world-readable backup")
	}
	if os.Chmod(path, 0600) != nil {
		t.Fatal("fixture mode")
	}
	link := filepath.Join(base, "redirect")
	if os.Symlink(path, link) != nil {
		t.Fatal("fixture symlink")
	}
	if _, err = readFile(link, true, 512); err == nil {
		t.Fatal("followed a file link")
	}
	if os.Symlink(dest, link+"dir") != nil || safeDir(link+"dir", true) == nil {
		t.Fatal("followed directory link")
	}
	if os.Link(path, link+"hard") != nil {
		t.Fatal("fixture hard link")
	}
	if _, err = readFile(path, true, 512); err == nil {
		t.Fatal("accepted hard link")
	}
	if os.Chmod(base, 0777) != nil || safeDir(dest, true) == nil {
		t.Fatal("untrusted ancestor")
	}
}

func TestLinuxJournalRejectsPartialData(t *testing.T) {
	j := journal{labDir(t)}
	l := newLab()
	l.must(t, "begin")
	if empty, err := j.load(); err != nil || empty.ID != "" {
		t.Fatal("first run")
	}
	if err := j.save(l.disk); err != nil {
		t.Fatal(err)
	}
	bad := l.disk
	bad.Schema++
	if j.save(bad) == nil {
		t.Fatal("unknown schema")
	}
	if err := os.WriteFile(filepath.Join(j.dir, ".pending-failed"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := j.load(); err != nil || got != l.disk {
		t.Fatal("bad write replaced journal")
	}
	l.must(t, "verify")
	if err := j.save(l.disk); err != nil {
		t.Fatal(err)
	}
	if got, err := j.load(); err != nil || got != l.disk {
		t.Fatal("durable second phase")
	}
	path := filepath.Join(j.dir, journalName)
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := j.load(); !errors.Is(err, errInvalid) {
		t.Fatal("acted on truncated record")
	}
}

func TestLinuxLocalSocketOwner(t *testing.T) {
	path := filepath.Join(labDir(t), "api")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := connectLocal(ctx, path, os.Getpid()+1000); !errors.Is(err, errIdentity) {
		t.Fatal("wrong daemon accepted")
	}
	c, err := connectLocal(ctx, path, os.Getpid())
	if err != nil || c.Close() != nil {
		t.Fatal("correct daemon refused")
	}
}

type diskMachine struct {
	*lab
	journal journal
	units   services
}

func (m diskMachine) save(tx transaction) error {
	if err := m.journal.save(tx); err != nil {
		return err
	}
	// Interruptions here must see an actual synchronized journal. Distinguish
	// the two writes to each provisional phase without guessing their order.
	if tx.Phase == switching && tx.Stopped != "" {
		return m.event("sealed")
	}
	if tx.Phase == waiting && tx.Candidate != "" {
		return m.event("pinned")
	}
	return m.event("saved " + tx.Phase)
}

func (m diskMachine) backup(ctx context.Context, tx transaction, stopped bool) (string, error) {
	phase := "before"
	if stopped {
		phase = "stopped"
	}
	b := snapshot{state: []byte("synthetic-" + phase), defaults: []byte("settings"), unit: []byte("unit")}
	root := filepath.Join(m.journal.dir, tx.ID)
	if !stopped {
		if err := os.Mkdir(root, 0700); err != nil {
			return "", err
		}
	}
	return b.sum(), b.persist(ctx, filepath.Join(root, phase))
}
func (m diskMachine) stopOriginal(ctx context.Context, tx transaction) error {
	if err := m.units.duringTrial(m, tx).stopOriginal(ctx, tx); err != nil {
		return err
	}
	return m.event("masked")
}
func (m diskMachine) startFull(ctx context.Context, tx transaction) (string, error) {
	inv, err := m.units.duringTrial(m, tx).startFull(ctx, tx)
	if err != nil {
		return "", err
	}
	return inv, m.event("started")
}
func (m diskMachine) enableFull(ctx context.Context, tx transaction) error {
	if err := m.journal.verifyBackups(ctx, tx); err != nil {
		return err
	}
	if err := m.units.duringTrial(m, tx).enableFull(ctx, tx); err != nil {
		return err
	}
	return m.event("enabled")
}
func (m diskMachine) restore(ctx context.Context, tx transaction) error {
	if err := m.units.stopNew(ctx); err != nil {
		return err
	}
	_, err := m.units.restartOriginal(ctx, tx.Original.Enabled)
	return err
}
func (m diskMachine) step(ctx context.Context, action string) (err error) {
	lock, err := m.journal.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeFile(lock)) }()
	tx, err := m.journal.load()
	if err != nil {
		return err
	}
	return execute(ctx, m, &tx, command{action: action, id: tx.ID, expected: demoNode})
}

func TestLinuxBackupCorruptionBlocksCommit(t *testing.T) {
	for _, phase := range []string{"before", "stopped"} {
		s := serviceLab(true)
		m := diskMachine{newLab(), journal{labDir(t)}, services{s.invoke}}
		for _, action := range []string{"begin", "verify"} {
			if err := m.step(t.Context(), action); err != nil {
				t.Fatal(err)
			}
		}
		tx, err := m.journal.load()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m.journal.dir, tx.ID, phase, "tailscaled.state"), []byte("corrupt"), 0600); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(m.step(t.Context(), "confirm"), errBackup) || !s.units[original].running() || slices.Contains(s.calls, "enable "+core) {
			t.Fatal("changed backup did not prevent confirmation")
		}
	}
}

// Discard the caller's in-memory state after a simulated interruption.
// The recovery invocation uses only the on-disk journal and observed units.
func TestLinuxRecoveryFromDurableRecord(t *testing.T) {
	for _, point := range []string{"masked", "started", "enabled", "expired", "reboot", "wrong identity", "stop failed", "accepted"} {
		t.Run(point, func(t *testing.T) {
			s := serviceLab(true)
			m := diskMachine{newLab(), journal{labDir(t)}, services{s.invoke}}
			m.hook = func(step string) {
				if step == point {
					panic(errInjected)
				}
			}
			var interrupted any
			func() {
				defer func() { interrupted = recover() }()
				if err := m.step(t.Context(), "begin"); err != nil {
					t.Fatal(err)
				}
				if point == "enabled" || point == "accepted" {
					if err := m.step(t.Context(), "verify"); err != nil {
						t.Fatal(err)
					}
					if err := m.step(t.Context(), "confirm"); err != nil {
						t.Fatal(err)
					}
				}
			}()
			switch point {
			case "masked", "started", "enabled":
				if interrupted != errInjected {
					t.Fatal("fixture did not interrupt transition")
				}
			default:
				if interrupted != nil {
					t.Fatal("unexpected interruption")
				}
			}
			fresh := diskMachine{newLab(), m.journal, services{s.invoke}}
			switch point {
			case "expired", "accepted", "stop failed":
				fresh.at.Uptime += window
			case "reboot":
				fresh.at.Boot = hash([]byte("changed boot"))
			case "wrong identity":
				fresh.live.Network = hash([]byte("another network"))
			}
			if point == "stop failed" {
				s.block = "stop " + core
			}
			err := fresh.step(t.Context(), "watch")
			if point == "stop failed" {
				if !errors.Is(err, errRestore) || !s.units[original].masked() {
					t.Fatal("unsafe recovery")
				}
				s.block = ""
				err = fresh.step(t.Context(), "watch")
			}
			if err != nil && !errors.Is(err, errExpired) && !errors.Is(err, errIdentity) {
				t.Fatal(err)
			}
			got, err := fresh.journal.load()
			if err != nil {
				t.Fatal(err)
			}
			if point == "accepted" {
				if !s.units[core].running() || !s.units[original].masked() || got.Phase != committed {
					t.Fatal("confirmed service disturbed")
				}
				return
			}
			if !s.units[original].running() || s.units[original].enabled != "enabled" || !s.units[core].stopped() || s.units[core].enabled != "disabled" || got.Phase != restored || !slices.Contains(s.calls, "start "+original) {
				t.Fatal("failed recovery", got.Phase, s.calls)
			}
		})
	}
}
