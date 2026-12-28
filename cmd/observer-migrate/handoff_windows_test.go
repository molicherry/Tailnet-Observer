package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (h *mockWindows) previousUpdate(ctx context.Context, _ string, _ refreshImage, _ winRecord) error {
	return errors.Join(ctx.Err(), h.previousErr)
}

type mockWindows struct {
	previousErr error
	*lab
	u                       winUnit
	vault                   winVault
	originalSum, kitSum     string
	raw                     []byte
	missing, dirty, offline bool
	untrustedParent         bool
	preserve                bool
	transitions             []winChange
	trap                    func(winChange) error
	restored                int
}

func syntheticWindows(t *testing.T, automatic bool) *mockWindows {
	t.Helper()
	return mockWithVault(newWinVault(t), automatic)
}

func mockWithVault(d winVault, automatic bool) *mockWindows {
	l := newLab()
	l.base.Enabled = automatic
	l.base.Version = "1.106.4"
	return &mockWindows{lab: l, vault: d,
		u:      winUnit{automatic: automatic, running: true, layout: hash([]byte("static service layout")), instance: l.base.Invocation},
		kitSum: hash([]byte("signed trial files")), originalSum: hash([]byte("stock verified image")),
		raw: []byte(`{"_machinekey":"synthetic-running"}`)}
}

func (h *mockWindows) clock() (stamp, error) { return h.at, nil }
func (h *mockWindows) guard(ctx context.Context) error {
	if h.offline {
		return errWinGuard
	}
	return ctx.Err()
}
func (h *mockWindows) kit(ctx context.Context, preserve bool) (string, string, error) {
	if preserve {
		return h.kitSum, hash([]byte("signed same-device daemon")), ctx.Err()
	}
	return h.kitSum, "", ctx.Err()
}

func (h *mockWindows) sharedStore(ctx context.Context) ([]byte, error) {
	if h.untrustedParent {
		return nil, errStore
	}
	return h.store(ctx)
}
func (h *mockWindows) original(ctx context.Context) (string, string, error) {
	return h.base.Version, h.originalSum, ctx.Err()
}
func (h *mockWindows) profile(ctx context.Context, prepare bool) error {
	if h.dirty {
		return errProfile
	}
	h.dirty = prepare
	return ctx.Err()
}
func (h *mockWindows) store(ctx context.Context) ([]byte, error) {
	if h.missing {
		return nil, os.ErrNotExist
	}
	return bytes.Clone(h.raw), ctx.Err()
}
func (h *mockWindows) canReplaceMissing(ctx context.Context) error {
	if !h.missing || h.untrustedParent {
		return errStore
	}
	return ctx.Err()
}
func (h *mockWindows) replaceMissing(ctx context.Context, b []byte) error {
	if h.canReplaceMissing(ctx) != nil || h.u.running {
		return errStore
	}
	h.restored++
	h.raw = bytes.Clone(b)
	h.missing = false
	return ctx.Err()
}
func (h *mockWindows) unit(ctx context.Context) (winUnit, error) { return h.u, ctx.Err() }
func (h *mockWindows) observe(ctx context.Context, u winUnit, _ winObservation) (identity, string, error) {
	if !u.running || u != h.u {
		return identity{}, "", errNative
	}
	if u.full {
		if h.pending {
			return identity{}, "", errPending
		}
		return h.live, "trial", ctx.Err()
	}
	return h.base.Identity, h.base.Version, ctx.Err()
}

func (h *mockWindows) change(ctx context.Context, from winUnit, op winChange, auto bool) (winUnit, error) {
	if ctx.Err() != nil || from != h.u {
		return winUnit{}, errNative
	}
	target, _, err := targetUnit(from, op, auto)
	if err != nil {
		return winUnit{}, err
	}
	if op == stopCore {
		target.instance = ""
		if !from.full {
			h.raw = []byte(`{"_machinekey":"synthetic-final"}`)
			if h.preserve {
				h.raw = []byte(syntheticStopped)
			}
		}
	}
	if op == startCore || op == restartCommittedCore {
		target.instance = hash([]byte(fmt.Sprint(len(h.transitions))))[:32]
	}
	h.u = target
	h.transitions = append(h.transitions, op)
	if h.trap != nil {
		if err := h.trap(op); err != nil {
			return winUnit{}, err
		}
	}
	return h.u, nil
}

func (h *mockWindows) do(t *testing.T, action string) (transaction, error) {
	t.Helper()
	r, err := h.vault.load()
	if err != nil {
		t.Fatal(err)
	}
	c := command{action: action, id: r.Trial.ID, expected: demoNode}
	if h.preserve {
		c.preserve = action == "plan" || action == "begin"
		c.expected = "original-client"
	}
	return winAction(t.Context(), h, h.vault, c)
}

func (h *mockWindows) must(t *testing.T, action, phase string) transaction {
	t.Helper()
	tx, err := h.do(t, action)
	if err != nil || tx.Phase != phase {
		t.Fatalf("%s: %v (%s, expected %s)", action, err, tx.Phase, phase)
	}
	return tx
}

