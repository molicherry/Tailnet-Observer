package linuxupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

var fault = errors.New("synthetic interruption")

type lab struct {
	disk                  Record
	clock                 Clock
	calls                 []string
	fail                  string
	crash                 string
	step                  func(string)
	newKit, active, agent bool
	recovered             int
	badRestore            bool
}

func fixture() (*lab, *Record) {
	m := &lab{clock: Clock{SHA([]byte("boot")), time.Hour, 1700000000}, active: true, agent: true}
	r := Record{Schema: 1, ID: strings.Repeat("1", 32), Stage: Prepared, Approval: Approval{
		Format: Format, Sequence: 7, Issued: m.clock.UTC - 65, Expires: m.clock.UTC + 3600, FromCore: Legacy, ToCore: Current, Version: "25j", From: SHA([]byte("old")), To: SHA([]byte("new")),
	}, Baseline: Baseline{Fingerprint: SHA([]byte("device")), OldInvocation: strings.Repeat("2", 32), LiveAgent: true, AutoCore: true, AutoAgent: true}}
	m.disk = r
	return m, &r
}
func (m *lab) mark(s string) error {
	m.calls = append(m.calls, s)
	if m.step != nil {
		m.step(s)
	}
	if s == m.crash {
		panic(fault)
	}
	if m.fail == s {
		return fault
	}
	return nil
}
func (m *lab) Now() (Clock, error) { return m.clock, nil }
func (m *lab) Save(r Record) error {
	if err := m.mark("save-" + r.Stage); err != nil {
		return err
	}
	if !r.Valid() {
		return ErrState
	}
	m.disk = r
	return m.mark("durable-" + r.Stage)
}
func (m *lab) Ready(context.Context, Record) error { return m.mark("ready") }
func (m *lab) Backup(_ context.Context, _ Record, stopped bool) (string, error) {
	if stopped == m.active {
		return "", fault
	}
	key := fmt.Sprintf("backup-%t", stopped)
	return SHA([]byte(key)), m.mark(key)
}
func (m *lab) Stop(context.Context, Record) error {
	m.agent = false
	if err := m.mark("agent-stopped"); err != nil {
		return err
	}
	m.active = false
	return m.mark("core-stopped")
}
func (m *lab) Exchange(context.Context, Record) error {
	if m.active || m.agent || m.newKit || m.disk.Quiescent == "" {
		return fault
	}
	m.newKit = true
	return m.mark("exchange")
}
func (m *lab) Start(context.Context, Record) (string, error) {
	if !m.newKit || m.agent || m.active {
		return "", fault
	}
	m.active = true
	return strings.Repeat("3", 32), m.mark("started")
}
func (m *lab) Check(_ context.Context, r Record) error {
	if !m.newKit || !m.active || m.agent != (r.Stage == Confirming && r.Baseline.LiveAgent) {
		return fault
	}
	return m.mark("check-" + r.Stage)
}
func (m *lab) Resume(_ context.Context, r Record) error {
	if m.disk.Stage != Confirming || !m.active || m.agent {
		return fault
	}
	m.agent = r.Baseline.LiveAgent
	return m.mark("resume")
}
func (m *lab) Restore(ctx context.Context, r Record) error {
	if ctx.Err() != nil || m.disk.Stage != Recovering {
		return fault
	}
	m.recovered++
	if m.badRestore {
		return fault
	}
	m.newKit = false
	m.agent, m.active = r.Baseline.LiveAgent, true
	return m.mark("restored-core")
}

func TestUpgradeOnlyRetainsAfterLocalConfirmation(t *testing.T) {
	for _, agent := range []bool{false, true} {
		m, r := fixture()
		m.agent = agent
		r.Baseline.LiveAgent = agent
		m.disk = *r
		if err := Begin(t.Context(), m, r); err != nil || r.Stage != Waiting || m.agent || !m.active || !m.newKit {
			t.Fatal("trial", err, r.Stage, m.calls)
		}
		m.clock.UTC += 899
		m.clock.Uptime += 899 * time.Second
		if err := Watch(t.Context(), m, r); err != nil || r.Stage != Waiting {
			t.Fatal("premature fallback", err)
		}
		if err := Confirm(t.Context(), m, r); err != nil || r.Stage != Committed || m.agent != agent {
			t.Fatal("commit", err)
		}
		m.clock.Boot = SHA([]byte("next"))
		if err := Watch(t.Context(), m, r); err != nil || r.Stage != Committed || !m.newKit || m.recovered != 0 {
			t.Fatal("lost confirmed deployment")
		}
		if Rollback(m, r) == nil || Confirm(t.Context(), m, r) == nil || Begin(t.Context(), m, r) == nil {
			t.Fatal("reused transaction")
		}
	}
}

