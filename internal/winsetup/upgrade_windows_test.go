//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

func isolatedVault(t *testing.T) (windowsfull.TrialPaths, *windows.SID) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid
	path := filepath.Join(t.TempDir(), "private")
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(ptr, &sa); err != nil {
		t.Fatal(err)
	}
	return windowsfull.TrialPaths{Private: path}, sid
}

func TestRecoveryUpdateLocks(t *testing.T) {
	p, admin := isolatedVault(t)
	var pins windowsfull.TrialLock
	defer func() {
		if err := pins.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := pins.PinRecoveryVault(t.Context(), p, admin); err != nil {
		t.Fatal(err)
	}
	if os.Rename(p.Private, p.Private+".moved") == nil {
		t.Fatal("vault could be renamed")
	}
	wizard, err := recoveryLock(t.Context(), p, admin, "wizard.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := wizard.Close(); err != nil {
			t.Error(err)
		}
	}()
	writer, err := recoveryLock(t.Context(), p, admin, "writer.lock")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for j := 0; j < 8; j++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, name := range []string{"wizard.lock", "writer.lock", "../unexpected", "recovery.pulse"} {
				if file, e := recoveryLock(t.Context(), p, admin, name); !errors.Is(e, errGuardBusy) {
					t.Error("lock exclusion", name, e)
					if file != nil {
						if e := file.Close(); e != nil {
							t.Error(e)
						}
					}
				}
			}
		}()
	}
	wg.Wait()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := recoveryLock(t.Context(), p, admin, "writer.lock")
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := recoveryLock(ctx, p, admin, "writer.lock"); !errors.Is(err, errGuardBusy) {
		t.Fatal("cancelled operation accepted")
	}
	if err := os.WriteFile(filepath.Join(p.Private, "writer.lock"), []byte("unexpected"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := recoveryLock(t.Context(), p, admin, "writer.lock"); !errors.Is(err, errGuardBusy) {
		t.Fatal("accepted nonempty lock")
	}
}

func TestRecoveryUpdateProtectsEvidence(t *testing.T) {
	for _, name := range []string{"trial.record", "missing-before.bin", "sample.handoff", "unknown", "sample.closed", "sample-stopped.bin"} {
		t.Run(name, func(t *testing.T) {
			p, admin := isolatedVault(t)
			path := filepath.Join(p.Private, name)
			if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := recoveryLock(t.Context(), p, admin, "wizard.lock"); !errors.Is(err, errGuardBusy) {
				t.Fatal("active or incomplete state accepted")
			}
			raw, err := os.ReadFile(path)
			list, e := os.ReadDir(p.Private)
			if err != nil || e != nil || len(list) != 1 || string(raw) != "keep" {
				t.Fatal("changed guarded evidence")
			}
		})
	}
}

func TestUpdateRequiresPreparedOnly(t *testing.T) {
	i := observed(clean)
	i.supplement = "present"
	if i.choice() != blocked {
		t.Fatal("orphan update slot offered clean install")
	}
	p := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Full")}.RecoverySlot(false)
	for _, stage := range []recoveryEvidence{undetermined, incomplete, journalPresent} {
		i := observed(preserve)
		i.evidence = stage
		var k Keys
		var trace attemptTrace
		if _, e := k.prepareRecovery(t.Context(), p, i, nil, true, &trace); !errors.Is(e, errChanged) || len(trace) != 0 {
			t.Fatal("update offered outside prepared state")
		}
		if e := k.updateIdle(t.Context(), p, i, nil, true); !errors.Is(e, errChanged) {
			t.Fatal("changed active recovery")
		}
	}
}

// Keep the service synthetic but use the real Windows sharing rules for
// both locks. The final sweep needs writer.lock while wizard.lock stays held.
func TestRecoveryUpdateLockSequence(t *testing.T) {
	for _, late := range []bool{false, true} {
		name := "idle"
		if late {
			name = "journal-during-stop"
		}
		t.Run(name, func(t *testing.T) {
			p, admin := isolatedVault(t)
			ctx := t.Context()
			var pins windowsfull.TrialLock
			defer func() {
				if err := pins.Close(); err != nil {
					t.Error(err)
				}
			}()
			if err := pins.PinRecoveryVault(ctx, p, admin); err != nil {
				t.Fatal(err)
			}
			wizard, err := recoveryLock(ctx, p, admin, "wizard.lock")
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := wizard.Close(); err != nil {
					t.Error(err)
				}
			}()
			g := guardFixture{t: t, state: guardState{instance: "fixture"}}
			control := g.control()
			control.idle = func(c context.Context) (io.Closer, error) {
				g.call(c, "lock", false)
				f, e := recoveryLock(c, p, admin, "writer.lock")
				if e != nil {
					return nil, e
				}
				g.locked = true
				return &fixtureWriter{&g, f}, nil
			}
			busy := func(file string) {
				t.Helper()
				f, e := recoveryLock(ctx, p, admin, file)
				if f != nil {
					if err := f.Close(); err != nil {
						t.Error(err)
					}
				}
				if !errors.Is(e, errGuardBusy) {
					t.Fatal("missing exclusion", file)
				}
			}
			g.before = func(step string) {
				busy("wizard.lock")
				switch step {
				case "point", "start":
					busy("writer.lock")
				case "stop":
					sweep, e := recoveryLock(ctx, p, admin, "writer.lock")
					if e != nil {
						t.Fatal("writer not released for final sweep")
					}
					defer func() {
						if err := sweep.Close(); err != nil {
							t.Error(err)
						}
					}()
					if late {
						if err := os.WriteFile(filepath.Join(p.Private, "trial.record"), []byte("fixture"), 0600); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			err = control.activate(ctx, g.state)
			if g.locked {
				t.Fatal("writer leaked")
			}
			if late {
				if !errors.Is(err, errGuardUnknown) || !errors.Is(err, errGuardBusy) || g.state.running() || !g.state.configured || recoveryFiles(ctx, p.Private) != journalPresent {
					t.Fatal("continued or rewrote the path after journal creation")
				}
				return
			}
			if err != nil || !g.state.ready(true) || recoveryFiles(ctx, p.Private) != preparedOnly {
				t.Fatal("idle service not ready", err)
			}
			free, e := recoveryLock(ctx, p, admin, "writer.lock")
			if e != nil {
				t.Fatal("lock held after start")
			}
			if err := free.Close(); err != nil {
				t.Error(err)
			}
		})
	}
}

type fixtureWriter struct {
	guard *guardFixture
	file  *os.File
}

func (w *fixtureWriter) Close() error {
	return errors.Join(w.file.Close(), w.guard.Close())
}
