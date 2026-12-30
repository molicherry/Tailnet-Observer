//go:build linux && amd64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"time"

	up "github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
)

func (h updater) timerReady(ctx context.Context) error {
	if !runID.MatchString(h.id) || templates(false) != nil {
		return errGuard
	}
	for _, suffix := range []string{".service", ".timer"} {
		u, e := h.query(ctx, updateUnit+h.id+suffix)
		if e != nil || u.load != "loaded" || u.path != unitsDir+updateUnit+suffix {
			return errGuard
		}
		if suffix == ".timer" && (u.active != "active" || u.enabled != "enabled") || suffix == ".service" && u.enabled != "static" {
			return errGuard
		}
	}
	return nil
}

// An authorized kit hash is not enough to prove that the services use it.
// Keep the systemd files and user entry points fixed across the exchange.
func (h updater) bindings(ctx context.Context, version, sum string) (string, error) {
	raw, e := readFile(kitDir+"/"+up.Manifest, false, 8192)
	if e != nil || hash(raw) != sum {
		return "", errKit
	}
	files, e := up.SourceDigests(raw, version)
	if e != nil {
		return "", errKit
	}
	for _, link := range []struct{ path, dest string }{
		{"/usr/local/bin/tailnet-observer", kitDir + "/bin/tailnet-observer"},
		{"/usr/local/share/applications/tailnet-observer.desktop", kitDir + "/tailnet-observer.desktop"},
	} {
		name, e := os.Readlink(link.path)
		if e != nil || name != link.dest {
			return "", errKit
		}
	}
	for _, name := range []string{"tailscaled.socket", "observer-agent-lite.service"} {
		u, e := h.query(ctx, name)
		if e != nil || !u.stopped() || u.load != "not-found" && u.load != "masked" && u.enabled != "disabled" {
			return "", errConflict
		}
	}
	migrated := !missing(migrationDir)
	for _, name := range []string{core, agent, guard, timer} {
		if !migrated && (name == guard || name == timer) {
			u, err := h.query(ctx, name)
			if err != nil || u.load != "not-found" || !u.stopped() {
				return "", errConflict
			}
			continue
		}
		got, err := fileHash(ctx, unitsDir+name, false)
		if err != nil || got != files["systemd/"+name] {
			return "", errKit
		}
	}
	if !migrated {
		old, e := h.query(ctx, original)
		if e != nil || old.load != "not-found" || !old.stopped() || !missing(oldDir) || !missing(oldBinary) {
			return "", errConflict
		}
		return "", nil
	}
	if persistentDir(migrationDir) != nil {
		return "", errPersistent
	}
	t, e := h.load()
	if e != nil || t.Phase != committed || h.verifyBackups(ctx, t) != nil || h.prepareRevert(ctx, t) != nil {
		return "", errBackup
	}
	b, e := json.Marshal(t)
	if e != nil {
		return "", errInvalid
	}
	return hash(b), nil
}

func (h updater) service(ctx context.Context, name string) (unit, error) {
	u, e := h.query(ctx, name)
	if e != nil || !u.available() || !u.stopped() && !u.running() {
		return unit{}, errConflict
	}
	if u.running() {
		if name == core {
			if verifyProcess(u, true, "") != nil || !onlyDaemon(ctx, u.pid) {
				return unit{}, errConflict
			}
		} else if name == agent {
			actual, e := os.Stat("/proc/" + strconv.Itoa(u.pid) + "/exe")
			expected, err := os.Lstat(kitDir + "/bin/observer-agent-full")
			if e != nil || err != nil || !trusted(expected, false) || !os.SameFile(actual, expected) {
				return unit{}, errConflict
			}
		} else {
			return unit{}, errConflict
		}
	}
	return u, nil
}

func (h updater) observeLive(ctx context.Context, version, sum string) (up.Baseline, error) {
	var b up.Baseline
	stamp, e := h.bindings(ctx, version, sum)
	if e != nil {
		return b, e
	}
	u, e := h.service(ctx, core)
	if e != nil || !u.running() {
		return b, errConflict
	}
	a, e := h.service(ctx, agent)
	if e != nil || a.active == "failed" {
		return b, errConflict
	}
	local, _, e := observeRelease(ctx, u, true, "", true, version+"-observer-full")
	if e != nil {
		return b, e
	}
	raw, e := json.Marshal(local)
	if e != nil || !digest.MatchString(local.Device) || !digest.MatchString(local.Addresses) {
		return b, errIdentity
	}
	state, e := upgradeState()
	clear(state)
	if e != nil {
		return b, e
	}
	b = up.Baseline{Fingerprint: hash(raw), OldInvocation: u.invocation, Migration: stamp, AutoCore: u.enabled == "enabled", AutoAgent: a.enabled == "enabled", LiveAgent: a.running()}
	return b, nil
}

