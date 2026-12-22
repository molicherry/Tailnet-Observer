//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

type guardFixture struct {
	t            *testing.T
	state        guardState
	locked, busy bool
	before       func(string)
	after        func(string)
	events       []string
}

func (g *guardFixture) call(ctx context.Context, name string, lock bool) {
	g.t.Helper()
	if g.locked != lock || ctx.Err() != nil {
		g.t.Fatal("context or lock violation at", name)
	}
	g.events = append(g.events, name)
	if g.before != nil {
		g.before(name)
	}
}
func (g *guardFixture) done(name string) {
	if g.after != nil {
		g.after(name)
	}
}
func (g *guardFixture) Close() error {
	if !g.locked {
		g.t.Fatal("double release")
	}
	g.locked = false
	return nil
}

func (g *guardFixture) control() guardControl {
	return guardControl{
		idle: func(c context.Context) (io.Closer, error) {
			g.call(c, "lock", false)
			if g.busy {
				return nil, errGuardBusy
			}
			g.locked = true
			return g, nil
		},
		read: func(c context.Context) (guardState, error) {
			if c.Err() != nil {
				return guardState{}, c.Err()
			}
			if g.before != nil {
				g.before("read")
			}
			return g.state, nil
		},
		point: func(c context.Context, slot bool) error {
			g.call(c, "point", true)
			if g.state.configured == slot || g.busy {
				g.t.Fatal("not idle or identical path")
			}
			g.state.configured = slot
			g.done("point")
			return nil
		},
		stop: func(c context.Context, expected guardState) error {
			g.call(c, "stop", false)
			if !g.state.running() || g.state != expected || g.state.configured == g.state.active || g.busy {
				g.t.Fatal("stopping a different service")
			}
			g.state = guardState{configured: expected.configured}
			g.done("stop")
			return nil
		},
		start: func(c context.Context, slot bool) (guardState, error) {
			g.call(c, "start", true)
			if g.state.running() || slot != g.state.configured || g.busy {
				g.t.Fatal("unexpected start")
			}
			g.state = guardState{configured: slot, active: slot, instance: fmt.Sprint("started-", slot)}
			g.done("start")
			return g.state, nil
		},
	}
}

func TestGuardResume(t *testing.T) {
	for _, tc := range []struct {
		name   string
		state  guardState
		events string
	}{
		{"old running", guardState{instance: "before"}, "lock point stop lock start"},
		{"old stopped", guardState{}, "lock point lock start"},
		{"pointer changed", guardState{configured: true, instance: "before"}, "lock stop lock start"},
		{"awaiting start", guardState{configured: true}, "lock lock start"},
		{"updated running", guardState{configured: true, active: true, instance: "after"}, "lock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := guardFixture{t: t, state: tc.state}
			if err := f.control().activate(t.Context(), f.state); err != nil || !f.state.ready(true) || f.locked || strings.Join(f.events, " ") != tc.events {
				t.Fatalf("unexpected transition %v %v", err, f.events)
			}
		})
	}
}

func TestGuardInterrupted(t *testing.T) {
	for _, step := range []string{"point", "stop", "start"} {
		t.Run(step, func(t *testing.T) {
			g := guardFixture{t: t, state: guardState{instance: "old"}}
			g.after = func(event string) {
				if event == step {
					panic(step)
				}
			}
			func() {
				defer func() {
					if recover() != step {
						t.Fatal("boundary not reached")
					}
				}()
				if err := g.control().activate(t.Context(), g.state); err != nil {
					t.Fatal(err)
				}
			}()
			if g.locked {
				t.Fatal("writer left open")
			}
			g.after = nil
			if err := g.control().activate(t.Context(), g.state); err != nil || !g.state.ready(true) || g.locked {
				t.Fatal("cannot resume", err)
			}
		})
	}
}

func TestGuardFailure(t *testing.T) {
	for _, name := range []string{"point", "point_lost_ack", "stop", "stop_lost_ack", "start", "start_lost_ack", "start_and_revert", "concurrent", "unexpected_instance", "new_journal", "changed_config", "cancel"} {
		t.Run(name, func(t *testing.T) {
			f := guardFixture{t: t, state: guardState{instance: "first"}}
			initial := f.state
			g := f.control()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			want := errGuardReverted
			switch name {
			case "point", "point_lost_ack":
				point := g.point
				g.point = func(c context.Context, target bool) error {
					if !target {
						return point(c, target)
					}
					if name == "point_lost_ack" {
						if err := point(c, target); err != nil {
							t.Fatal(err)
						}
					}
					return errGuardConfig
				}
			case "stop", "stop_lost_ack":
				stop := g.stop
				g.stop = func(c context.Context, b guardState) error {
					if name == "stop_lost_ack" {
						if err := stop(c, b); err != nil {
							t.Fatal(err)
						}
					}
					return errGuardRestart
				}
			case "start", "start_lost_ack", "start_and_revert":
				start := g.start
				if name != "start" {
					want = errGuardUnknown
				}
				g.start = func(c context.Context, target bool) (guardState, error) {
					if !target && name != "start_and_revert" {
						return start(c, target)
					}
					if name == "start_lost_ack" {
						if _, err := start(c, target); err != nil {
							t.Fatal(err)
						}
					}
					return guardState{}, errGuardRestart
				}
			case "concurrent":
				f.busy = true
				want = errGuardBusy
			case "unexpected_instance":
				f.state.instance = "different"
				want = errGuardConfig
			case "new_journal":
				f.after = func(event string) {
					if event == "stop" {
						f.busy = true
					}
				}
				want = errGuardUnknown
			case "changed_config":
				f.after = func(event string) {
					if event == "point" {
						f.state.instance = "different"
					}
				}
				want = errGuardUnknown
			case "cancel":
				f.after = func(event string) {
					if event == "point" {
						cancel()
					}
				}
			}
			err := g.activate(ctx, initial)
			if !errors.Is(err, want) || f.locked {
				t.Fatal("unexpected outcome", err, f.events)
			}
			if want == errGuardReverted && !f.state.ready(false) {
				t.Fatal("failed to restore prior service")
			}
			if (name == "unexpected_instance" || name == "concurrent") && len(f.events) != 1 {
				t.Fatal("mutated changed environment")
			}
			if name == "new_journal" && strings.Contains(strings.Join(f.events, " "), "start") {
				t.Fatal("new journal ignored")
			}
			if name == "start_lost_ack" && !f.state.ready(true) {
				t.Fatal("unexpected termination of new instance")
			}
		})
	}
}

func TestGuardSlots(t *testing.T) {
	p := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Tailnet Observer Full")}
	for _, next := range []bool{true, false} {
		target := p.RecoverySlot(next)
		if target.UsesUpdatedRecovery() != next || target.RecoverySlot(next) != target {
			t.Fatal("unstable path")
		}
		cmd := windowsfull.RecoveryCommand(target.Recovery)
		for _, valid := range []string{cmd, strings.ToUpper(cmd)} {
			if got, err := slotFor(p, valid); err != nil || got != next {
				t.Fatal("known guard rejected")
			}
		}
		for _, bad := range []string{target.Recovery, cmd + " --other", strings.Replace(cmd, "windows guard", "windows wizard", 1), strings.Replace(cmd, "observer-migrate.exe", "other.exe", 1), strings.ReplaceAll(cmd, "\"", "")} {
			if _, err := slotFor(p, bad); err == nil {
				t.Fatal("untrusted guard accepted")
			}
		}
	}
}
