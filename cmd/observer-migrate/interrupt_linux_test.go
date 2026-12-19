//go:build linux && amd64 && integration && migrationlab

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Interrupt the real lock owner, not a host daemon. Only synthetic service
// operations cross the pipe. The next owner has to reload the actual journal.
func TestLinuxInterruptProcess(t *testing.T) {
	if point := os.Getenv("OBSERVER_LAB_CHILD"); point != "" {
		runInterruptedChild(t, point)
		return
	}
	for _, enabled := range []bool{false, true} {
		for _, tc := range []struct{ point, phase string }{
			{"masked", switching},
			{"sealed", switching},
			{"started", switching},
			{"saved " + waiting, waiting},
			{"pinned", waiting},
			{"saved " + verified, verified},
			{"saved " + committing, committing},
			{"enabled", committing},
			{"saved " + committed, committed},
			{"restoring", recovering},
			{"saved " + restored, restored},
		} {
			point := tc.point
			t.Run(fmt.Sprintf("%s/startup=%t", point, enabled), func(t *testing.T) {
				j := journal{labDir(t)}
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				ops := interruptFixture(t, ctx, j, point, enabled)
				s := serviceLab(enabled)
				for _, op := range ops {
					args := strings.Fields(op)
					if len(args) != 2 {
						t.Fatal("bad service transition")
					}
					if _, err := s.invoke(ctx, args...); err != nil {
						t.Fatal(err)
					}
				}
				tx, err := j.load()
				if err != nil || tx.Phase != tc.phase || tx.Original.Enabled != enabled {
					t.Fatal("wrong interrupted state", err)
				}
				if tc.phase == restored {
					if !s.units[original].running() || (s.units[original].enabled == "enabled") != enabled {
						t.Fatal("final restoration record preceded service recovery")
					}
				} else if !s.units[original].masked() || !s.units[original].stopped() {
					t.Fatal("original became available during cutover")
				}
				running := point != "masked" && point != "sealed" && point != "restoring" && tc.phase != restored
				auto := enabled && (point == "enabled" || tc.phase == committed || tc.phase == recovering)
				pinned := tc.phase != switching && point != "saved "+waiting
				if tx.Before == "" || (tx.Stopped != "") != (point != "masked") ||
					(tx.Invocation != "") != (tc.phase != switching) ||
					(tx.Candidate != "") != pinned || pinned && tx.Candidate != hash([]byte(demoNode)) ||
					s.units[core].running() != running || s.units[core].stopped() == running ||
					(s.units[core].enabled == "enabled") != auto {
					t.Fatal("wrong backups, candidate or active service at interruption")
				}
				if point != "masked" {
					if err := j.verifyBackups(ctx, tx); err != nil {
						t.Fatal(err)
					}
				}
				s.calls = nil
				fresh := diskMachine{newLab(), j, services{s.invoke}}
				// A pending trial can survive a caller crash. Reuse the original
				// clock until its exact deadline. Terminal records must survive
				// that deadline and remain unchanged even after another boot.
				switch tc.phase {
				case committed, restored:
					fresh.at.Uptime += window
					for range 2 {
						if err := fresh.step(ctx, "watch"); err != nil {
							t.Fatal(err)
						}
						got, err := j.load()
						if err != nil || got != tx || len(s.calls) != 0 {
							t.Fatal("monitor changed a final decision")
						}
						fresh.at.Boot = hash([]byte("synthetic reboot"))
					}
					return
				case waiting, verified:
					fresh.pending = !pinned
					fresh.at.Uptime += window - time.Nanosecond
					if err := fresh.step(ctx, "watch"); err != nil {
						t.Fatal(err)
					}
					got, err := j.load()
					if err != nil || got != tx || len(s.calls) != 0 {
						t.Fatal("monitor changed the active trial or extended its deadline")
					}
					fresh.at.Uptime++
					if err := fresh.step(ctx, "watch"); !errors.Is(err, errExpired) || errors.Is(err, errRestore) {
						t.Fatal("monitor did not roll back at the deadline", err)
					}
				default:
					if err := fresh.step(ctx, "watch"); err != nil {
						t.Fatal(err)
					}
				}
				done, err := j.load()
				if err != nil || done.Phase != restored || done.ID != tx.ID ||
					!s.units[original].running() || (s.units[original].enabled == "enabled") != enabled ||
					!s.units[core].stopped() || s.units[core].enabled != "disabled" ||
					!slices.Contains(s.calls, "start "+original) {
					t.Fatal("new process did not recover original startup policy")
				}
				calls := len(s.calls)
				if err := fresh.step(ctx, "watch"); err != nil || len(s.calls) != calls {
					t.Fatal("repeated watch changed recovered services")
				}
			})
		}
	}
}

func runInterruptedChild(t *testing.T, point string) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil || os.TempDir() != "/lab" || os.Getuid() != 0 ||
		!strings.HasPrefix(dir, "/lab/TestLinuxInterruptProcess") || safeDir(dir, true) != nil {
		t.Fatal("child must run inside private migration lab")
	}
	enabled := os.Getenv("OBSERVER_LAB_STARTUP") == "true"
	s := serviceLab(enabled)
	lab := newLab()
	lab.base.Enabled = enabled
	lab.hook = func(event string) {
		if event != point {
			return
		}
		if err := json.NewEncoder(os.Stdout).Encode(s.calls); err != nil {
			t.Fatal(err)
		}
		// Only the parent may stop this child. Returning normally or via
		// panic would release the lock through defer and invalidate the test.
		var b [1]byte
		n, err := os.Stdin.Read(b[:])
		t.Fatalf("interruption missing: read=%d error=%v", n, err)
	}
	m := diskMachine{lab, journal{dir}, services{func(ctx context.Context, args ...string) ([]byte, error) {
		out, err := s.invoke(ctx, args...)
		if err == nil && len(args) == 2 && args[0] == "stop" && args[1] == core {
			lab.hook("restoring")
		}
		return out, err
	}}}
	for _, step := range []string{"begin", "watch", "verify", "confirm", "rollback"} {
		if err := m.step(t.Context(), step); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("child missed interruption")
}

func interruptFixture(t *testing.T, ctx context.Context, j journal, point string, enabled bool) []string {
	t.Helper()
	self, err := os.Executable()
	if err != nil || !filepath.IsAbs(self) {
		t.Fatal("test executable unavailable")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "-test.run=^TestLinuxInterruptProcess$", "-test.count=1")
	cmd.Dir = j.dir
	cmd.Env = []string{"TMPDIR=/lab", "GOMAXPROCS=2", "OBSERVER_LAB_CHILD=" + point, fmt.Sprintf("OBSERVER_LAB_STARTUP=%t", enabled)}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			if e := cmd.Wait(); e != nil && !errors.Is(e, context.Canceled) {
				t.Log("test child stopped after failed assertion")
			}
		}
		if e := in.Close(); e != nil && !errors.Is(e, os.ErrClosed) {
			t.Error(e)
		}
	}()
	var ops []string
	if err = json.NewDecoder(io.LimitReader(out, 4096)).Decode(&ops); err != nil || len(ops) < 2 {
		t.Fatal("child did not reach interruption", err)
	}
	lock, err := j.lock()
	if err == nil {
		if e := closeFile(lock); e != nil {
			t.Error(e)
		}
		t.Fatal("second process acquired the live owner's lock")
	}
	if !errors.Is(err, errBusy) {
		t.Fatal(err)
	}
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatal("child was not killed at the specified step", err)
	}
	return ops
}
