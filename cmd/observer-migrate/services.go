package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

const (
	kitDir       = "/opt/observer-full"
	migrationDir = "/var/lib/observer-migrate"
	oldDir       = "/var/lib/tailscale"
	oldState     = oldDir + "/tailscaled.state"
	newDir       = "/var/lib/observer-tailscaled"
	oldBinary    = "/usr/sbin/tailscaled"
	fullBinary   = kitDir + "/bin/tailscaled"
	defaults     = "/etc/default/tailscaled"
	socketPath   = "/run/tailscale/tailscaled.sock"
	unitsDir     = "/etc/systemd/system/"
	original     = "tailscaled.service"
	core         = "observer-tailscaled.service"
	agent        = "observer-agent-full.service"
	guard        = "observer-migrate-recover.service"
	timer        = "observer-migrate-recover.timer"
	vendorUnit   = "/usr/lib/systemd/system/" + original
)

var (
	errManager  = errors.New("unable to verify or change a systemd unit, check the local service manager")
	errGuard    = errors.New("install and enable the matching independent recovery timer before switching")
	errConflict = errors.New("conflicting service, startup policy, socket, daemon or interface")
)

type services struct {
	run func(context.Context, ...string) ([]byte, error)
}

// Bind only forward operations to the trial. In particular, checking a
// service, hashing a kit or reading backups may outlast the earlier check.
// Recovery always uses the original runner with its own context.
func (s services) duringTrial(m machine, t transaction) services {
	return services{run: func(ctx context.Context, args ...string) ([]byte, error) {
		if len(args) == 0 {
			return nil, errManager
		}
		if args[0] != "show" {
			if err := checkTrial(ctx, m, t); err != nil {
				return nil, err
			}
		}
		return s.run(ctx, args...)
	}}
}

type unit struct {
	load, active, enabled, path, invocation string
	pid                                     int
}

func (u unit) stopped() bool {
	return (u.active == "inactive" || u.active == "failed") && u.pid == 0
}

func (u unit) masked() bool {
	return u.load == "masked" && u.enabled == "masked" && u.stopped()
}

func (u unit) running() bool {
	return u.load == "loaded" && u.active == "active" && u.pid > 1 && runID.MatchString(u.invocation)
}

func (u unit) available() bool {
	return u.load == "loaded" && (u.enabled == "disabled" || u.enabled == "enabled")
}

func (s services) query(ctx context.Context, name string) (unit, error) {
	out, err := s.run(ctx, "show", "--all", "--property=LoadState,ActiveState,UnitFileState,FragmentPath,DropInPaths,NeedDaemonReload,InvocationID,MainPID", name)
	if err != nil {
		return unit{}, errManager
	}
	var fields = map[string]string{}
	for line := range strings.Lines(string(out)) {
		k, v, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if _, duplicate := fields[k]; !ok || duplicate {
			return unit{}, errManager
		}
		fields[k] = v
	}
	u := unit{load: fields["LoadState"], active: fields["ActiveState"], enabled: fields["UnitFileState"], path: fields["FragmentPath"], invocation: fields["InvocationID"]}
	if u.active == "" || fields["DropInPaths"] != "" {
		return unit{}, errManager
	}
	if strings.HasSuffix(name, ".service") && u.load == "loaded" {
		u.pid, err = strconv.Atoi(fields["MainPID"])
		if err != nil || u.pid < 0 {
			return unit{}, errManager
		}
	}
	switch u.load {
	case "not-found", "masked":
		return u, nil
	case "loaded":
		if fields["NeedDaemonReload"] != "no" {
			return unit{}, errManager
		}
		switch name {
		case original:
			if u.path != vendorUnit && u.path != "/lib/systemd/system/"+original {
				return unit{}, errCustom
			}
		case core, agent, guard, timer:
			if u.path != unitsDir+name {
				return unit{}, errManager
			}
		}
		return u, nil
	}
	return unit{}, errManager
}

