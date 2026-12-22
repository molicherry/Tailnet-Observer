//go:build windows && amd64 && integration && migrationlab

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func closeTrial(t *testing.T, f *os.File) {
	t.Helper()
	if err := f.Close(); err != nil {
		t.Error("test writer close")
	}
}

func startTrial(t *testing.T, parent string, enabled bool) *windowsTrial {
	t.Helper()
	d, err := newTrialStore(parent)
	if err != nil {
		t.Fatal("create isolated test directory")
	}
	l := newLab()
	l.base.Enabled = enabled
	if err = d.putSlot(originalSlot(enabled)); err != nil {
		t.Fatal("create simulated service slot")
	}
	return &windowsTrial{lab: l, store: d}
}

func takeTrial(t *testing.T, d trialStore) *os.File {
	t.Helper()
	f, err := d.lock()
	if err != nil {
		t.Fatal("claim synthetic migration")
	}
	return f
}

func runTrialChild(t *testing.T, point string) {
	parent, err := os.Getwd()
	if err != nil || !filepath.IsAbs(parent) {
		t.Fatal("working directory unavailable")
	}
	m := startTrial(t, parent, os.Getenv("OBSERVER_TRIAL_AUTO") == "true")
	defer closeTrial(t, takeTrial(t, m.store))
	m.cut = func(name string) {
		if point != name {
			return
		}
		if n, err := os.Stdout.Write([]byte{'!'}); n != 1 || err != nil {
			t.Fatal("signal parent")
		}
		var b [1]byte
		if n, err := os.Stdin.Read(b[:]); !errors.Is(err, io.EOF) || n != 0 {
			t.Fatal("unexpected input")
		}
		t.Fatal("uninterrupted child")
	}
	for _, action := range []string{"begin", "verify", "confirm", "rollback"} {
		if err := m.step(t.Context(), action); err != nil {
			t.Fatalf("fixture failed at %s", action)
		}
		if action == "verify" {
			m.checkpoint("verified")
		}
	}
	t.Fatal("fixture did not reach interruption")
}

func interruptTrial(t *testing.T, point string, enabled bool) trialStore {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		t.Fatal("test program missing")
	}
	parent := t.TempDir()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestWindowsMigrationInterrupt$", "-test.count=1")
	cmd.Dir = parent
	cmd.Env = []string{"GOMAXPROCS=2", "OBSERVER_TRIAL_POINT=" + point, fmt.Sprintf("OBSERVER_TRIAL_AUTO=%t", enabled)}
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal("stdin")
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal("stdout")
	}
	if err = cmd.Start(); err != nil {
		t.Fatal("isolated child")
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			if err := cmd.Wait(); err != nil && !errors.Is(err, context.Canceled) {
				t.Log("aborted test child after failed check")
			}
		}
		if err := input.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error("close test input")
		}
	}()
	var b [1]byte
	if _, err := io.ReadFull(output, b[:]); err != nil || b[0] != '!' {
		t.Fatal("child missed specified cut")
	}
	d := trialStore{filepath.Join(parent, "synthetic-handoff")}
	if f, err := d.lock(); err == nil {
		closeTrial(t, f)
		t.Fatal("concurrent test writer")
	} else if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatal("wrong reason for lock refusal")
	}
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal("could not stop own test child")
	}
	var exit *exec.ExitError
	if err = cmd.Wait(); ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() == 0 {
		t.Fatal("expected abrupt child exit")
	}
	return d
}