func (h updater) Ready(ctx context.Context, r up.Record) error {
	swapped, e := h.layouts(ctx, r)
	if e != nil || swapped {
		return errKit
	}
	if e := h.agentFiles(ctx, r, false); e != nil {
		return e
	}
	a, e := verifyUpgrade(h.dir(), time.Now())
	if e != nil || a != r.Approval {
		return up.ErrAuthorization
	}
	if e := h.timerReady(ctx); e != nil {
		return e
	}
	b, e := h.observeLive(ctx, a.FromCore, a.From)
	if e != nil || b != r.Baseline {
		return errors.Join(e, errChanged)
	}
	return nil
}

func (h updater) forward(ctx context.Context, r up.Record) error {
	if e := h.timerReady(ctx); e != nil {
		return e
	}
	now, e := h.Now()
	if e != nil || ctx.Err() != nil || !r.Live(now) {
		return errExpired
	}
	return nil
}

func (h updater) autoService(ctx context.Context, r up.Record, name string) (unit, error) {
	u, e := h.service(ctx, name)
	want := r.Baseline.AutoCore
	if name == agent {
		want = r.Baseline.AutoAgent
	}
	if e != nil || (u.enabled == "enabled") != want {
		return unit{}, errChanged
	}
	return u, nil
}

func (h updater) stopUnit(ctx context.Context, r up.Record, name string, trial bool) error {
	u, e := h.autoService(ctx, r, name)
	if e != nil {
		return e
	}
	if u.stopped() {
		return nil
	}
	if trial {
		if name == core && u.invocation != r.Baseline.OldInvocation {
			return errChanged
		}
		if e := h.forward(ctx, r); e != nil {
			return e
		}
	}
	if e := h.change(ctx, "stop", name); e != nil {
		return e
	}
	u, e = h.autoService(ctx, r, name)
	if e != nil || !u.stopped() {
		return errConflict
	}
	return nil
}

func (h updater) quiet(ctx context.Context, r up.Record) error {
	for _, name := range []string{agent, core} {
		u, e := h.autoService(ctx, r, name)
		if e != nil || !u.stopped() {
			return errConflict
		}
	}
	if !missing("/run/tailscale") {
		return errResources
	}
	return released(ctx)
}

func (h updater) Stop(ctx context.Context, r up.Record) error {
	if e := h.backups(ctx, r); e != nil {
		return e
	}
	if e := h.stopUnit(ctx, r, agent, true); e != nil {
		return e
	}
	b, e := h.observeLive(ctx, r.Approval.FromCore, r.Approval.From)
	want := r.Baseline
	want.LiveAgent = false
	if e != nil || b != want {
		return errChanged
	}
	if e := h.stopUnit(ctx, r, core, true); e != nil {
		return e
	}
	return h.quiet(ctx, r)
}

func (h updater) Exchange(ctx context.Context, r up.Record) error {
	if yes, e := h.layouts(ctx, r); e != nil || yes {
		return errKit
	}
	if h.backups(ctx, r) != nil {
		return errBackup
	}
	migration, e := h.bindings(ctx, r.Approval.FromCore, r.Approval.From)
	if e != nil || migration != r.Baseline.Migration {
		return errChanged
	}
	if e := h.quiet(ctx, r); e != nil {
		return e
	}
	data, e := upgradeState()
	same := e == nil && hash(data) == r.Quiescent
	clear(data)
	if !same {
		return errChanged
	}
	if e := h.forward(ctx, r); e != nil {
		return e
	}
	if r.Approval.UpdatesAgentUnit() {
		if e := h.agentFiles(ctx, r, false); e != nil {
			return e
		}
		if e := h.quiet(ctx, r); e != nil {
			return e
		}
		if e := h.forward(ctx, r); e != nil {
			return e
		}
	}
	return h.exchangeDirs()
}

func (h updater) startCore(ctx context.Context, r up.Record, trial bool) (string, error) {
	version, sum := r.Approval.FromCore, r.Approval.From
	if trial {
		version, sum = r.Approval.ToCore, r.Approval.To
	}
	if e := h.quiet(ctx, r); e != nil {
		return "", e
	}
	stamp, e := h.bindings(ctx, version, sum)
	if e != nil || stamp != r.Baseline.Migration {
		return "", errChanged
	}
	data, e := upgradeState()
	ok := e == nil && (!trial || hash(data) == r.Quiescent)
	clear(data)
	if !ok {
		return "", errFormat
	}
	if trial {
		if e := h.forward(ctx, r); e != nil {
			return "", e
		}
	}
	if e := h.change(ctx, "start", core); e != nil {
		return "", e
	}
	ready, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var invocation string
	for {
		u, e := h.autoService(ready, r, core)
		if e != nil || !u.running() || invocation != "" && u.invocation != invocation {
			return "", errManager
		}
		invocation = u.invocation
		if trial {
			at, e := h.Now()
			if e != nil || !r.Live(at) {
				return "", errExpired
			}
		}
		if !missing(socketPath) {
			b, e := h.observeLive(ready, version, sum)
			if e == nil {
				want := r.Baseline
				want.LiveAgent = false
				want.OldInvocation = invocation
				if b != want {
					return "", errIdentity
				}
				return invocation, nil
			}
			if !errors.Is(e, errPending) && !errors.Is(e, errLocal) {
				return "", e
			}
		}
		select {
		case <-ready.Done():
			return "", errIdentity
		case <-time.After(time.Second):
		}
	}
}
func (h updater) Start(ctx context.Context, r up.Record) (string, error) {
	if yes, e := h.layouts(ctx, r); e != nil || !yes {
		return "", errKit
	}
	if e := h.agentFiles(ctx, r, true); e != nil {
		return "", e
	}
	return h.startCore(ctx, r, true)
}

