//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

type managedLab struct {
	*refreshLab
	engine    managedEngine
	kind      windowsfull.ManagedKind
	id        string
	old, next refreshImage
}

func newManagedLab(t *testing.T, kind windowsfull.ManagedKind, first bool) *managedLab {
	t.Helper()
	return managedLabForSource(t, kind, first, false)
}

func managedLabForSource(t *testing.T, kind windowsfull.ManagedKind, first, quality bool) *managedLab {
	t.Helper()
	return labForRelease(t, kind, first, quality, false)
}

func labForRelease(t *testing.T, kind windowsfull.ManagedKind, first, quality, path bool) *managedLab {
	t.Helper()
	if first && (quality || path) || quality && path {
		t.Fatal("ambiguous source")
	}
	source := ""
	switch {
	case first && kind == windowsfull.ManagedClean:
		source = windowsfull.CleanFirst
	case quality && kind == windowsfull.ManagedClean:
		source = windowsfull.CleanQuality
	case quality:
		source = windowsfull.ManagedQualityFull
	case path && kind == windowsfull.ManagedClean:
		source = windowsfull.CleanPath
	case path:
		source = windowsfull.ManagedPathFull
	}
	return managedGeneration(t, kind, source)
}

func managedGeneration(t *testing.T, kind windowsfull.ManagedKind, source string) *managedLab {
	t.Helper()
	var l *refreshLab
	if kind == windowsfull.ManagedClean {
		h := syntheticWindows(t, true)
		h.sameDevice()
		h.u.full = true
		h.preserve = false
		l = &refreshLab{mockWindows: h}
		if source == "" {
			source = windowsfull.CleanDesktop
		}
		l.set[0] = refreshImage{source, hash([]byte("prior MSI")), hash([]byte("prior executable"))}
		l.set[1] = refreshImage{windowsupdate.Clean, hash([]byte("new MSI")), hash([]byte("new executable"))}
		l.e = refreshEngine{m: &winMachine{host: h, vault: h.vault, preserve: true}, disk: l, target: l.set[1].Manifest}
	} else {
		l = newRefreshLab(t)
		if source != "" {
			l.set[liveImage].Manifest = source
		}
		l.set[1].Manifest = windowsupdate.Full
		l.e.target = l.set[1].Manifest
	}
	e := managedEngine{refreshEngine: l.e, private: newWinVault(t), guard: l.guard}
	old := l.set[0]
	e.registration = func(ctx context.Context, k windowsfull.ManagedKind, i refreshImage, gap bool, expected string) (string, error) {
		var stamp string
		if k == windowsfull.ManagedOwner {
			stamp = hash([]byte("original recovery guard"))
		}
		if k != kind || i != old || gap != (l.set[liveImage] == (refreshImage{})) || (expected != "" && expected != stamp) {
			return "", errRegistration
		}
		return stamp, ctx.Err()
	}
	return &managedLab{l, e, kind, hash([]byte(t.Name()))[:32], old, l.set[1]}
}

func (m *managedLab) plan(t *testing.T) managedRecord {
	t.Helper()
	r, err := m.engine.prepareManaged(t.Context(), m.kind, m.id)
	if err != nil || !r.validUpdate() || len(m.transitions) != 0 || m.moves != 0 {
		t.Fatal("preparation", err)
	}
	return r
}
func (m *managedLab) started(t *testing.T) managedRecord {
	t.Helper()
	if err := m.engine.beginManaged(t.Context(), m.plan(t)); err != nil {
		t.Fatal("start", err)
	}
	r, ok, err := m.engine.private.managedPending()
	if err != nil || !ok || r.Ready == "" || m.set[0] != m.next || r.Stopped == "" || !m.u.running || m.set[priorImage] != m.old {
		t.Fatal("not ready", err)
	}
	return r
}
func (m *managedLab) done(t *testing.T, kept bool) {
	t.Helper()
	if _, ok, err := m.engine.private.managedPending(); err != nil || ok {
		t.Fatal("pending after completion", err)
	}
	want := m.old
	if kept {
		want = m.next
	}
	if !m.u.full || !m.u.running || !m.u.automatic || m.set[0] != want || m.restored != 0 || m.missing {
		t.Fatal("bad result")
	}
	if m.kind == windowsfull.ManagedOwner {
		v, err := m.vault.load()
		if err != nil || v.Kit != want.Kit || v.Trial.Original.Daemon != want.Daemon || v.Trial.Invocation != m.u.instance || v.Trial.Original.Identity != m.before.Trial.Original.Identity || m.engine.m.frozen(t.Context(), v.Trial, requireFrozen) != nil {
			t.Fatal("wrong ownership or receipt", err)
		}
	} else if files, err := os.ReadDir(m.vault.dir); err != nil || len(files) != 0 {
		t.Fatal("clean install gained an original migration", err)
	}
}

func TestManagedRefresh(t *testing.T) {
	for _, kind := range []windowsfull.ManagedKind{windowsfull.ManagedClean, windowsfull.ManagedOwner} {
		for _, action := range []string{"confirm", "cancel", "timeout", "reboot", "restart", "clock-backwards"} {
			t.Run(string(kind)+"/"+action, func(t *testing.T) {
				ctx := t.Context()
				m := newManagedLab(t, kind, action == "confirm")
				r := m.started(t)
				switch action {
				case "confirm":
					if err := m.engine.keep(ctx, r); err != nil {
						t.Fatal(err)
					}
					m.done(t, true)
					if err := m.engine.current(ctx, m.kind); err != nil {
						t.Fatal("read-only reopen", err)
					}
					if m.engine.keep(ctx, r) == nil {
						t.Fatal("replayed confirmation")
					}
					return
				case "timeout":
					m.at.Uptime += 15 * time.Minute
				case "reboot":
					m.at.Boot = hash([]byte("second boot"))
				case "restart":
					m.u.instance = hash([]byte("new process"))[:32]
				case "clock-backwards":
					m.at.UTC--
				}
				if action != "cancel" && m.engine.keep(ctx, r) == nil {
					t.Fatal("confirmed stale process")
				}
				if err := m.engine.restoreManaged(ctx, r, action == "cancel"); err != nil {
					t.Fatal(err)
				}
				m.done(t, false)
			})
		}
	}
}

