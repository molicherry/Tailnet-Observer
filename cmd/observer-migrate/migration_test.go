package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var errInjected = errors.New("injected failure")

const (
	demoRun  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	demoNode = "new-client"
)

type lab struct {
	at        stamp
	base      baseline
	live      identity
	disk      transaction
	actions   []string
	fail      string
	hook      func(string)
	pending   bool
	autoStart bool
	mutations int
}

func newLab() *lab {
	b := baseline{
		Identity: identity{Node: hash([]byte("original-client")), Network: hash([]byte("test-network")), Policy: policy{DNS: true, MagicDNS: true}},
		Version:  "1.106.4-tabcdef012", Enabled: true, Installation: hash([]byte("unchanged")), Invocation: demoRun,
	}
	l := &lab{at: stamp{hash([]byte("boot one")), time.Hour, 1700000000}, base: b, live: b.Identity}
	l.live.Node = hash([]byte(demoNode))
	return l
}

func (l *lab) event(name string) error {
	l.actions = append(l.actions, name)
	if l.hook != nil {
		l.hook(name)
	}
	if l.fail == name {
		return errInjected
	}
	return nil
}
func (l *lab) now() (stamp, error) { return l.at, nil }
func (l *lab) save(t transaction) error {
	if !t.valid() {
		return errInvalid
	}
	if err := l.event("save " + t.Phase); err != nil {
		return err
	}
	l.disk = t
	return nil
}
func (l *lab) preflight(ctx context.Context) (baseline, error) { return l.base, l.event("plan") }
func (l *lab) backup(ctx context.Context, t transaction, stopped bool) (string, error) {
	if stopped {
		return hash([]byte("stopped")), l.event("backup stopped")
	}
	return hash([]byte("first")), l.event("backup before")
}
func (l *lab) stopOriginal(ctx context.Context, t transaction) error {
	l.mutations++
	if l.disk.Phase != switching || l.disk.Before == "" {
		panic("stop before recovery armed")
	}
	return l.event("stop original")
}
func (l *lab) startFull(ctx context.Context, t transaction) (string, error) {
	l.mutations++
	if l.disk.Stopped == "" {
		panic("start before consistent snapshot")
	}
	return demoRun, l.event("start full")
}
func (l *lab) inspect(ctx context.Context, t transaction) (identity, error) {
	if err := l.event("inspect"); err != nil {
		return identity{}, err
	}
	if l.pending {
		return identity{}, errPending
	}
	return l.live, nil
}
func (l *lab) enableFull(ctx context.Context, t transaction) error {
	if l.disk.Phase != committing {
		panic("startup policy changed before durable intent")
	}
	l.mutations++
	l.autoStart = t.Original.Enabled
	return l.event("enable")
}
func (l *lab) prepareRevert(ctx context.Context, t transaction) error {
	return l.event("precheck revert")
}
func (l *lab) restore(ctx context.Context, t transaction) error {
	if ctx.Err() != nil {
		panic("inherited cancelled context")
	}
	if _, ok := ctx.Deadline(); !ok {
		panic("unbounded recovery")
	}
	l.mutations++
	return l.event("restore")
}
func (l *lab) run(ctx context.Context, action string) error {
	// Each invocation starts with only the last durable record.
	t := l.disk
	return execute(ctx, l, &t, command{action: action, id: t.ID, expected: demoNode})
}
func (l *lab) must(t *testing.T, actions ...string) {
	t.Helper()
	for _, action := range actions {
		if err := l.run(t.Context(), action); err != nil {
			t.Fatalf("failed %s: %v, steps %v", action, err, l.actions)
		}
	}
}