func (h updater) Check(ctx context.Context, r up.Record) error {
	if e := h.forward(ctx, r); e != nil {
		return e
	}
	if e := h.agentFiles(ctx, r, true); e != nil {
		return e
	}
	current, e := h.observeLive(ctx, r.Approval.ToCore, r.Approval.To)
	want := r.Baseline
	want.OldInvocation = r.NewInvocation
	want.LiveAgent = r.Stage == up.Confirming && want.LiveAgent
	if e != nil || current != want {
		return errors.Join(e, errIdentity)
	}
	return nil
}

func (h updater) startAgent(ctx context.Context, r up.Record, trial bool) error {
	a, e := h.autoService(ctx, r, agent)
	if e != nil {
		return e
	}
	if a.running() == r.Baseline.LiveAgent {
		return nil
	}
	if !r.Baseline.LiveAgent {
		return errConflict
	}
	if trial {
		if e := h.forward(ctx, r); e != nil {
			return e
		}
	}
	if e := h.change(ctx, "start", agent); e != nil {
		return e
	}
	a, e = h.autoService(ctx, r, agent)
	if e != nil || !a.running() {
		return errManager
	}
	return nil
}

func (h updater) Resume(ctx context.Context, r up.Record) error {
	if yes, e := h.layouts(ctx, r); e != nil || !yes {
		return errKit
	}
	if e := h.backups(ctx, r); e != nil {
		return e
	}
	if e := h.agentFiles(ctx, r, true); e != nil {
		return e
	}
	return h.startAgent(ctx, r, true)
}

func (h updater) Restore(ctx context.Context, r up.Record) error {
	if r.Stage != up.Recovering || r.ID != h.id {
		return up.ErrState
	}
	swapped, e := h.layouts(ctx, r)
	if e != nil {
		return e
	}
	if e := h.backups(ctx, r); e != nil {
		return e
	}
	if e := h.agentFiles(ctx, r, swapped); e != nil {
		return e
	}
	version, sum := r.Approval.FromCore, r.Approval.From
	if swapped {
		version, sum = r.Approval.ToCore, r.Approval.To
	}
	before, e := h.bindings(ctx, version, sum)
	if e != nil || before != r.Baseline.Migration {
		return errChanged
	}
	if swapped {
		if r.Quiescent == "" {
			return errBackup
		}
		if e := h.stopUnit(ctx, r, agent, false); e != nil {
			return e
		}
		if e := h.stopUnit(ctx, r, core, false); e != nil {
			return e
		}
		if e := h.quiet(ctx, r); e != nil {
			return e
		}
		data, e := upgradeState()
		clear(data)
		if e != nil {
			return e
		}
		if e := h.exchangeDirs(); e != nil {
			return e
		}
		if yes, e := h.layouts(ctx, r); e != nil || yes {
			return errKit
		}
		if e := h.agentFiles(ctx, r, false); e != nil {
			return e
		}
	}
	u, e := h.autoService(ctx, r, core)
	if e != nil {
		return e
	}
	if !u.running() {
		if e := h.stopUnit(ctx, r, agent, false); e != nil {
			return e
		}
		if _, e := h.startCore(ctx, r, false); e != nil {
			return e
		}
	}
	// A running, verified prior service is never restarted just to roll back.
	current, e := h.observeLive(ctx, r.Approval.FromCore, r.Approval.From)
	want := r.Baseline
	want.OldInvocation = current.OldInvocation
	want.LiveAgent = current.LiveAgent
	if e != nil || current != want {
		return errIdentity
	}
	if !r.Baseline.LiveAgent && current.LiveAgent {
		if e := h.stopUnit(ctx, r, agent, false); e != nil {
			return e
		}
	}
	if e := h.startAgent(ctx, r, false); e != nil {
		return e
	}
	current, e = h.observeLive(ctx, r.Approval.FromCore, r.Approval.From)
	want.LiveAgent = r.Baseline.LiveAgent
	if e != nil || current != want {
		return errIdentity
	}
	return nil
}