func TestWindowsMigrationInterrupt(t *testing.T) {
	if point := os.Getenv("OBSERVER_TRIAL_POINT"); point != "" {
		runTrialChild(t, point)
		return
	}
	for _, enabled := range []bool{false, true} {
		disabled := trialSlot{"original", "original", "disabled", false}
		live := trialSlot{"full", "isolated", "manual", true}
		for _, tc := range []struct {
			point, phase string
			slot         trialSlot
			stopped      bool
		}{
			{"saved-" + switching, switching, originalSlot(enabled), false},
			{"disabled", switching, trialSlot{"original", "original", "disabled", true}, false},
			{"stopped", switching, disabled, false},
			{"second-copy", switching, disabled, false},
			{"saved-" + switching + "-stopped", switching, disabled, true},
			{"bound", switching, trialSlot{"full", "isolated", "manual", false}, true},
			{"started", switching, live, true},
			{"saved-" + waiting, waiting, live, true},
			{"verified", verified, live, true},
			{"saved-" + committing, committing, live, true},
			{"startup", committing, trialSlot{"full", "isolated", trialStartup(enabled), true}, true},
			{"saved-" + committed, committed, trialSlot{"full", "isolated", trialStartup(enabled), true}, true},
			{"saved-" + recovering, recovering, trialSlot{"full", "isolated", trialStartup(enabled), true}, true},
			{"restoring", recovering, trialSlot{"full", "isolated", "disabled", false}, true},
			{"rebound", recovering, disabled, true},
			{"resumed", recovering, originalSlot(enabled), true},
			{"saved-" + restored, restored, originalSlot(enabled), true},
		} {
			t.Run(fmt.Sprintf("%s/startup=%t", tc.point, enabled), func(t *testing.T) {
				d := interruptTrial(t, tc.point, enabled)
				defer closeTrial(t, takeTrial(t, d))
				m := &windowsTrial{lab: newLab(), store: d}
				m.base.Enabled = enabled
				tx, err := d.load()
				if err != nil || tx.Phase != tc.phase || tx.Original.Enabled != enabled || tx.Before == "" || (tx.Stopped != "") != tc.stopped || m.checkBackups(tx) != nil {
					t.Fatal("wrong journal or backup at interruption")
				}
				if state, err := d.state(); err != nil || state != tc.slot {
					t.Fatal("wrong simulated slot at interruption")
				}
				if tc.point == "second-copy" {
					data, err := d.read(afterFile)
					if err != nil || hash(data) != hash(fixtureSnapshot(tx, true)) {
						t.Fatal("uncommitted copy lost")
					}
				}
				if tc.phase == committed || tc.phase == restored {
					// The journal was flushed, even though the writer never
					// returned. A later boot does not reverse a final decision.
					m.at.Boot = hash([]byte("boot two"))
					for range 2 {
						if err = m.step(t.Context(), "watch"); err != nil || m.mutations != 0 {
							t.Fatal("replayed a completed transition")
						}
						if state, err := d.state(); err != nil || state != tc.slot {
							t.Fatal("changed completed startup policy")
						}
						if actual, err := d.load(); err != nil || actual != tx {
							t.Fatal("rewrote final decision")
						}
					}
					return
				}
				unconfirmed := tc.phase == waiting || tc.phase == verified
				if unconfirmed {
					m.at.Boot = hash([]byte("boot two"))
				}
				err = m.step(t.Context(), "watch")
				if unconfirmed {
					if !errors.Is(err, errExpired) {
						t.Fatal("expected boot change")
					}
				} else if err != nil {
					t.Fatal("interrupted trial not recovered")
				}
				restoredTx, err := d.load()
				if err != nil || restoredTx.ID != tx.ID || restoredTx.Phase != restored || restoredTx.Original != tx.Original || m.checkBackups(restoredTx) != nil {
					t.Fatal("incomplete restoration")
				}
				if state, err := d.state(); err != nil || state != originalSlot(enabled) {
					t.Fatal("wrong startup mode after recovery")
				}
				count := m.mutations
				if err := m.step(t.Context(), "watch"); err != nil || m.mutations != count {
					t.Fatal("repeated watch mutated state")
				}
			})
		}
	}
}