func TestManagedInterruption(t *testing.T) {
	for _, kind := range []windowsfull.ManagedKind{windowsfull.ManagedOwner, windowsfull.ManagedClean} {
		for n, boundary := range []string{"before-stop", "stopped", "backup", "first-rename", "second-rename", "handoff", "running", "record"} {
			t.Run(string(kind)+"/"+boundary, func(t *testing.T) {
				ctx := t.Context()
				m := newManagedLab(t, kind, false)
				r := m.plan(t)
				must := func(e error) {
					t.Helper()
					if e != nil {
						t.Fatal(e)
					}
				}
				must(m.engine.private.putManaged(r, false))
				if n >= 1 {
					_, err := m.change(ctx, m.u, stopCore, true)
					must(err)
				}
				if n >= 2 {
					must(m.engine.snapshot(ctx, &r, true))
					must(m.engine.private.putManaged(r, true))
				}
				if n >= 3 {
					must(m.move(ctx, liveImage, priorImage))
				}
				if n >= 4 {
					must(m.move(ctx, stagedImage, liveImage))
				}
				if n >= 5 && r.owned() {
					must(m.e.m.rebindReceipt(ctx, r.coreRefresh, true, func(ctx context.Context, _ transaction) (winUnit, error) { return m.engine.service(ctx, r.Layout) }))
				}
				if n >= 6 {
					_, err := m.change(ctx, m.u, restartCommittedCore, true)
					must(err)
				}
				if n >= 7 {
					must(m.engine.recordInstance(ctx, r, true, m.u.instance))
				}
				recovered, pending, err := m.engine.private.managedPending()
				if err != nil || !pending {
					t.Fatal(err)
				}
				if _, err = m.engine.ready(ctx, recovered); err == nil {
					t.Fatal("partial update was committable")
				}
				must(m.engine.restoreManaged(ctx, recovered, false))
				m.done(t, false)
			})
		}
	}
}

func TestManagedDenials(t *testing.T) {
	for _, kind := range []windowsfull.ManagedKind{windowsfull.ManagedOwner, windowsfull.ManagedClean} {
		for _, name := range []string{"unknown", "wrong-kind", "wrong-target", "missing", "layout", "guard", "registration", "logged-out", "unattended", "occupied", "identity", "record", "replaced", "deadline", "backup"} {
			t.Run(string(kind)+"/"+name, func(t *testing.T) {
				ctx := t.Context()
				m := newManagedLab(t, kind, false)
				switch name {
				case "unknown":
					m.set[0].Manifest = hash([]byte("newer than updater"))
				case "wrong-kind":
					m.set[0].Manifest = release.RevisionFullManifest
					if kind == windowsfull.ManagedOwner {
						m.set[0].Manifest = windowsfull.CleanFirst
					}
				case "wrong-target":
					m.set[1].Manifest = hash([]byte("unknown target"))
				case "missing":
					m.missing = true
				case "layout":
					m.u.automatic = false
				case "registration":
					m.engine.registration = func(context.Context, windowsfull.ManagedKind, refreshImage, bool, string) (string, error) {
						return "", errRegistration
					}
				case "logged-out":
					m.pending = true
				case "unattended":
					m.live.Policy.Unattended = false
				case "occupied":
					m.set[2] = m.set[0]
				}
				r, err := m.engine.prepareManaged(ctx, kind, m.id)
				if err == nil {
					switch name {
					case "guard":
						m.offline = true
					case "identity":
						m.live.Policy.Routes = !m.live.Policy.Routes
					case "record":
						r.Source.Kit = "invalid"
					case "replaced":
						m.u.instance = hash([]byte("intervening restart"))[:32]
					case "deadline":
						m.at.UTC += 900
					case "backup":
						if err := os.Remove(filepath.Join(m.engine.private.dir, r.backupName(false))); err != nil {
							t.Fatal(err)
						}
					default:
						t.Fatal("unexpectedly prepared")
					}
					err = m.engine.beginManaged(ctx, r)
				}
				if err == nil || len(m.transitions) != 0 || m.moves != 0 {
					t.Fatal("changed network despite failed check", err)
				}
			})
		}
	}
}

func TestManagedAutomaticRecovery(t *testing.T) {
	for _, kind := range []windowsfull.ManagedKind{windowsfull.ManagedClean, windowsfull.ManagedOwner} {
		for _, step := range []string{"stop", "first", "second", "start", "identity"} {
			t.Run(string(kind)+"/"+step, func(t *testing.T) {
				m := newManagedLab(t, kind, false)
				switch step {
				case "first":
					m.stopAt = 1
				case "second":
					m.stopAt = 2
				default:
					m.trap = func(op winChange) error {
						if step == "identity" && op == restartCommittedCore {
							m.live.Policy.DNS = m.set[0] == m.next != m.base.Identity.Policy.DNS
						}
						if step == "stop" && op == stopCore || step == "start" && op == restartCommittedCore {
							m.trap = nil
							return errors.New("synthetic lost reply")
						}
						return nil
					}
				}
				if err := m.engine.beginManaged(t.Context(), m.plan(t)); err == nil {
					t.Fatal("unexpected success")
				}
				m.done(t, false)
			})
		}
	}
}
