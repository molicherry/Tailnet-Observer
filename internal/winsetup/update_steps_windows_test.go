//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestUpgradeWindow(t *testing.T) {
	now := time.Now()
	for _, origin := range []updateOrigin{convertedUpdate, cleanUpdate, retainedUpdate} {
		t.Run(origin.title(), func(t *testing.T) {
			s := setupSteps{page: updateStep, origin: origin, eligible: prepareUpdate}
			if !s.updateAllowed() || !s.canCheck() || s.needsConsent() || len(s.panels()) != 3 || !strings.Contains(s.text().description, origin.title()) {
				t.Fatal("ambiguous starting page")
			}
			if choice, done := s.next(); choice != prepareUpdate || !done {
				t.Fatal("preparation inaccessible")
			}
			for _, stage := range []struct {
				page   setupStep
				action route
			}{{updateSwitchStep, switchUpdate}, {updateKeepStep, keepUpdate}, {updateUndoStep, undoUpdate}} {
				u := setupSteps{page: stage.page, origin: origin, eligible: stage.action, deadline: now.Add(time.Minute)}
				if !u.updateAllowed() || !u.needsConsent() || len(u.panels()) != 2 {
					t.Fatal(stage.action)
				}
				if choice, done := u.updateNext(now); done || choice != "" {
					t.Fatal("advanced without consent")
				}
				u.acknowledged = true
				if choice, done := u.updateNext(now); !done || choice != stage.action {
					t.Fatal("wrong action after consent")
				}
				if choice, _ := u.updateNext(u.deadline); u.page == updateKeepStep && choice != "" {
					t.Fatal("accepted expired trial")
				}
				for _, mut := range []func(*setupSteps){
					func(s *setupSteps) { s.preview = true }, func(s *setupSteps) { s.finding = "blocked" }, func(s *setupSteps) { s.origin = unknownUpdate }, func(s *setupSteps) { s.eligible = configure },
				} {
					changed := u
					mut(&changed)
					if choice, _ := changed.updateNext(now); choice != "" || changed.updateAllowed() {
						t.Fatal("invalid state enabled action")
					}
				}
			}
		})
	}
	if originFor(windowsfull.ManagedOwner) != convertedUpdate || originFor(windowsfull.ManagedClean) != cleanUpdate || originFor("") != unknownUpdate {
		t.Fatal("source confused")
	}
	for duration, expected := range map[time.Duration]string{-time.Second: "00:00", 0: "00:00", time.Millisecond: "00:01", 61 * time.Second: "01:01", 25 * time.Minute: "15:00"} {
		if got := remainingLabel(duration); got != expected {
			t.Errorf("%v gave %s", duration, got)
		}
	}
}

func TestUpdateDecisions(t *testing.T) {
	for _, tc := range []struct {
		fail     string
		clicks   []route
		calls    []string
		declined bool
	}{
		{"stage", nil, []string{"stage"}, false},
		{"", []route{""}, []string{"stage"}, false},
		{"", []route{resume}, []string{"stage"}, false},
		{"switch", []route{switchUpdate}, []string{"stage", "switch"}, false},
		{"", []route{switchUpdate, ""}, []string{"stage", "switch", "undo"}, true},
		{"", []route{switchUpdate, desktopOnly}, []string{"stage", "switch", "undo"}, true},
		{"keep", []route{switchUpdate, keepUpdate}, []string{"stage", "switch", "keep", "undo"}, true},
		{"cancel-context", []route{switchUpdate, keepUpdate}, []string{"stage", "switch", "undo"}, true},
		{"undo", []route{switchUpdate, ""}, []string{"stage", "switch", "undo"}, false},
		{"", []route{switchUpdate, keepUpdate}, []string{"stage", "switch", "keep"}, false},
	} {
		t.Run(tc.fail+strings.Join(tc.calls, "-"), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls []string
			click := 0
			op := func(name string) func(context.Context) error {
				return func(c context.Context) error {
					calls = append(calls, name)
					if c.Err() != nil {
						t.Fatal("rollback inherited a cancelled context")
					}
					if name == tc.fail {
						return errChanged
					}
					return nil
				}
			}
			s := updateSession{origin: convertedUpdate, stage: op("stage"), switchCore: op("switch"), keep: op("keep"), rollback: op("undo"),
				ask: func(_ context.Context, p setupSteps) (route, error) {
					if !p.needsConsent() || click >= len(tc.clicks) || p.acknowledged {
						t.Fatal("skipped consent or reused previous selection")
					}
					clicked := tc.clicks[click]
					click++
					if p.page == updateKeepStep {
						if tc.fail == "cancel-context" {
							cancel()
						}
						if time.Until(p.deadline) > 15*time.Minute || time.Until(p.deadline) < 14*time.Minute {
							t.Fatal("deadline")
						}
					}
					return clicked, nil
				}}
			err := s.execute(ctx)
			if !slices.Equal(calls, tc.calls) || errors.Is(err, errUpdateDeclined) != tc.declined || tc.fail != "" && err == nil {
				t.Fatalf("unexpected transition %v %v", calls, err)
			}
			if tc.fail == "undo" && !errors.Is(err, managedRollbackCheck) {
				t.Fatal("unverified rollback claimed")
			}
		})
	}
}

