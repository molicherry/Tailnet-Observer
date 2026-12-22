//go:build windows && amd64 && integration && migrationlab

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Only the service and original state are synthetic. The parent and child
// execute the shipping journal, DPAPI, ACL, lock and recovery logic.
type winCut struct {
	Full, Auto, Running bool
	Instance            string
	State               []byte
}

func cutWindowsChild(t *testing.T, point string) {
	cwd, e := os.Getwd()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil || err != nil {
		t.Fatal("child context")
	}
	d := winVault{cwd, winAccess{user.User.Sid}}
	if d.access.directory(t.Context(), d.dir, false) != nil {
		t.Fatal("not a private fixture")
	}
	control, err := d.unseal("test-scenario", 128)
	if err != nil || string(control) != point {
		t.Fatal("missing parent marker")
	}
	h := mockWithVault(d, os.Getenv("OBSERVER_CUT_AUTOMATIC") == "true")
	phase := waiting
	if os.Getenv("OBSERVER_CUT_PRESERVE") == "true" {
		h.sameDevice()
		phase = awaitingIdentity
	}
	h.trap = func(op winChange) error {
		now := fmt.Sprintf("%d-%t", op, h.u.full)
		if now != point {
			return nil
		}
		b, err := json.Marshal(winCut{h.u.full, h.u.automatic, h.u.running, h.u.instance, h.raw})
		if err != nil || d.sealed("test-unit", b, false) != nil {
			t.Fatal("synthetic state not saved")
		}
		if _, err := os.Stdout.Write([]byte{'!'}); err != nil {
			t.Fatal("child signal")
		}
		var one [1]byte
		if _, err := os.Stdin.Read(one[:]); !errors.Is(err, io.EOF) {
			t.Fatal("unexpected parent input")
		}
		t.Fatal("missed interruption")
		return errInjected
	}
	started := h.must(t, "begin", phase)
	if h.preserve {
		h.writeSlot(t, started, 1, syntheticUpdated)
		h.raw = []byte(syntheticUpdated)
	}
	h.must(t, "verify", verified)
	h.must(t, "confirm", committed)
	h.must(t, "rollback", restored)
	t.Fatal("test point not reached")
}

func TestWinHandoffInterruptedProcess(t *testing.T) {
	if point := os.Getenv("OBSERVER_CUT_TRIAL"); point != "" {
		cutWindowsChild(t, point)
		return
	}
	for _, preserve := range []bool{false, true} {
		for _, automatic := range []bool{false, true} {
			for _, cut := range []struct {
				op    winChange
				full  bool
				phase string
			}{
				{stopCore, false, switching}, {stageCore, true, switching}, {startCore, true, switching},
				{commitCore, true, committing}, {stopCore, true, recovering}, {originalCore, false, recovering}, {startCore, false, recovering},
			} {
				point := fmt.Sprintf("%d-%t", cut.op, cut.full)
				t.Run(fmt.Sprintf("preserve-%t-auto-%t-%s", preserve, automatic, point), func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
					defer cancel()
					d := newWinVault(t)
					if err := d.sealed("test-scenario", []byte(point), false); err != nil {
						t.Fatal(err)
					}
					self, err := os.Executable()
					if err != nil {
						t.Fatal(err)
					}
					cmd := exec.CommandContext(ctx, self, "-test.run=^TestWinHandoffInterruptedProcess$", "-test.count=1")
					cmd.Dir = d.dir
					cmd.Env = []string{"GOMAXPROCS=2", "OBSERVER_CUT_TRIAL=" + point, fmt.Sprintf("OBSERVER_CUT_AUTOMATIC=%t", automatic), fmt.Sprintf("OBSERVER_CUT_PRESERVE=%t", preserve)}
					input, err := cmd.StdinPipe()
					if err != nil {
						t.Fatal(err)
					}
					output, err := cmd.StdoutPipe()
					if err != nil {
						t.Fatal(err)
					}
					if err = cmd.Start(); err != nil {
						t.Fatal(err)
					}
					defer func() {
						if cmd.ProcessState == nil {
							cancel()
							if err := cmd.Wait(); err != nil {
								t.Log("child stopped after assertion failure")
							}
						}
						if err := input.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
							t.Error(err)
						}
					}()
					var signal [1]byte
					if _, err := io.ReadFull(output, signal[:]); err != nil || signal[0] != '!' {
						t.Fatal("child did not reach transition")
					}
					if f, err := d.lock(ctx); !errors.Is(err, errExclusive) {
						if f != nil {
							closeTrial(t, f)
						}
						t.Fatal("did not observe exclusive lock")
					}
					if err := cmd.Process.Kill(); err != nil {
						t.Fatal(err)
					}
					var exit *exec.ExitError
					if err := cmd.Wait(); ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() == 0 {
						t.Fatal("expected an interrupted child")
					}
					b, err := d.unseal("test-unit", 4096)
					var saved winCut
					if err != nil || json.Unmarshal(b, &saved) != nil {
						t.Fatal("synthetic unit unavailable", err)
					}
					h := mockWithVault(d, automatic)
					if preserve {
						h.sameDevice()
					}
					h.raw = saved.State
					h.u.full, h.u.automatic, h.u.running, h.u.instance = saved.Full, saved.Auto, saved.Running, saved.Instance
					r, e := d.load()
					if e != nil || r.Trial.Phase != cut.phase || r.Trial.preserves() != preserve {
						t.Fatal("wrong durable intent", e, r.Trial.Phase)
					}
					h.must(t, "watch", restored)
					h.checkOriginal(t)
					if h.vault.onlyHandoff("") != nil || preserve && cut.phase != switching && string(h.raw) != syntheticUpdated {
						t.Fatal("handoff still open or legitimate write lost")
					}
					h.must(t, "watch", restored)
				})
			}
		}
	}
}