func (h *mockWindows) checkOriginal(t *testing.T) {
	t.Helper()
	if !h.u.running || h.u.full || h.u.automatic != h.base.Enabled || h.missing {
		t.Fatal("original service lost")
	}
}

func TestWinHandoffLifecycle(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("automatic-%t", enabled), func(t *testing.T) {
			h := syntheticWindows(t, enabled)
			h.must(t, "plan", "")
			if len(h.transitions) != 0 || h.dirty {
				t.Fatal("plan changed host")
			}
			tx := h.must(t, "begin", waiting)
			if !h.u.running || !h.u.full || h.u.automatic || !h.dirty || tx.Before == tx.Stopped || !digest.MatchString(tx.Before) || tx.Stopped != hash(h.raw) {
				t.Fatal("missing protected snapshot or wrong candidate policy")
			}
			h.pending = true
			h.must(t, "watch", waiting)
			if x, e := h.do(t, "verify"); x.Phase != waiting || !errors.Is(e, errPending) {
				t.Fatal("pending login", e)
			}
			h.pending = false
			if h.must(t, "watch", waiting).Candidate != h.live.Node {
				t.Fatal("first identity not pinned")
			}
			if _, e := h.do(t, "confirm"); !errors.Is(e, errState) {
				t.Fatal("confirmation without identity proof")
			}
			h.must(t, "verify", verified)
			h.must(t, "confirm", committed)
			if h.u.automatic != enabled || !h.u.full {
				t.Fatal("startup not restored")
			}
			h.at.UTC += 3600
			h.must(t, "watch", committed)
			// Recovery cannot depend on a functional candidate or its manifest.
			h.kitSum = ""
			h.must(t, "rollback", restored)
			h.checkOriginal(t)
			h.must(t, "watch", restored)
			h.must(t, "rollback", restored)
			if _, e := h.do(t, "begin"); e == nil {
				t.Fatal("reused existing profile")
			}
		})
	}
}

func TestWinHandoffBlocksBeforeStop(t *testing.T) {
	for name, breakPlan := range map[string]func(*mockWindows){
		"unsafe-format":        func(h *mockWindows) { h.raw = []byte("{}") },
		"nonstandard-original": func(h *mockWindows) { h.base.Version = "1.107.0" },
		"no-guard":             func(h *mockWindows) { h.offline = true },
		"occupied-profile":     func(h *mockWindows) { h.dirty = true },
		"invalid-signed-set":   func(h *mockWindows) { h.kitSum = "unknown" },
		"invalid-service":      func(h *mockWindows) { h.u.layout = "" },
		"wrong-platform-role":  func(h *mockWindows) { h.base.Identity.Policy.SSH = true },
	} {
		t.Run(name, func(t *testing.T) {
			h := syntheticWindows(t, true)
			breakPlan(h)
			if tx, err := h.do(t, "begin"); err == nil || tx.ID != "" || len(h.transitions) > 0 {
				t.Fatal("started unsafe trial")
			}
			h.checkOriginal(t)
		})
	}
}

func TestWinHandoffRollback(t *testing.T) {
	for name, adjust := range map[string]func(*mockWindows){
		"expired":        func(h *mockWindows) { h.at.UTC += int64(window / time.Second) },
		"sleep":          func(h *mockWindows) { h.at.Uptime += window },
		"reboot":         func(h *mockWindows) { h.at.Boot = hash([]byte("next boot")) },
		"wall-back":      func(h *mockWindows) { h.at.UTC-- },
		"missing-state":  func(h *mockWindows) { h.missing = true; h.at.Uptime += window },
		"wrong-network":  func(h *mockWindows) { h.live.Network = hash([]byte("other")) },
		"old-identity":   func(h *mockWindows) { h.live.Node = h.base.Identity.Node },
		"preference":     func(h *mockWindows) { h.live.Policy.Unattended = true },
		"restarted":      func(h *mockWindows) { h.u.instance = demoRun },
		"process-exit":   func(h *mockWindows) { h.u.running = false; h.u.instance = "" },
		"identity-drift": func(h *mockWindows) { h.live.Node = hash([]byte("not verified")) },
	} {
		t.Run(name, func(t *testing.T) {
			h := syntheticWindows(t, true)
			h.must(t, "begin", waiting)
			h.must(t, "verify", verified)
			adjust(h)
			if x, err := h.do(t, "watch"); err == nil || x.Phase != restored {
				t.Fatal("failed to roll back", x.Phase, err)
			}
			if (h.restored == 1) != (name == "missing-state") {
				t.Fatal("restored over existing state")
			}
			h.checkOriginal(t)
		})
	}
}