func TestHappyPathAndExplicitRollback(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		l := newLab()
		l.base.Enabled = enabled
		l.must(t, "plan", "status", "watch")
		if l.mutations != 0 || l.disk.ID != "" || !slices.Equal(l.actions, []string{"plan"}) {
			t.Fatal("preflight mutated host")
		}
		l.actions = nil
		l.must(t, "begin")
		if l.disk.Phase != waiting || !slices.Equal(l.actions, []string{"plan", "backup before", "plan", "save switching", "stop original", "backup stopped", "save switching", "start full", "save awaiting-login"}) {
			t.Fatal(l.actions)
		}
		if !errors.Is(l.run(t.Context(), "confirm"), errState) {
			t.Fatal("confirmed before verify")
		}
		l.pending = true
		l.must(t, "watch")
		if !errors.Is(l.run(t.Context(), "verify"), errPending) || l.disk.Phase != waiting {
			t.Fatal("pending login should retain deadline")
		}
		l.pending = false
		l.must(t, "watch", "verify")
		if l.disk.Phase != verified || l.disk.Candidate != l.live.Node {
			t.Fatal("new identity not bound")
		}
		l.must(t, "confirm")
		if l.disk.Phase != committed || l.autoStart != enabled {
			t.Fatal("startup policy not preserved")
		}
		n := l.mutations
		l.at.UTC += 86400
		l.must(t, "watch", "status")
		if l.mutations != n {
			t.Fatal("a confirmed run expired")
		}
		l.must(t, "rollback", "rollback", "watch")
		if l.disk.Phase != restored || l.mutations != n+1 || !slices.Equal(l.actions[len(l.actions)-4:], []string{"precheck revert", "save recovering", "restore", "save restored"}) {
			t.Fatal(l.actions)
		}
	}
}

func TestFailuresBeforeSwitchLeaveServiceUntouched(t *testing.T) {
	for _, op := range []string{"plan", "backup before", "save switching", "baseline changed"} {
		t.Run(op, func(t *testing.T) {
			l := newLab()
			l.fail = op
			if op == "baseline changed" {
				l.hook = func(step string) {
					if step == "backup before" {
						l.base.Enabled = false
					}
				}
			}
			if l.run(t.Context(), "begin") == nil || l.mutations != 0 || l.disk.ID != "" {
				t.Fatal(l.actions)
			}
		})
	}
}

func TestFailureAtEachTransition(t *testing.T) {
	for _, op := range []string{"stop original", "backup stopped", "second save", "start full", "save awaiting-login", "inspect", "save awaiting-business-check", "save committing", "enable", "post-enable drift", "save committed"} {
		t.Run(op, func(t *testing.T) {
			l := newLab()
			l.fail = op
			l.hook = func(step string) {
				if op == "second save" && step == "backup stopped" {
					l.fail = "save switching"
				}
				if op == "post-enable drift" && step == "enable" {
					l.live.Node = hash([]byte("another"))
				}
			}
			var err error
			for _, step := range []string{"begin", "verify", "confirm"} {
				if err = l.run(t.Context(), step); err != nil {
					break
				}
			}
			if err == nil || l.disk.Phase != restored || !slices.Contains(l.actions, "restore") {
				t.Fatalf("%v %v", err, l.actions)
			}
		})
	}
}

func TestWatchRecoveryAndClockBoundaries(t *testing.T) {
	for _, cause := range []string{"wall timeout", "suspend", "reboot", "backwards", "uptime reset", "service failed", "wrong tailnet", "reused node", "policy changed", "second node", "logged out", "incorrect expected node", "while confirming"} {
		t.Run(cause, func(t *testing.T) {
			l := newLab()
			l.must(t, "begin")
			action := "watch"
			switch cause {
			case "wall timeout":
				l.at.UTC += int64(window / time.Second)
			case "suspend":
				l.at.Uptime += window
			case "reboot":
				l.at.Boot = hash([]byte("second boot"))
			case "backwards":
				l.at.UTC--
			case "uptime reset":
				l.at.Uptime--
			case "service failed":
				l.fail = "inspect"
			case "wrong tailnet":
				l.live.Network = hash([]byte("other tailnet"))
			case "reused node":
				l.live.Node = l.base.Identity.Node
			case "policy changed":
				l.live.Policy.DNS = false
			case "second node":
				l.must(t, "watch")
				l.live.Node = hash([]byte("different"))
			case "logged out":
				l.must(t, "verify")
				l.pending = true
			case "incorrect expected node":
				action = "verify"
				l.live.Node = hash([]byte("other"))
			case "while confirming":
				l.must(t, "verify")
				action = "confirm"
				l.hook = func(step string) {
					if step == "enable" {
						l.at.Uptime += window
					}
				}
			}
			if err := l.run(t.Context(), action); err == nil || l.disk.Phase != restored {
				t.Fatal(err, l.actions)
			}
		})
	}
}

