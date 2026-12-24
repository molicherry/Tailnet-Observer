package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

type refreshLab struct {
	*mockWindows
	set    refreshSet
	e      refreshEngine
	before winRecord
	moves  int
	stopAt int
}

func (l *refreshLab) inspect(ctx context.Context, s refreshSlot) (refreshImage, error) {
	return l.set[s], ctx.Err()
}

func (l *refreshLab) move(ctx context.Context, a, b refreshSlot) error {
	if l.u.running || !l.set[a].valid() || l.set[b] != (refreshImage{}) {
		return errKit
	}
	l.set[b], l.set[a] = l.set[a], refreshImage{}
	l.moves++
	if l.moves == l.stopAt {
		return errKit
	}
	return ctx.Err()
}

func (l *refreshLab) pin(ctx context.Context, i refreshImage) (func() error, error) {
	if l.set[liveImage] != i {
		return nil, errKit
	}
	return func() error { return nil }, ctx.Err()
}

func newRefreshLab(t *testing.T) *refreshLab {
	t.Helper()
	h := syntheticWindows(t, true)
	h.sameDevice()
	h.must(t, "begin", awaitingIdentity)
	h.must(t, "verify", verified)
	h.must(t, "confirm", committed)
	r, err := h.vault.load()
	if err != nil {
		t.Fatal(err)
	}
	l := &refreshLab{mockWindows: h, before: r}
	l.set[liveImage] = refreshImage{release.RevisionFullManifest, r.Kit, r.Trial.Original.Daemon}
	l.set[stagedImage] = refreshImage{hash([]byte("new manifest")), hash([]byte("new kit")), hash([]byte("new daemon"))}
	l.e = refreshEngine{&winMachine{host: h, vault: h.vault, kit: r.Kit, preserve: true, daemon: r.Trial.Original.Daemon}, l, l.set[stagedImage].Manifest}
	h.transitions = nil
	return l
}

func (l *refreshLab) action(t *testing.T, action string) error {
	t.Helper()
	r, err := l.vault.load()
	if err != nil {
		t.Fatal(err)
	}
	handled, err := l.e.run(t.Context(), r, action)
	if !handled {
		t.Fatal("not handled", action)
	}
	return err
}

func (l *refreshLab) restoredCore(t *testing.T) {
	t.Helper()
	r, err := l.vault.load()
	want := l.before
	want.Trial.Invocation = l.u.instance
	if err != nil || r != want || !l.u.running || !l.u.full || !l.u.automatic || l.set[liveImage].Kit != want.Kit ||
		l.set[priorImage] != (refreshImage{}) || l.set[stagedImage].Manifest != l.e.target ||
		l.e.m.frozen(t.Context(), r.Trial, requireFrozen) != nil {
		t.Fatal("old core or current state not restored", err)
	}
	if _, pending, err := l.vault.pendingRefresh(l.e.target); err != nil || pending {
		t.Fatal(pending, err)
	}
}

func TestCoreRefreshCommit(t *testing.T) {
	l := newRefreshLab(t)
	old, next := l.set[0], l.set[1]
	if err := l.action(t, "update-check"); err != nil || len(l.transitions) != 0 || l.moves != 0 {
		t.Fatal(err)
	}
	for _, action := range []string{"update-start", "watch", "update-confirm"} {
		if err := l.action(t, action); err != nil {
			t.Fatal(action, err)
		}
	}
	r, err := l.vault.load()
	if err != nil || r.Kit != next.Kit || r.Trial.Original.Daemon != next.Daemon || r.Trial.Original.Identity != l.before.Trial.Original.Identity ||
		r.Trial.Invocation != l.u.instance || !l.u.running || l.set[0] != next || l.set[2] != old || l.e.m.frozen(t.Context(), r.Trial, requireFrozen) != nil {
		t.Fatal("wrong handoff", err)
	}
	if _, pending, err := l.vault.pendingRefresh(l.e.target); err != nil || pending {
		t.Fatal("unconfirmed")
	}
	if err := l.action(t, "update-confirm"); err == nil {
		t.Fatal("duplicate confirmation")
	}
}