func TestUnconfirmedRecoveryAndInterruptions(t *testing.T) {
	for _, name := range []string{"durable-" + Ready, "agent-stopped", "core-stopped", "durable-" + Stopped, "backup-true", "durable-" + Exchanging, "exchange", "durable-" + Starting, "started", "check-" + Waiting, "durable-" + Waiting, "durable-" + Confirming, "resume", "check-" + Confirming, "save-" + Committed} {
		t.Run(name, func(t *testing.T) {
			m, r := fixture()
			m.crash = name
			func() {
				defer func() {
					if recover() != fault {
						t.Fatal("missing crash")
					}
				}()
				if Begin(t.Context(), m, r) != nil {
					t.Fatal(m.calls)
				}
				if Confirm(t.Context(), m, r) != nil {
					t.Fatal(m.calls)
				}
			}()
			m.crash = ""
			onDisk := m.disk
			if onDisk.Stage == Waiting {
				m.clock.UTC += 900
			}
			if e := Watch(t.Context(), m, &onDisk); e != nil || m.newKit || !m.active || !m.agent || onDisk.Stage != Restored || m.recovered != 1 {
				t.Fatal("crash lost rollback", e, m.calls)
			}
			if e := Watch(t.Context(), m, &onDisk); e != nil || m.recovered != 1 {
				t.Fatal("double rollback")
			}
		})
	}
}

func TestUpgradeRejectsRebootOrClockDiscontinuityAndKeepsRecoveryBounded(t *testing.T) {
	for _, reason := range []string{"boot", "clock", "uptime", "backwards", "reset", "failed-health", "confirmed-too-late"} {
		t.Run(reason, func(t *testing.T) {
			m, r := fixture()
			if e := Begin(t.Context(), m, r); e != nil {
				t.Fatal(e)
			}
			switch reason {
			case "boot":
				m.clock.Boot = SHA([]byte("changed"))
			case "clock":
				m.clock.UTC += 900
			case "uptime":
				m.clock.Uptime += Window
			case "backwards":
				m.clock.UTC--
			case "reset":
				m.clock.Uptime--
			case "failed-health":
				m.fail = "check-" + Waiting
			case "confirmed-too-late":
				m.step = func(s string) {
					if s == "resume" {
						m.clock.UTC += 900
					}
				}
			}
			if reason == "confirmed-too-late" {
				if e := Confirm(t.Context(), m, r); !errors.Is(e, ErrTime) {
					t.Fatal(e)
				}
			} else if e := Watch(t.Context(), m, r); e != nil {
				t.Fatal(e)
			}
			if r.Stage != Restored || m.newKit || !m.agent {
				t.Fatal("not recovered", m.calls)
			}
		})
	}
	m, r := fixture()
	if e := Begin(t.Context(), m, r); e != nil {
		t.Fatal(e)
	}
	m.badRestore = true
	m.clock.UTC += 901
	for n := 0; n < 8; n++ {
		if e := Watch(t.Context(), m, r); !errors.Is(e, ErrRecovery) {
			t.Fatal("missing console warning", e)
		}
	}
	if r.Stage != Console || r.Retries != Attempts || m.recovered != Attempts {
		t.Fatal("unbounded recovery", m.calls)
	}
}

func TestUpgradeDetectsEveryFailedStep(t *testing.T) {
	for _, at := range []string{"ready", "backup-false", "save-" + Ready, "agent-stopped", "core-stopped", "save-" + Stopped, "backup-true", "save-" + Exchanging, "exchange", "save-" + Starting, "started", "save-" + Waiting, "save-" + Confirming, "resume", "check-" + Confirming, "save-" + Committed} {
		t.Run(at, func(t *testing.T) {
			m, r := fixture()
			m.fail = at
			e := Begin(t.Context(), m, r)
			if e == nil {
				e = Confirm(t.Context(), m, r)
			}
			if e == nil || !m.active || !m.agent || m.newKit || !(r.Stage == Restored || r.Stage == Prepared) {
				t.Fatal("unsafe failure handling", e, m.calls)
			}
			if r.Stage == Prepared && (m.recovered != 0 || Rollback(m, r) != nil || r.Stage != Aborted) {
				t.Fatal("preparation changed the service")
			}
		})
	}
	m, r := fixture()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.step = func(s string) {
		if s == "exchange" {
			cancel()
		}
	}
	if e := Begin(ctx, m, r); !errors.Is(e, context.Canceled) || r.Stage != Restored || m.newKit {
		t.Fatal("cancellation poisoned recovery", e)
	}
}

func TestJournalRejectsAmbiguity(t *testing.T) {
	m, r := fixture()
	if e := Begin(t.Context(), m, r); e != nil {
		t.Fatal(e)
	}
	for _, next := range []Record{m.disk, *r} {
		raw, e := json.Marshal(next)
		if e != nil {
			t.Fatal(e)
		}
		if got, e := Decode(raw); e != nil || got != next {
			t.Fatal("record lost", e)
		}
		for _, bad := range [][]byte{raw[:len(raw)-1], append(bytes.Clone(raw), '\n'), append([]byte("{\"Stage\":\"aborted\","), raw[1:]...), bytes.Replace(raw, []byte(next.NewInvocation), []byte(next.Baseline.OldInvocation), 1), bytes.Replace(raw, []byte(next.Quiescent), nil, 1)} {
			if _, e := Decode(bad); e == nil {
				t.Fatal("accepted altered journal")
			}
		}
	}
	if r.CanReplace(r.Approval) {
		t.Fatal("overwrote live trial")
	}
	if Rollback(m, r) != nil || !r.CanReplace(r.Approval) {
		t.Fatal("lost ability to retry")
	}
	older := r.Approval
	older.Sequence--
	if r.CanReplace(older) {
		t.Fatal("used old approval")
	}
}