// The timer reports a failed trial even after restoring the original client.
// Only the next invocation's durable record may be used to decide whether to
// retry. In particular the last save can fail after the service has restarted.
func TestUnconfirmedWatchOutcome(t *testing.T) {
	for _, tc := range []struct {
		name, fail, durable string
		reboot              bool
	}{
		{"deadline", "", restored, false},
		{"reboot", "", restored, true},
		{"service failure", "restore", recovering, false},
		{"journal failure", "save restored", recovering, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab()
			l.must(t, "begin", "verify")
			if tc.reboot {
				l.at.Boot = hash([]byte("later boot"))
			} else {
				l.at.Uptime += window
				l.at.UTC += int64(window / time.Second)
			}
			l.fail = tc.fail
			before := l.disk
			current := before
			watch := command{action: "watch"}
			cause := execute(t.Context(), l, &current, watch)
			var buf bytes.Buffer
			err := report(&buf, watch, current, cause)
			if buf.Len() != 0 || !errors.Is(err, errExpired) ||
				errors.Is(err, errInjected) != (tc.fail != "") ||
				errors.Is(err, errRestore) != (tc.fail == "restore") {
				t.Fatalf("unexpected timer result: %v", err)
			}
			if l.disk.Phase != tc.durable || l.disk.ID != before.ID || l.disk.Start != before.Start ||
				l.disk.Before != before.Before || l.disk.Stopped != before.Stopped || l.disk.Original != before.Original {
				t.Fatal("lost the durable outcome or recovery baseline")
			}
			if err := report(&buf, command{action: "status"}, l.disk, nil); err != nil ||
				strings.Contains(buf.String(), "Original service, startup policy and stable identity verified") != (tc.durable == restored) {
				t.Fatal("status does not match the durable recovery state")
			}
			l.fail = ""
			if tc.durable == recovering {
				l.must(t, "watch")
			}
			saved, calls := l.disk, len(l.actions)
			l.must(t, "watch")
			if saved.Phase != restored || l.disk != saved || len(l.actions) != calls {
				t.Fatal("completed recovery repeated work on the next tick")
			}
		})
	}
}

