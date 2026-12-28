package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

func restoredFixture(t *testing.T) (*mockWindows, winRecord, *winMachine) {
	t.Helper()
	h := syntheticWindows(t, true)
	h.sameDevice()
	h.base.Version = "1.106.6"
	h.must(t, "begin", awaitingIdentity)
	tx := h.must(t, "rollback", restored)
	r, err := h.vault.load()
	if err != nil || tx != r.Trial {
		t.Fatal("missing restored record", err)
	}
	h.raw = []byte(syntheticUpdated)
	m := &winMachine{host: h, vault: h.vault, preserve: true, kit: r.Kit, daemon: r.Trial.Original.Daemon}
	return h, r, m
}

func TestRestored25dProofIsReadOnly(t *testing.T) {
	h, r, m := restoredFixture(t)
	// A real failed first identity check has no recorded candidate.
	r.Trial.Candidate = ""
	if err := h.vault.save(r); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{winWizardLock, winHeartbeat} {
		f, err := h.vault.open(name, windows.GENERIC_WRITE, 0, windows.CREATE_NEW)
		if err != nil || f.Close() != nil {
			t.Fatal("fixture", err)
		}
	}
	before := snapshotClosedTrial(t, h.vault)
	events := len(h.transitions)
	var pins windowsfull.TrialLock
	p := windowsfull.TrialPaths{Private: h.vault.dir}
	if !windowsfull.RestoredInventory(t.Context(), p.Private, r.Trial.ID) ||
		pins.PinRestoredBackups(t.Context(), p, h.vault.access.principal, r.Trial.ID) != nil {
		t.Fatal("valid sealed set refused")
	}
	t.Cleanup(func() {
		if err := pins.Close(); err != nil {
			t.Error(err)
		}
	})
	writer, err := h.vault.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := m.verifyRestored(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if err := h.vault.save(r); err == nil {
		t.Fatal("journal replaced under pin")
	}
	if err := os.Remove(filepath.Join(p.Private, r.Trial.ID+".closed")); err == nil {
		t.Fatal("closed receipt deleted under pin")
	}
	if len(h.transitions) != events || h.restored != 0 || string(h.raw) != syntheticUpdated {
		t.Fatal("proof changed the original service or identity")
	}
	for name, b := range before {
		if name == winLock {
			continue
		}
		data, err := os.ReadFile(filepath.Join(h.vault.dir, name))
		if err != nil || !bytes.Equal(b, data) {
			t.Fatal("proof modified recovery evidence")
		}
	}
}

func snapshotClosedTrial(t *testing.T, v winVault) map[string][]byte {
	t.Helper()
	names, err := os.ReadDir(v.dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(v.dir, n.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[n.Name()] = b
	}
	return files
}

func TestRestored25dRejectsChanges(t *testing.T) {
	for _, name := range []string{"before", "stopped", "truncated", "receipt", "open", "identity", "device", "addresses", "policy", "tailnet", "stopped-service", "running-full", "version", "kit", "automatic", "invalid-state", "journal", "canceled"} {
		t.Run(name, func(t *testing.T) {
			h, r, m := restoredFixture(t)
			events := len(h.transitions)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			id := r.Trial.ID
			var err error
			switch name {
			case "before", "stopped":
				path := winBackupName(id, name == "stopped")
				err = os.Remove(filepath.Join(h.vault.dir, path))
				if err == nil {
					err = h.vault.sealed(path, []byte(syntheticUpdated), false)
				}
			case "truncated":
				err = os.Truncate(filepath.Join(h.vault.dir, id+".closed"), 1)
			case "receipt":
				path := filepath.Join(h.vault.dir, id+".closed")
				b, e := os.ReadFile(path)
				if e != nil {
					t.Fatal(e)
				}
				b[15] ^= 1
				err = os.WriteFile(path, b, 0600)
			case "open":
				err = h.vault.write(id+".handoff", []byte("open"), false)
			case "identity":
				h.base.Identity.Node = hash([]byte("another node"))
			case "device":
				h.base.Identity.Device = hash([]byte("another device"))
			case "addresses":
				h.base.Identity.Addresses = hash([]byte("another address set"))
			case "policy":
				h.base.Identity.Policy.Unattended = false
			case "tailnet":
				h.base.Identity.Network = hash([]byte("another network"))
			case "stopped-service":
				h.u.running = false
				h.u.instance = ""
			case "running-full":
				h.u.full = true
			case "version":
				h.base.Version = "1.106.4"
			case "kit":
				h.kitSum = hash([]byte("another build"))
			case "automatic":
				h.u.automatic = !h.u.automatic
			case "invalid-state":
				h.raw = []byte("{}")
			case "journal":
				changed := r
				changed.Trial.Attempts = 1
				err = h.vault.save(changed)
			case "canceled":
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := m.verifyRestored(ctx, r); err == nil || len(h.transitions) != events {
				t.Fatal("unsafe or mutating proof")
			}
		})
	}
	h, r, m := restoredFixture(t)
	for _, phase := range []string{"", switching, recovering, rescue, waiting, awaitingIdentity, verified, committing, committed} {
		changed := r
		changed.Trial.Phase = phase
		if err := m.verifyRestored(t.Context(), changed); !errors.Is(err, errState) {
			t.Fatal("accepted non-restored state", phase, err)
		}
	}
	h.checkOriginal(t)
}

func TestRestored25dArchiveOnlyAtConfirmedBegin(t *testing.T) {
	h, r, m := restoredFixture(t)
	m.predecessor = &r
	tx := r.Trial
	before := snapshotClosedTrial(t, h.vault)
	archive := filepath.Join(h.vault.dir, tx.ID+".restored")
	if err := execute(t.Context(), m, &tx, command{action: "plan", preserve: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(archive); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("plan created an archive")
	}
	if err := execute(t.Context(), m, &tx, command{action: "begin", preserve: true}); err != nil || tx.Phase != awaitingIdentity || tx.ID == r.Trial.ID {
		t.Fatal("new trial", err)
	}
	data, err := os.ReadFile(archive)
	if err != nil || !bytes.Equal(data, before[winJournal]) {
		t.Fatal("did not preserve the sealed record")
	}
	for name, raw := range before {
		if name == winJournal {
			continue
		}
		b, err := os.ReadFile(filepath.Join(h.vault.dir, name))
		if err != nil || !bytes.Equal(raw, b) {
			t.Fatal("modified earlier artifacts")
		}
	}
	h.must(t, "rollback", restored)
	h.checkOriginal(t)
}

func TestRestored25dArchiveNeverClobbers(t *testing.T) {
	h, r, m := restoredFixture(t)
	d := h.vault
	ctx := t.Context()
	for range 2 {
		if err := d.archiveRestored(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(d.dir, r.Trial.ID+".restored")
	if err := os.WriteFile(path, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	m.predecessor = &r
	tx := r.Trial
	events := len(h.transitions)
	if err := execute(ctx, m, &tx, command{action: "begin", preserve: true}); err == nil || len(h.transitions) != events {
		t.Fatal("began with occupied archive")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "occupied" {
		t.Fatal("archive overwritten")
	}
	if actual, err := d.load(); err != nil || actual != r {
		t.Fatal("lost preceding record")
	}
	r.Trial.ID = strings.Repeat("0", 32)
	if err := d.archiveRestored(ctx, r); err == nil {
		t.Fatal("archived a different transaction")
	}
}
