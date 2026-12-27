package derpservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/manager"
	"github.com/molicherry/Tailnet-Observer/internal/runner"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

// Exercise the Linux state stores and the real DERP protocol together.
// No external network or clock change is needed for an interrupted 5 min trial.
func TestManagedRelayInterruptedTrial(t *testing.T) {
	for _, mode := range []string{"manager-down", "lost-stop-receipt", "lost-commit-receipt", "restart-at-deadline"} {
		t.Run(mode, func(t *testing.T) {
			managerFile, stateDir := filepath.Join(t.TempDir(), "manager.json"), t.TempDir()
			for _, dir := range []string{filepath.Dir(managerFile), stateDir} {
				if err := os.Chmod(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			synctest.Test(t, func(t *testing.T) {
				const name = "primary"
				ctx := t.Context()
				ep, _ := memoryEndpoint()
				openManager := func() *manager.Manager {
					m, err := manager.Open(managerFile)
					if err != nil {
						t.Fatal(err)
					}
					return m
				}
				openService := func() *Service {
					s, err := New(ctx, ep, name, stateDir, 33433)
					if err != nil {
						t.Fatal(err)
					}
					return s
				}
				m, s := openManager(), openService()
				defer func() {
					if err := s.Close(); err != nil {
						t.Fatal(err)
					}
				}()
				partition := errors.New("simulated lost response")
				poll := func(drop bool) {
					t.Helper()
					err := runner.Cycle(ctx, name, time.Now, s.reconcile, func(c context.Context, in d.Poll) (d.Task, error) {
						if drop && in.Last != nil && (in.Last.Phase == "completed" || mode == "lost-stop-receipt") {
							return d.Task{}, partition
						}
						p, e := m.Poll(c, name, in)
						return d.Task{Plan: p}, e
					})
					if drop && !errors.Is(err, partition) || !drop && err != nil {
						t.Fatalf("unexpected runner outcome %v", err)
					}
				}
				watchdog := func(want string) {
					t.Helper()
					view, err := s.reconcile(ctx, d.Task{})
					if err != nil || view.Report.State != want {
						t.Fatalf("relay state %s wanted %s (%v)", view.Report.State, want, err)
					}
				}
				phase := func(want string) {
					t.Helper()
					plans := m.View().Data.Plans
					if len(plans) != 1 || plans[0].Phase != want {
						t.Fatalf("wrong phase, want %s, got %+v", want, plans)
					}
				}
				poll(false)
				checkMemoryProbe(t, s.active)
				poll(false)
				node := m.View().Data.Nodes[0]
				if node.Counters == nil || node.Counters.Sent != 2 || node.Counters.Received != 2 {
					t.Fatal("missing stats")
				}
				view, err := m.Draft(ctx, d.Draft{Node: name, Action: "stop", Revision: node.Revision})
				if err != nil {
					t.Fatal(err)
				}
				p := view.Plans[0]
				poll(false)
				phase("awaiting_approval")
				watchdog("running")
				decide := func(action string) {
					t.Helper()
					if _, err := m.Decide(ctx, d.Decision{ID: p.ID, Digest: p.Digest, Action: action}); err != nil {
						t.Fatal(err)
					}
				}
				decide("approve")
				poll(mode == "lost-stop-receipt")
				watchdog("stopped")
				if mode == "lost-stop-receipt" {
					phase("approved")
				} else {
					phase("awaiting_commit")
				}
				committed := mode == "lost-commit-receipt"
				if committed {
					decide("commit")
					poll(true)
					phase("confirming")
				}
				// Neither the manager nor the runner runs again until after expiry.
				time.Sleep(d.ConfirmationWindow - time.Second)
				watchdog("stopped")
				if mode == "restart-at-deadline" {
					if err := s.Close(); err != nil {
						t.Fatal(err)
					}
					s = openService()
					watchdog("stopped")
				}
				time.Sleep(time.Second)
				if committed {
					watchdog("stopped")
					phase("reconciling")
				} else {
					watchdog("running")
					phase("rollback_pending")
					checkMemoryProbe(t, s.active)
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				m, s = openManager(), openService()
				poll(false)
				if committed {
					phase("completed")
					watchdog("stopped")
				} else {
					phase("rolled_back")
					watchdog("running")
					checkMemoryProbe(t, s.active)
				}
			})
		})
	}
}