func TestInterruptedSwitchResumesOnlyRecovery(t *testing.T) {
	for _, phase := range []string{switching, committing, recovering} {
		l := newLab()
		l.must(t, "begin", "verify")
		l.disk.Phase = phase
		l.actions = nil
		l.must(t, "watch", "watch")
		if !slices.Equal(l.actions, []string{"save recovering", "restore", "save restored"}) {
			t.Fatal(l.actions)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	l := newLab()
	l.hook = func(step string) {
		if step == "start full" {
			cancel()
		}
	}
	if err := l.run(ctx, "begin"); !errors.Is(err, context.Canceled) || l.disk.Phase != restored {
		t.Fatal(err, l.actions)
	}
}

func TestBoundedRecoveryAndManualRetry(t *testing.T) {
	l := newLab()
	l.must(t, "begin")
	l.fail = "restore"
	l.at.Uptime += window
	for i := 1; i <= maxAttempts; i++ {
		if !errors.Is(l.run(t.Context(), "watch"), errRestore) || l.disk.Attempts != i {
			t.Fatal(l.actions)
		}
	}
	if l.disk.Phase != rescue {
		t.Fatal("unbounded recovery")
	}
	n := l.mutations
	l.must(t, "watch")
	if n != l.mutations {
		t.Fatal("unsafe retry")
	}
	l.fail = ""
	l.must(t, "rollback", "watch")
	if l.disk.Phase != restored {
		t.Fatal(l.actions)
	}
}

func TestRollbackOnDiskFailureAndGuardCommittedState(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		l := newLab()
		l.must(t, "begin", "verify")
		if accepted {
			l.must(t, "confirm")
		}
		n := l.mutations
		l.fail = "save recovering"
		if !errors.Is(l.run(t.Context(), "rollback"), errInjected) {
			t.Fatal(l.actions)
		}
		if accepted && (l.mutations != n || l.disk.Phase != committed) || !accepted && l.disk.Phase != restored {
			t.Fatal(l.actions)
		}
	}
}

func TestRejectWrongRunAndCorruptJournal(t *testing.T) {
	l := newLab()
	l.must(t, "begin")
	n := l.mutations
	for _, action := range []string{"confirm", "verify", "rollback", "begin"} {
		if !errors.Is(execute(t.Context(), l, &l.disk, command{action: action, id: demoRun}), errState) {
			t.Fatal("wrong transaction", action)
		}
	}
	if l.mutations != n {
		t.Fatal("command for another run mutated host")
	}
	raw, err := json.Marshal(l.disk)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := decodeJournal(raw); err != nil || got != l.disk {
		t.Fatal("round trip", err)
	}
	for _, bad := range []string{"", "{}", string(raw) + "{}", `{"Schema":1,` + string(raw[1:]), `{"Extra":false,` + string(raw[1:]),
		strings.Replace(string(raw), l.disk.ID, "../../not-an-id", 1),
		strings.Replace(string(raw), waiting, "unknown", 1),
		strings.Replace(string(raw), l.disk.Before, "", 1), strings.Repeat("x", 8193)} {
		if _, err := decodeJournal([]byte(bad)); err == nil {
			t.Fatal("accepted corrupt record")
		}
	}
}

func TestCommandConsentAndSafeOutput(t *testing.T) {
	for _, line := range []string{"check-original", "plan", "status", "watch", "begin --recovery-console --baseline-verified --relogin", "verify " + demoRun + " " + demoNode, "confirm " + demoRun + " --business-verified", "rollback " + demoRun + " --recovery-console"} {
		if _, ok := parse(strings.Fields(line)); !ok {
			t.Fatal(line)
		}
	}
	for _, line := range []string{"", "unknown", "begin", "begin --relogin", "begin --recovery-console --baseline-verified", "verify " + demoRun + " invalid/argument", "confirm " + demoRun, "confirm " + demoRun + " --yes", "rollback " + demoRun, "watch extra", "status data", "plan --apply"} {
		if _, ok := parse(strings.Fields(line)); ok {
			t.Fatal("accepted", line)
		}
	}
	l := newLab()
	l.must(t, "begin", "verify")
	for _, p := range []string{switching, waiting, verified, committing, recovering, rescue, restored, committed} {
		l.disk.Phase = p
		var b bytes.Buffer
		if err := report(&b, command{action: "status"}, l.disk, nil); err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"original-client", "test-network", demoNode, l.disk.Candidate, l.disk.Original.Identity.Node, l.disk.Stopped} {
			if strings.Contains(b.String(), s) {
				t.Fatal("unexpected private information")
			}
		}
		if !strings.Contains(b.String(), fmt.Sprintf("phase=%s", p)) {
			t.Fatal("missing phase")
		}
		b.Reset()
		if err := report(&b, command{action: "watch"}, l.disk, nil); err != nil || b.Len() > 0 {
			t.Fatal("unnecessary system journal output")
		}
	}
}
