//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows/svc"
)

func TestGuardSCMTransition(t *testing.T) {
	running := svc.Status{State: svc.Running, ProcessId: 31}
	stopping := svc.Status{State: svc.StopPending}
	stopped := svc.Status{State: svc.Stopped}
	starting := svc.Status{State: svc.StartPending}
	for _, tc := range []struct {
		name    string
		start   bool
		samples []svc.Status
		reject  bool
	}{
		{"fast", false, []svc.Status{stopped}, false},
		{"pending-first", false, []svc.Status{stopping, stopped}, false},
		{"running-first", false, []svc.Status{running, stopping, stopped}, false},
		{"two-stale", false, []svc.Status{running, running, stopping, stopped}, false},
		{"pending-missed", false, []svc.Status{running, stopped}, false},
		{"stopped-with-residual-pid", false, []svc.Status{{State: svc.Stopped, ProcessId: 31}, stopped}, false},
		{"fast-start", true, []svc.Status{running}, false},
		{"start-lag", true, []svc.Status{stopped, stopped, starting, running}, false},
		{"replacement", false, []svc.Status{running, {State: svc.Running, ProcessId: 42}}, true},
		{"restart-during-stop", false, []svc.Status{stopping, running}, true},
		{"new-start-during-stop", false, []svc.Status{starting}, true},
		{"stop-during-start", true, []svc.Status{stopping}, true},
		{"failed-start", true, []svc.Status{starting, stopped}, true},
		{"failed-stop", false, []svc.Status{{State: svc.Stopped, Win32ExitCode: 1066, ServiceSpecificExitCode: 2}}, true},
		{"no-pid", true, []svc.Status{{State: svc.Running}}, true},
		{"paused", false, []svc.Status{{State: svc.Paused}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := 0
				w := guardTransition{query: func() (svc.Status, error) {
					if n >= len(tc.samples) {
						t.Fatal("unexpected extra query")
					}
					n++
					return tc.samples[n-1], nil
				}}
				if !tc.start {
					w.oldPID = running.ProcessId
					w.exited = func() (bool, error) {
						if tc.samples[n-1].State != svc.Stopped {
							t.Fatal("exit checked before SCM stopped")
						}
						return true, nil
					}
				}
				err := w.wait(t.Context())
				if (err != nil) != tc.reject || n != len(tc.samples) {
					t.Fatalf("unexpected result after %d queries: %v", n, err)
				}
			})
		})
	}
}

func TestGuardSCMExitAndDeadline(t *testing.T) {
	for _, scenario := range []string{"process-lingers", "stuck-running", "query-error", "exit-error", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				start := time.Now()
				queries, probes := 0, 0
				w := guardTransition{oldPID: 31, query: func() (svc.Status, error) {
					queries++
					switch scenario {
					case "stuck-running":
						return svc.Status{State: svc.Running, ProcessId: 31}, nil
					case "query-error":
						return svc.Status{}, errGuardConfig
					case "cancel":
						cancel()
					}
					return svc.Status{State: svc.Stopped}, nil
				}, exited: func() (bool, error) {
					probes++
					if scenario == "exit-error" {
						return false, errGuardConfig
					}
					return probes > 2, nil
				}}
				err := w.wait(ctx)
				switch scenario {
				case "process-lingers":
					if err != nil || queries != 3 || probes != 3 {
						t.Fatal("old process not drained", err)
					}
				case "stuck-running":
					if !errors.Is(err, errGuardRestart) || time.Since(start) != 20*time.Second || probes != 0 {
						t.Fatal("unbounded or premature", err)
					}
				default:
					if !errors.Is(err, errGuardRestart) || queries != 1 {
						t.Fatal("ignored failure or cancellation", err)
					}
				}
			})
		})
	}
}

func TestGuardSCMActivation(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(map[bool]string{false: "activate", true: "cancel-and-repair"}[abort], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				f := guardFixture{t: t, state: guardState{instance: "before", pid: 31}}
				g := f.control()
				g.stop = func(c context.Context, b guardState) error {
					f.call(c, "stop", false)
					i := 0
					w := guardTransition{oldPID: b.pid, query: func() (svc.Status, error) {
						i++
						switch i {
						case 1:
							return svc.Status{State: svc.Running, ProcessId: b.pid}, nil
						case 2:
							if abort {
								cancel()
							}
							return svc.Status{State: svc.StopPending}, nil
						}
						f.state = guardState{configured: b.configured}
						return svc.Status{State: svc.Stopped}, nil
					}, exited: func() (bool, error) { return true, nil }}
					return w.finishStop(c)
				}
				err := g.activate(ctx, f.state)
				steps := strings.Join(f.events, " ")
				if abort {
					if !errors.Is(err, errGuardReverted) || !errors.Is(err, context.Canceled) || !f.state.ready(false) || f.locked || steps != "lock point stop lock point lock start" {
						t.Fatal("previous service not restored", err, steps)
					}
				} else if err != nil || !f.state.ready(true) || f.locked || steps != "lock point stop lock start" {
					t.Fatal("guard not activated exactly once", err, steps)
				}
			})
		})
	}
}