func (s services) change(ctx context.Context, verb, name string) error {
	if _, err := s.run(ctx, verb, name); err != nil {
		if errors.Is(err, errExpired) {
			return errExpired
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errManager
	}
	return nil
}

func (s services) watchReady(ctx context.Context) error {
	t, err := s.query(ctx, timer)
	if err != nil || t.load != "loaded" || t.enabled != "enabled" || t.active != "active" {
		return errGuard
	}
	g, err := s.query(ctx, guard)
	if err != nil || g.load != "loaded" || g.enabled != "static" {
		return errGuard
	}
	return nil
}

func (s services) noConflict(ctx context.Context) error {
	for _, name := range []string{agent, "tailscaled.socket", "observer-agent-lite.service"} {
		u, err := s.query(ctx, name)
		if err != nil || !u.stopped() || (u.load != "not-found" && u.load != "masked" && u.enabled != "disabled") {
			return errConflict
		}
	}
	return nil
}

func (s services) originalReady(ctx context.Context) (unit, error) {
	u, err := s.query(ctx, original)
	if err != nil || !u.available() || !u.running() {
		return unit{}, errConflict
	}
	return u, nil
}

func (s services) masked(ctx context.Context) error {
	u, err := s.query(ctx, original)
	if err != nil || !u.masked() {
		return errConflict
	}
	return nil
}

func (s services) stopOriginal(ctx context.Context, t transaction) error {
	u, err := s.originalReady(ctx)
	if err != nil || u.invocation != t.Original.Invocation || (u.enabled == "enabled") != t.Original.Enabled {
		return errConflict
	}
	if err := s.change(ctx, "stop", original); err != nil {
		return err
	}
	u, err = s.query(ctx, original)
	if err != nil || !u.available() || !u.stopped() {
		return errConflict
	}
	// A persistent mask closes activation paths across a reboot. Retain
	// the vendor unit and its original enablement links.
	if err := s.change(ctx, "mask", original); err != nil {
		return err
	}
	return s.masked(ctx)
}

func (s services) startFull(ctx context.Context, t transaction) (string, error) {
	if err := s.masked(ctx); err != nil {
		return "", err
	}
	u, err := s.query(ctx, core)
	if err != nil || !u.stopped() || u.load != "loaded" || u.enabled != "disabled" {
		return "", errConflict
	}
	if err = s.change(ctx, "start", core); err != nil {
		return "", err
	}
	u, err = s.query(ctx, core)
	if err != nil || !u.running() || u.enabled != "disabled" {
		return "", errManager
	}
	return u.invocation, nil
}

func (s services) enableFull(ctx context.Context, t transaction) error {
	if t.Original.Enabled {
		if err := s.change(ctx, "enable", core); err != nil {
			return err
		}
	}
	u, err := s.query(ctx, core)
	if err != nil || !u.available() || !u.running() || u.invocation != t.Invocation || (u.enabled == "enabled") != t.Original.Enabled {
		return errManager
	}
	return nil
}

// Stop in dependency order. Re-read the manager after each command, including
// a partial previous rollback. Never unmask the original if the new core can
// still run or is scheduled to start on the next boot.
func (s services) stopNew(ctx context.Context) error {
	for _, name := range []string{agent, core} {
		u, err := s.query(ctx, name)
		if err != nil {
			return err
		}
		if u.load == "not-found" || u.load == "masked" {
			if !u.stopped() {
				return errConflict
			}
			continue
		}
		if !u.available() {
			return errConflict
		}
		if !u.stopped() {
			if err = s.change(ctx, "stop", name); err != nil {
				return err
			}
		}
		if u.enabled == "enabled" {
			if err = s.change(ctx, "disable", name); err != nil {
				return err
			}
		}
		u, err = s.query(ctx, name)
		if err != nil || !u.stopped() || u.enabled != "disabled" {
			return errConflict
		}
	}
	return nil
}

func (s services) restartOriginal(ctx context.Context, wantEnabled bool) (unit, error) {
	u, err := s.query(ctx, original)
	if err != nil {
		return unit{}, err
	}
	if u.masked() {
		if err = s.change(ctx, "unmask", original); err != nil {
			return unit{}, err
		}
		u, err = s.query(ctx, original)
	}
	if err != nil || !u.available() {
		return unit{}, errConflict
	}
	if (u.enabled == "enabled") != wantEnabled {
		verb := "disable"
		if wantEnabled {
			verb = "enable"
		}
		if err = s.change(ctx, verb, original); err != nil {
			return unit{}, err
		}
	}
	if u.stopped() {
		if err = s.change(ctx, "start", original); err != nil {
			return unit{}, err
		}
	}
	u, err = s.originalReady(ctx)
	if err != nil || (u.enabled == "enabled") != wantEnabled {
		return unit{}, errManager
	}
	return u, nil
}