func TestWinHandoffBoundaries(t *testing.T) {
	for _, point := range []winChange{stopCore, stageCore, startCore, commitCore} {
		t.Run(fmt.Sprintf("interrupted-after-%d", point), func(t *testing.T) {
			h := syntheticWindows(t, true)
			h.trap = func(op winChange) error {
				if point == op {
					h.trap = nil
					return errInjected
				}
				return nil
			}
			cmd := "begin"
			if point == commitCore {
				h.must(t, "begin", waiting)
				h.must(t, "verify", verified)
				cmd = "confirm"
			}
			if x, err := h.do(t, cmd); err == nil || x.Phase != restored {
				t.Fatal("failed transition not recovered", x.Phase, err)
			}
			h.checkOriginal(t)
		})
	}
	for _, name := range []string{"kit-replaced", "guard-down", "stop-request"} {
		t.Run(name, func(t *testing.T) {
			h := syntheticWindows(t, true)
			h.must(t, "begin", waiting)
			h.must(t, "verify", verified)
			if name == "stop-request" {
				h.must(t, "guard-stop", restored)
			} else {
				if name == "kit-replaced" {
					h.kitSum = hash([]byte("different signed kit"))
				} else {
					h.offline = true
				}
				if x, err := h.do(t, "confirm"); err == nil || x.Phase != restored {
					t.Fatal(x.Phase, err)
				}
			}
			h.checkOriginal(t)
		})
	}
}

func TestWinHandoffRescue(t *testing.T) {
	for _, name := range []string{"unexpected-state", "replaced-original", "bad-backup", "changed-layout", "untrusted-parent"} {
		t.Run(name, func(t *testing.T) {
			h := syntheticWindows(t, true)
			tx := h.must(t, "begin", waiting)
			switch name {
			case "unexpected-state":
				h.raw = []byte(`{"_machinekey":"other"}`)
			case "replaced-original":
				h.originalSum = hash([]byte("other"))
			case "bad-backup":
				if err := os.WriteFile(filepath.Join(h.vault.dir, winBackupName(tx.ID, true)), []byte("bad"), 0600); err != nil {
					t.Fatal(err)
				}
			case "changed-layout":
				h.u.layout = hash([]byte("other"))
			case "untrusted-parent":
				h.missing, h.untrustedParent = true, true
			}
			original := bytes.Clone(h.raw)
			start, live := len(h.transitions), h.u
			h.at.Uptime += window
			for i := 1; i <= maxAttempts; i++ {
				tx, err := h.do(t, "watch")
				if !errors.Is(err, errRestore) || tx.Attempts != i || (tx.Phase == rescue) != (i == maxAttempts) {
					t.Fatalf("attempt %d: %s, %v", i, tx.Phase, err)
				}
				if len(h.transitions) != start || h.u != live {
					t.Fatal("stopped the remaining client without a recoverable original")
				}
			}
			before := len(h.transitions)
			h.must(t, "watch", rescue)
			if !bytes.Equal(original, h.raw) || h.restored != 0 || before != len(h.transitions) {
				t.Fatal("unsafe rescue")
			}
		})
	}
}

func TestWinHandoffRechecksStateAfterStop(t *testing.T) {
	h := syntheticWindows(t, true)
	h.must(t, "begin", waiting)
	h.missing = true
	newFile := []byte(`{"_machinekey":"synthetic-new-owner"}`)
	h.trap = func(op winChange) error {
		if op == stopCore {
			h.missing, h.raw = false, bytes.Clone(newFile)
		}
		return nil
	}
	h.at.Uptime += window
	x, err := h.do(t, "watch")
	if !errors.Is(err, errRestore) || x.Phase != recovering || h.restored != 0 ||
		h.u.running || !h.u.full || !bytes.Equal(h.raw, newFile) {
		t.Fatal("overwrote or started an original that appeared during stop")
	}
}

func TestWinHandoffJournalAndReport(t *testing.T) {
	h := syntheticWindows(t, true)
	tx := h.must(t, "begin", waiting)
	var out bytes.Buffer
	marker := "sensitive-freeform-error"
	cause := errors.Join(errIdentity, errors.New(marker))
	err := winReport(&out, command{action: "verify", expected: demoNode}, tx, cause)
	if write := winReport(rejectedWinOutput{marker}, command{action: "status"}, tx, nil); !errors.Is(write, errWinOutput) || strings.Contains(write.Error(), marker) {
		t.Fatal("output failure was not sanitized")
	}
	if err != errIdentity || strings.Contains(err.Error(), marker) || strings.Contains(out.String(), marker) || strings.Contains(out.String(), demoNode) || strings.Contains(out.String(), tx.Original.Identity.Network) {
		t.Fatal("printed private evidence")
	}
	if e := h.vault.sealed(winJournal, []byte(`{"Trial":null,"Kit":"x"}`), true); e != nil {
		t.Fatal(e)
	}
	n := len(h.transitions)
	if _, err := winAction(t.Context(), h, h.vault, command{action: "watch"}); !errors.Is(err, errInvalid) || n != len(h.transitions) {
		t.Fatal("corrupt record triggered action")
	}
}

type rejectedWinOutput struct{ marker string }

func (w rejectedWinOutput) Write([]byte) (int, error) { return 0, errors.New(w.marker) }