func TestCoreRefreshInterruption(t *testing.T) {
	// Manually stop the sequence after each durable transition. The real
	// recovery tick sees only disk state and the current SCM observation.
	steps := []string{"pending", "stopped", "archived", "installed", "bound", "started", "state-advanced", "journal", "ready-stop", "ready-timeout", "ready-reboot", "explicit", "late-confirm"}
	for n, name := range steps {
		t.Run(name, func(t *testing.T) {
			l := newRefreshLab(t)
			ctx := t.Context()
			r, err := l.e.prepare(ctx, l.before)
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			must(err)
			must(l.vault.storeRefresh(r, l.e.target, false))
			if n >= 1 {
				_, err = l.change(ctx, l.u, stopCore, true)
				must(err)
			}
			if n >= 2 {
				must(l.move(ctx, liveImage, priorImage))
			}
			if n >= 3 {
				must(l.move(ctx, stagedImage, liveImage))
			}
			if n >= 4 {
				must(l.e.m.bindStopped(ctx, r, true))
			}
			if n >= 5 {
				_, err = l.change(ctx, l.u, restartCommittedCore, true)
				must(err)
			}
			if n >= 6 {
				l.writeSlot(t, l.before.Trial, 1, syntheticUpdated)
				l.raw = []byte(syntheticUpdated)
			}
			if n >= 7 {
				must(l.vault.save(r.record(true, l.u.instance)))
			}
			if n >= 8 {
				r.Ready = l.u.instance
				must(l.vault.storeRefresh(r, l.e.target, true))
			}
			action := "watch"
			switch name {
			case "ready-stop":
				action = "guard-stop"
			case "ready-timeout":
				l.at.Uptime += window
			case "ready-reboot":
				l.at.Boot = hash([]byte("reboot"))
			case "explicit":
				action = "update-rollback"
			case "late-confirm":
				l.at.UTC += int64(window / time.Second)
				action = "update-confirm"
			}
			err = l.action(t, action)
			if action == "update-confirm" {
				if !errors.Is(err, errExpired) {
					t.Fatal("late approval", err)
				}
			} else {
				must(err)
			}
			l.restoredCore(t)
			if n >= 6 && string(l.raw) != syntheticUpdated {
				t.Fatal("rewound advanced state")
			}
		})
	}
}

func TestCoreRefreshFault(t *testing.T) {
	for _, test := range []string{"move1", "move2", "stop", "start", "drift", "policy", "expired", "guard", "source", "target", "extra", "receipt", "backup", "ambiguous"} {
		t.Run(test, func(t *testing.T) {
			l := newRefreshLab(t)
			switch test {
			case "move1":
				l.stopAt = 1
			case "move2":
				l.stopAt = 2
			case "start", "stop", "drift":
				l.trap = func(op winChange) error {
					if test == "drift" && op == restartCommittedCore {
						l.live.Network = hash([]byte("other network"))
						l.trap = func(winChange) error { l.live = l.base.Identity; return nil }
						return nil
					}
					if test == "start" && op == restartCommittedCore || test == "stop" && op == stopCore {
						l.trap = nil
						return errNative
					}
					return nil
				}
			case "policy":
				l.live.Policy.DNS = !l.live.Policy.DNS
			case "expired":
				l.at.UTC = 0
			case "guard":
				l.offline = true
			case "source":
				l.set[0].Manifest = hash([]byte("unknown old image"))
			case "target":
				l.set[1].Manifest = hash([]byte("other signed update"))
			case "extra":
				l.set[2] = l.set[0]
			case "receipt":
				l.raw = []byte(syntheticUpdated)
			case "backup":
				l.before.Trial.Before = hash([]byte("wrong backup"))
				if err := l.vault.save(l.before); err != nil {
					t.Fatal(err)
				}
			case "ambiguous":
				l.set[1].Daemon = l.set[0].Daemon
			}
			if err := l.action(t, "update-start"); err == nil {
				t.Fatal("accepted invalid update")
			}
			switch test {
			case "start", "stop", "drift", "move1", "move2":
				l.restoredCore(t)
			default:
				if len(l.transitions) != 0 || l.moves != 0 {
					t.Fatal("mutated before verification")
				}
			}
		})
	}
}

func TestCoreRefreshExcludesOtherWriters(t *testing.T) {
	l := newRefreshLab(t)
	if err := l.action(t, "update-start"); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"begin", "rollback", "confirm", "update-start", "update-check", "status"} {
		if l.action(t, action) == nil {
			t.Fatal("parallel action accepted", action)
		}
	}
	l.live.Addresses = hash([]byte("address drift"))
	if l.action(t, "update-confirm") == nil {
		t.Fatal("accepted drift")
	}
	l.live = l.base.Identity
	if err := l.action(t, "update-rollback"); err != nil {
		t.Fatal(err)
	}
	l.restoredCore(t)
}