func TestWindowsMigrationFailureBoundaries(t *testing.T) {
	for _, mode := range []string{"confirm", "timeout", "identity", "backup", "wrong-slot", "corrupt", "invalid-order", "expired-login", "scope", "pending-expires", "pinned-expires", "intent-expires", "intent-canceled"} {
		t.Run(mode, func(t *testing.T) {
			parent := t.TempDir()
			m := startTrial(t, parent, true)
			d := m.store
			defer closeTrial(t, takeTrial(t, d))
			if _, err := newTrialStore(parent); err == nil {
				t.Fatal("reused existing test directory")
			}
			if mode == "invalid-order" {
				if err := m.transition(t.Context(), originalSlot(true), trialSlot{"full", "isolated", "manual", true}, "bad"); err == nil || m.mutations != 0 {
					t.Fatal("swapped a running service")
				}
				if d.putSlot(trialSlot{"full", "original", "manual", false}) == nil {
					t.Fatal("shared native store")
				}
				return
			}
			if err := m.step(t.Context(), "begin"); err != nil || m.disk.Phase != waiting {
				t.Fatal("trial not started")
			}
			if err := d.write(beforeFile, []byte("other")); err == nil || m.checkBackups(m.disk) != nil {
				t.Fatal("original copy overwritten")
			}
			switch mode {
			case "confirm":
				for _, step := range []string{"verify", "confirm", "watch"} {
					if err := m.step(t.Context(), step); err != nil {
						t.Fatal("normal workflow")
					}
				}
				if m.disk.Phase != committed {
					t.Fatal("lost confirmation")
				}
				if state, err := d.state(); err != nil || state != (trialSlot{"full", "isolated", "automatic", true}) {
					t.Fatal("wrong confirmed state")
				}
				if err := m.step(t.Context(), "rollback"); err != nil {
					t.Fatal("explicit rollback")
				}
			case "timeout", "expired-login":
				m.pending = mode == "expired-login"
				m.at.Uptime += window - time.Second
				m.at.UTC += int64(window/time.Second) - 1
				if err := m.step(t.Context(), "watch"); err != nil || m.disk.Phase != waiting {
					t.Fatal("early timeout")
				}
				m.at.Uptime += time.Second
				m.at.UTC++
				if err := m.step(t.Context(), "watch"); !errors.Is(err, errExpired) {
					t.Fatal("late timeout")
				}
			case "pending-expires", "pinned-expires":
				if mode == "pending-expires" {
					m.pending = true
				} else if err := m.step(t.Context(), "watch"); err != nil || m.disk.Candidate == "" {
					t.Fatal("first identity not persisted")
				}
				m.hook = func(step string) {
					if step == "inspect" {
						m.at.Uptime += window
					}
				}
				if err := m.step(t.Context(), "watch"); !errors.Is(err, errExpired) {
					t.Fatal("inspection crossed the deadline without recovery")
				}
			case "intent-expires", "intent-canceled":
				if err := m.step(t.Context(), "verify"); err != nil {
					t.Fatal("identity not verified")
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				want := errExpired
				if mode == "intent-canceled" {
					want = context.Canceled
				}
				saved := false
				m.cut = func(point string) {
					switch point {
					case "saved-" + committing:
						saved = true
						if want == context.Canceled {
							cancel()
						} else {
							m.at.UTC += int64(window / time.Second)
						}
					case "startup":
						t.Fatal("changed boot policy after interrupted intent")
					}
				}
				if err := m.step(ctx, "confirm"); !saved || !errors.Is(err, want) {
					t.Fatal("did not restore after an interrupted intent")
				}
			case "identity":
				m.live.Network = hash([]byte("other"))
				if err := m.step(t.Context(), "verify"); !errors.Is(err, errIdentity) {
					t.Fatal("wrong network")
				}
			case "backup", "wrong-slot":
				file := beforeFile
				if mode == "wrong-slot" {
					file = serviceFile
				}
				if err := os.WriteFile(filepath.Join(d.dir, file), []byte("unexpected"), 0600); err != nil {
					t.Fatal("corrupt test record")
				}
				count := m.mutations
				for range maxAttempts {
					if err := m.step(t.Context(), "watch"); !errors.Is(err, errRestore) {
						t.Fatal("untrusted restoration")
					}
				}
				if m.disk.Phase != rescue || m.disk.Attempts != maxAttempts || m.mutations != count {
					t.Fatal("unbounded recovery")
				}
				if m.step(t.Context(), "watch") != nil || m.mutations != count {
					t.Fatal("automatic retry after rescue")
				}
				return
			case "corrupt":
				count := m.mutations
				if err := d.write(journalFile, []byte("{")); err != nil {
					t.Fatal("journal fault")
				}
				if !errors.Is(m.step(t.Context(), "watch"), errInvalid) || m.mutations != count {
					t.Fatal("untrusted journal accepted")
				}
				return
			case "scope":
				if d.write("../outside", []byte("unexpected")) == nil || d.write(journalFile, make([]byte, 8193)) == nil {
					t.Fatal("unbounded persistence")
				}
				if _, err := d.read("../outside"); err == nil {
					t.Fatal("unexpected read")
				}
				return
			}
			if state, err := d.state(); err != nil || state != originalSlot(true) || m.disk.Phase != restored {
				t.Fatal("original not restored")
			}
			if actual, err := d.load(); err != nil || actual != m.disk || m.checkBackups(actual) != nil {
				t.Fatal("restoration not persisted")
			}
		})
	}
}