// The displayed budget starts before the switch, not when the user first
// sees the confirmation page. Exercise the whole control flow without
// changing the system clock or running any service commands.
func TestUpdateDecisionsAtDeadline(t *testing.T) {
	for _, origin := range []updateOrigin{convertedUpdate, cleanUpdate, retainedUpdate} {
		for _, offset := range []time.Duration{-time.Millisecond, 0, time.Millisecond} {
			t.Run(origin.title()+"/"+offset.String(), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var start time.Time
					var prompts, confirmed, restored int
					session := updateSession{
						origin: origin,
						stage: func(context.Context) error {
							time.Sleep(2 * time.Minute)
							return nil
						},
						switchCore: func(context.Context) error {
							start = time.Now()
							time.Sleep(36 * time.Second)
							return nil
						},
						ask: func(_ context.Context, step setupSteps) (route, error) {
							prompts++
							if step.origin != origin || step.acknowledged {
								t.Fatal("source or consent carried across prompts")
							}
							if prompts == 1 && step.page == updateSwitchStep {
								time.Sleep(time.Minute)
								return switchUpdate, nil
							}
							if prompts != 2 || step.page != updateKeepStep || start.IsZero() ||
								!step.deadline.Equal(start.Add(15*time.Minute)) {
								t.Fatal("incorrect confirmation deadline")
							}
							// Model a click queued before expiry but handled later.
							time.Sleep(time.Until(step.deadline) + offset)
							return keepUpdate, nil
						},
						keep: func(context.Context) error { confirmed++; return nil },
						rollback: func(ctx context.Context) error {
							restored++
							if d, ok := ctx.Deadline(); !ok || time.Until(d) != 3*time.Minute {
								t.Fatal("rollback lost its independent time budget")
							}
							return ctx.Err()
						},
					}
					err := session.execute(t.Context())
					if offset < 0 {
						if err != nil || confirmed != 1 || restored != 0 {
							t.Fatal("timely confirmation did not commit once", err)
						}
					} else if !errors.Is(err, errUpdateDeclined) || confirmed != 0 || restored != 1 {
						t.Fatal("late click did not restore once", err)
					}
				})
			})
		}
	}
}

func TestManagedCommandBoundary(t *testing.T) {
	id := strings.Repeat("c", 32)
	for action, nonce := range map[string]string{"managed-start": id, "managed-confirm": id, "managed-rollback": id, "managed-check": "", "managed-recover": "", "managed-current": ""} {
		args := managedArgs(action, nonce)
		if len(args) < 2 || args[0] != "windows" || args[1] != action {
			t.Fatal("bad action")
		}
		if managedArgs(action, "../file") != nil || managedArgs(action, strings.Repeat("0", 34)) != nil {
			t.Fatal("path accepted")
		}
		if action == "managed-confirm" && (len(args) != 4 || args[3] != "--business-verified") {
			t.Fatal("missing verification")
		}
	}
	if managedArgs("guard", "") != nil || managedArgs("update-start", id) != nil {
		t.Fatal("unexpected command")
	}
	raw := "private local error text"
	code, advice := managedAdvice(errors.New(raw))
	if code == "" || strings.Contains(advice, raw) {
		t.Fatal("raw error exposed")
	}
	for _, problem := range []managedProblem{managedTrialCheck, managedGuardCheck, managedLoginCheck, managedStoreCheck, managedNetworkCheck, managedRollbackCheck, managedAccessCheck, managedImageCheck, managedBusyCheck, managedExpiredCheck, managedProductCheck, managedServiceCheck, managedSnapshotCheck, managedRecordCheck, managedCompanionCheck} {
		code, advice = managedAdvice(errors.Join(errors.New(raw), problem))
		if !strings.HasPrefix(code, "UPD") || len(code) != 5 || advice == "" || strings.Contains(advice, raw) {
			t.Fatal("unsafe advice")
		}
	}
}
