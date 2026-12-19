package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

type systemLab struct {
	units             map[string]unit
	calls             []string
	block, ignore     string
	enabledBeforeMask string
}

func serviceLab(enabled bool) *systemLab {
	policy := "disabled"
	if enabled {
		policy = "enabled"
	}
	return &systemLab{units: map[string]unit{
		original: {load: "loaded", active: "active", enabled: policy, path: vendorUnit, pid: 20, invocation: demoRun},
		core:     {load: "loaded", active: "inactive", enabled: "disabled", path: unitsDir + core},
		agent:    {load: "loaded", active: "inactive", enabled: "disabled", path: unitsDir + agent},
		timer:    {load: "loaded", active: "active", enabled: "enabled", path: unitsDir + timer},
		guard:    {load: "loaded", active: "inactive", enabled: "static", path: unitsDir + guard},
	}}
}

func (s *systemLab) invoke(ctx context.Context, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name := args[len(args)-1]
	u, ok := s.units[name]
	if !ok {
		u = unit{load: "not-found", active: "inactive"}
	}
	verb := args[0]
	op := verb + " " + name
	if op == s.block {
		return nil, errInjected
	}
	if verb == "show" {
		return fmt.Appendf(nil, "LoadState=%s\nActiveState=%s\nUnitFileState=%s\nFragmentPath=%s\nNeedDaemonReload=no\nDropInPaths=\nMainPID=%d\nInvocationID=%s\n", u.load, u.active, u.enabled, u.path, u.pid, u.invocation), nil
	}
	s.calls = append(s.calls, op)
	if op == s.ignore {
		return nil, nil
	}
	switch verb {
	case "start":
		if name == core && !s.units[original].masked() || name == original && !s.units[core].stopped() {
			panic("overlapping daemons")
		}
		u.pid = 22
		u.invocation = demoRun
		u.active = "active"
	case "stop":
		u.active = "inactive"
		u.pid = 0
	case "mask":
		s.enabledBeforeMask = u.enabled
		u.enabled = "masked"
		u.load = "masked"
	case "unmask":
		u.load = "loaded"
		u.enabled = s.enabledBeforeMask
	case "enable":
		u.enabled = "enabled"
	case "disable":
		u.enabled = "disabled"
	default:
		panic("unexpected systemctl command")
	}
	s.units[name] = u
	return nil, nil
}

func TestServiceLifecycleAndBootPolicies(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		ctx := t.Context()
		s := serviceLab(enabled)
		m := services{s.invoke}
		tx := transaction{Original: baseline{Enabled: enabled, Invocation: demoRun}}
		if m.watchReady(ctx) != nil || m.noConflict(ctx) != nil {
			t.Fatal("invalid fixture")
		}
		if _, err := m.startFull(ctx, tx); err == nil || len(s.calls) != 0 {
			t.Fatal("overlap not rejected")
		}
		if err := m.stopOriginal(ctx, tx); err != nil {
			t.Fatal(err)
		}
		inv, err := m.startFull(ctx, tx)
		if err != nil {
			t.Fatal(err)
		}
		tx.Invocation = inv
		if err = m.enableFull(ctx, tx); err != nil {
			t.Fatal(err)
		}
		a := s.units[agent]
		a.pid, a.active, a.enabled = 24, "active", "enabled"
		s.units[agent] = a
		if err = m.stopNew(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err = m.restartOriginal(ctx, enabled); err != nil {
			t.Fatal(err)
		}
		if err = m.stopNew(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err = m.restartOriginal(ctx, enabled); err != nil {
			t.Fatal(err)
		}
		want := []string{"stop " + original, "mask " + original, "start " + core}
		if enabled {
			want = append(want, "enable "+core)
		}
		want = append(want, "stop "+agent, "disable "+agent, "stop "+core)
		if enabled {
			want = append(want, "disable "+core)
		}
		want = append(want, "unmask "+original, "start "+original)
		if !slices.Equal(want, s.calls) {
			t.Fatal(s.calls)
		}
	}
}

func TestServiceFailuresCannotAuthorizeNextStep(t *testing.T) {
	for _, step := range []string{"stop " + original, "mask " + original, "start " + core, "enable " + core, "stop " + core, "disable " + core, "unmask " + original, "start " + original} {
		for _, ignore := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/no-op=%v", step, ignore), func(t *testing.T) {
				ctx := t.Context()
				s := serviceLab(true)
				m := services{s.invoke}
				tx := transaction{Original: baseline{Enabled: true, Invocation: demoRun}}
				if ignore {
					s.ignore = step
				} else {
					s.block = step
				}
				err := m.stopOriginal(ctx, tx)
				if err == nil {
					tx.Invocation, err = m.startFull(ctx, tx)
				}
				if err == nil {
					err = m.enableFull(ctx, tx)
				}
				if err == nil {
					err = m.stopNew(ctx)
				}
				if err == nil {
					_, err = m.restartOriginal(ctx, true)
				}
				if err == nil {
					t.Fatal("ignored manager failure", s.calls)
				}
				if (step == "stop "+core || step == "disable "+core) && !s.units[original].masked() {
					t.Fatal("unsafe unmask")
				}
				s.ignore = ""
				s.block = ""
				if err = m.stopNew(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err = m.restartOriginal(ctx, true); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestRejectUnexpectedSystemdState(t *testing.T) {
	ctx := t.Context()
	changed := serviceLab(true)
	if (services{changed.invoke}).stopOriginal(ctx, transaction{Original: baseline{Enabled: true, Invocation: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}}) == nil || len(changed.calls) != 0 {
		t.Fatal("a replacement original process was stopped")
	}
	for _, broken := range []string{"drop-in", "reload", "duplicate", "foreign", "no PID", "unknown load"} {
		s := serviceLab(true)
		m := services{func(c context.Context, args ...string) ([]byte, error) {
			b, err := s.invoke(c, args...)
			raw := string(b)
			switch broken {
			case "drop-in":
				raw = strings.Replace(raw, "DropInPaths=", "DropInPaths=custom", 1)
			case "reload":
				raw = strings.Replace(raw, "NeedDaemonReload=no", "NeedDaemonReload=yes", 1)
			case "duplicate":
				raw += "LoadState=loaded\n"
			case "foreign":
				raw = strings.Replace(raw, vendorUnit, "/other", 1)
			case "no PID":
				raw = strings.Replace(raw, "MainPID=20", "MainPID=", 1)
			case "unknown load":
				raw = strings.Replace(raw, "LoadState=loaded", "LoadState=error", 1)
			}
			return []byte(raw), err
		}}
		if _, err := m.originalReady(ctx); err == nil {
			t.Fatal(broken)
		}
	}
	s := serviceLab(true)
	m := services{s.invoke}
	s.block = "show " + timer
	if !errors.Is(m.watchReady(ctx), errGuard) {
		t.Fatal("timer unreadable")
	}
	s.block = ""
	delete(s.units, guard)
	if m.watchReady(ctx) == nil {
		t.Fatal("missing service")
	}
	s.units["tailscaled.socket"] = unit{load: "loaded", active: "inactive", enabled: "enabled"}
	if !errors.Is(m.noConflict(ctx), errConflict) {
		t.Fatal("enabled socket")
	}
}
