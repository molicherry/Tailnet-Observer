package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	kitrelease "github.com/molicherry/Tailnet-Observer/internal/release"
)

func TestWinColdStartBounds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		elapsed time.Duration
		want    error
	}{
		{"slow-full", 48 * time.Second, nil},
		{"slow-stock", 48 * time.Second, nil},
		{"never-ready", 60 * time.Second, errWinFullStarting},
		{"never-ready-stock", 60 * time.Second, errWinOriginalTimeout},
		{"pipe-silent", 12 * time.Second, errWinFullSilent},
		{"pipe-blocked", 12 * time.Second, errWinFullSilent},
		{"starting-then-silent", 30 * time.Second, errWinFullSilent},
		{"late-first-response", 12 * time.Second, errWinFullSilent},
		{"late-ready", 60 * time.Second, errWinFullStarting},
		{"login", 18 * time.Second, errPending},
		{"stock-login", 18 * time.Second, errIdentity},
		{"identity", 18 * time.Second, errIdentity},
		{"service", 18 * time.Second, errNative},
		{"caller", 21 * time.Second, errIdentity},
		{"cancel", 18 * time.Second, errIdentity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.name == "caller" {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, 21*time.Second)
					defer stop()
				}
				start := time.Now()
				u := winUnit{running: true, full: tc.name != "slow-stock" && tc.name != "never-ready-stock" && tc.name != "stock-login"}
				expected := identity{Node: hash([]byte("expected"))}
				probe := func(c context.Context) (identity, string, error) {
					elapsed := time.Since(start)
					if until, ok := c.Deadline(); !ok || time.Until(until) > 12*time.Second || until.Sub(start) > 60*time.Second {
						t.Fatal("unbounded service read")
					}
					switch tc.name {
					case "pipe-blocked":
						<-c.Done()
						return identity{}, "", errLocal
					case "pipe-silent":
						return identity{}, "", errLocal
					case "late-first-response":
						<-c.Done()
					case "starting-then-silent":
						if elapsed > 18*time.Second {
							return identity{}, "", errLocal
						}
					case "slow-full", "slow-stock":
						if elapsed >= 48*time.Second {
							return expected, "checked", nil
						}
					case "late-ready":
						if elapsed >= 54*time.Second {
							<-c.Done()
							return expected, "late", nil
						}
					case "identity":
						if elapsed >= 18*time.Second {
							return identity{}, "", errIdentity
						}
					case "login", "stock-login":
						if elapsed >= 18*time.Second {
							return identity{}, "", errPending
						}
					case "cancel":
						if elapsed >= 18*time.Second {
							cancel()
						}
					}
					return identity{}, "", errStarting
				}
				sample := func(c context.Context) (winUnit, error) {
					if tc.name == "service" && time.Since(start) >= 18*time.Second {
						return winUnit{}, nil
					}
					return u, c.Err()
				}
				id, version, err := pollWindowsIdentity(ctx, u, winObservation{preserve: true, startup: &expected}, probe, sample)
				if err != tc.want || time.Since(start) != tc.elapsed {
					t.Fatalf("got %v after %v, want %v after %v", err, time.Since(start), tc.want, tc.elapsed)
				}
				if tc.want == nil {
					if id != expected || version != "checked" {
						t.Fatal("lost verified result")
					}
				} else if id != (identity{}) || version != "" {
					t.Fatal("leaked failed observation")
				}
			})
		})
	}
}

func TestWinStartingIdentityConflicts(t *testing.T) {
	var st localStatus
	if err := json.Unmarshal([]byte(testStatus), &st); err != nil {
		t.Fatal(err)
	}
	st.BackendState = "Starting"
	st.Self.HostName = "synthetic"
	ips, err := addressSet(st.TailscaleIPs)
	if err != nil {
		t.Fatal(err)
	}
	base := identity{Node: hash([]byte(st.Self.ID)), Network: hash([]byte(st.CurrentTailnet.StableID)), Device: deviceDigest(st), Addresses: ips,
		Policy: policy{MagicDNS: st.CurrentTailnet.MagicDNSEnabled}}
	now := time.Now()
	if startupConflict(st, base, now) || startupConflict(localStatus{BackendState: "NoState"}, base, now) {
		t.Fatal("a verified startup reply was refused")
	}
	for name, change := range map[string]func(*localStatus){
		"node":      func(s *localStatus) { s.Self.ID = "other" },
		"device":    func(s *localStatus) { s.Self.HostName = "other" },
		"network":   func(s *localStatus) { s.CurrentTailnet.StableID = "other" },
		"dns":       func(s *localStatus) { s.CurrentTailnet.MagicDNSEnabled = !s.CurrentTailnet.MagicDNSEnabled },
		"expired":   func(s *localStatus) { s.Self.Expired = true },
		"expiry":    func(s *localStatus) { s.Self.KeyExpiry = &now },
		"addresses": func(s *localStatus) { s.TailscaleIPs = []netip.Addr{netip.MustParseAddr("100.64.0.99")} },
	} {
		t.Run(name, func(t *testing.T) {
			next := st
			self, network := *st.Self, *st.CurrentTailnet
			next.Self, next.CurrentTailnet = &self, &network
			change(&next)
			if !startupConflict(next, base, now) {
				t.Fatal("an explicit mismatch was retried")
			}
		})
	}
}

// Exercise the LocalAPI decoder and the retry loop together. NoState can
// precede the first map, and Running alone is not a verified handoff.
func TestWinColdStartLocalAPI(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail error
	}{
		{"stock", nil}, {"full", nil},
		{"login", errPending}, {"approval", errPending}, {"version", errVersion},
		{"changed-starting", errWinStartupConflict}, {"changed-ready", errWinStartupConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				u := winUnit{running: true, full: tc.name != "stock"}
				build, file, sum := kitrelease.WindowsCoreLong, "", ""
				if !u.full {
					build, file, sum = kitrelease.WindowsStock1066Stamp, "1.106.6", kitrelease.WindowsStock1066Service
				}
				status := strings.Replace(testStatus, "1.106.4", build, 1)
				status = strings.Replace(status, `"ID":"client-a"`, `"ID":"client-a","HostName":"synthetic"`, 1)
				var st localStatus
				if err := json.Unmarshal([]byte(status), &st); err != nil {
					t.Fatal(err)
				}
				ips, err := addressSet(st.TailscaleIPs)
				if err != nil {
					t.Fatal(err)
				}
				base := identity{Node: hash([]byte(st.Self.ID)), Network: hash([]byte(st.CurrentTailnet.StableID)),
					Device: deviceDigest(st), Addresses: ips, Policy: policy{MagicDNS: true, Unattended: true}}
				start := time.Now()
				var ready, prefs, frames, adapters, samples int
				rt := fixtureAPI(func(r *http.Request) (*http.Response, error) {
					elapsed := time.Since(start)
					var body string
					switch r.URL.RequestURI() {
					case "/localapi/v0/status?peers=false":
						switch {
						case elapsed < 42*time.Second:
							body = fmt.Sprintf(`{"Version":%q,"BackendState":"NoState"}`, build)
						case elapsed < 48*time.Second:
							body = strings.Replace(status, "Running", "Starting", 1)
							switch tc.name {
							case "login":
								body = strings.Replace(body, "Starting", "NeedsLogin", 1)
							case "approval":
								body = strings.Replace(body, "Starting", "NeedsMachineAuth", 1)
							case "version":
								body = strings.Replace(body, build, "other", 1)
							case "changed-starting":
								body = strings.Replace(body, "client-a", "other", 1)
							}
						default:
							ready++
							body = status
							if tc.name == "changed-ready" {
								body = strings.Replace(body, "client-a", "other", 1)
							}
						}
					case "/localapi/v0/prefs":
						prefs++
						body = `{"WantRunning":true,"ForceDaemon":true,"NetfilterMode":2}`
					case "/localapi/v0/observer/full":
						frames++
						body = fmt.Sprintf(`{"Revision":%q,"Self":"client-a","Source":"mc-%s","Peers":{}}`, kitrelease.WindowsRevision, demoRun)
					default:
						t.Fatal("unexpected startup request")
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
				})
				probe := func(ctx context.Context) (identity, string, error) {
					return observeMeasuredWindows(ctx, rt, u.full, func() ([]netip.Addr, error) {
						adapters++
						return st.TailscaleIPs, nil
					}, file, sum, &base)
				}
				verify := func(context.Context) (winUnit, error) {
					samples++
					return u, nil
				}
				id, v, err := pollWindowsIdentity(t.Context(), u, winObservation{preserve: true, startup: &base}, probe, verify)
				elapsed := time.Since(start)
				if err != tc.fail || samples != int(elapsed/(300*time.Millisecond)) {
					t.Fatal("wrong startup result or missed service check", err, elapsed, samples)
				}
				if tc.fail != nil {
					want := 42 * time.Second
					if tc.name == "changed-ready" {
						want = 48 * time.Second
					}
					if elapsed != want || prefs+adapters+frames != 0 || id != (identity{}) || v != "" {
						t.Fatal("kept checking after a known refusal", elapsed)
					}
					return
				}
				if elapsed != 48*time.Second || id != base || ready != 2 || prefs != 2 || adapters != 2 ||
					u.full && (v != build || frames != 1) || !u.full && (v != file || frames != 0) {
					t.Fatal("slow startup bypassed the normal checks")
				}
			})
		})
	}
}

type startupWindows struct {
	*mockWindows
	waits      []bool
	fail       error
	stockStuck bool
}

func (h *startupWindows) observe(ctx context.Context, u winUnit, opt winObservation) (identity, string, error) {
	if !u.full && h.stockStuck && u.instance != h.base.Invocation {
		return pollWindowsIdentity(ctx, u, opt, func(context.Context) (identity, string, error) {
			return identity{}, "", errStarting
		}, h.unit)
	}
	if opt.startup == nil {
		return h.mockWindows.observe(ctx, u, opt)
	}
	if !opt.preserve || *opt.startup != h.base.Identity {
		return identity{}, "", errNative
	}
	h.waits = append(h.waits, u.full)
	start := time.Now()
	return pollWindowsIdentity(ctx, u, opt, func(ctx context.Context) (identity, string, error) {
		if u.full && h.fail != nil {
			return identity{}, "", h.fail
		}
		if time.Since(start) < 48*time.Second {
			return identity{}, "", errStarting
		}
		return h.mockWindows.observe(ctx, u, opt)
	}, h.unit)
}

func TestWinSlowHandoffAndRestore(t *testing.T) {
	for _, failure := range []error{nil, errPending, errIdentity, errStarting, errLocal} {
		name := "verified"
		if failure != nil {
			name = failure.Error()
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := &startupWindows{mockWindows: syntheticWindows(t, true), fail: failure}
				h.sameDevice()
				act := func(c command) (transaction, error) { return winAction(t.Context(), h, h.vault, c) }
				start := time.Now()
				tx, err := act(command{action: "begin", preserve: true})
				want := 48 * time.Second // original check
				switch failure {
				case nil:
					if err != nil || tx.Phase != awaitingIdentity || tx.Candidate != h.base.Identity.Node {
						t.Fatal("premature rollback", err)
					}
					if _, err := act(command{action: "watch"}); err != nil {
						t.Fatal(err)
					}
					tx, err = act(command{action: "rollback", id: tx.ID})
					if err != nil {
						t.Fatal(err)
					}
					want += 48 * time.Second
				case errStarting:
					want += 60 * time.Second
				case errLocal:
					want += 12 * time.Second
				}
				if failure != nil && (!errors.Is(err, errIdentity) || errors.Is(err, errRestore)) {
					t.Fatal("wrong failure", err)
				}
				if failure != nil {
					wantReason := map[error]string{errPending: "MIG03", errStarting: "MIG02", errLocal: "MIG01", errIdentity: "MIG08"}[failure]
					if note := wizardNotice(tx, err); note.Trial != wantReason || note.Recovery != "CHECK" {
						t.Fatal("lost initial check in automatic rollback", note.Line())
					}
				}
				if time.Since(start) != want || tx.Phase != restored || tx.Attempts != 0 || !slices.Equal(h.waits, []bool{true, false}) {
					t.Fatalf("elapsed=%v phase=%s attempts=%d waits=%v err=%v", time.Since(start), tx.Phase, tx.Attempts, h.waits, err)
				}
				h.checkOriginal(t)
				if !slices.Equal(h.transitions, []winChange{stopCore, stageCore, startCore, stopCore, originalCore, startCore}) || h.restored != 0 {
					t.Fatal("repeated service switch or unexpected state replacement")
				}
			})
		})
	}
}

func TestWinColdStartKeepsSingleWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &startupWindows{mockWindows: syntheticWindows(t, true), fail: errStarting}
		h.sameDevice()
		ctx, vault := t.Context(), h.vault
		done := make(chan error, 1)
		start := time.Now()
		go func() {
			_, err := winAction(ctx, h, vault, command{action: "begin", preserve: true})
			done <- err
		}()
		// The production guard sweeps every five seconds. It must not
		// race the original writer during either of the two startup waits.
		for range 21 {
			time.Sleep(5 * time.Second)
			if _, err := winAction(ctx, h, vault, command{action: "watch"}); err != errExclusive {
				t.Errorf("guard acquired the command at %v: %v", time.Since(start), err)
			}
		}
		err := <-done
		tx, check := winAction(ctx, h, vault, command{action: "watch"})
		if check != nil || wizardNotice(tx, err).Trial != "MIG02" || time.Since(start) != 108*time.Second ||
			tx.Phase != restored || tx.Attempts != 0 || !slices.Equal(h.waits, []bool{true, false}) {
			t.Fatal("overlapping guard check consumed recovery time or attempts", err, check)
		}
		h.checkOriginal(t)
	})
}

func TestWinColdStartCannotRenewRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &startupWindows{mockWindows: syntheticWindows(t, true), fail: errPending, stockStuck: true}
		h.sameDevice()
		start := time.Now()
		tx, err := winAction(t.Context(), h, h.vault, command{action: "begin", preserve: true})
		if tx.Phase != recovering || tx.Attempts != 1 || !errors.Is(err, errWinOriginalTimeout) || time.Since(start) != 60*time.Second {
			t.Fatal("wrong initial recovery wait", time.Since(start), err)
		}
		n := wizardNotice(tx, err)
		if n.Trial != "MIG03" || n.Recovery != "TIMEOUT" {
			t.Fatal("failure causes conflated")
		}
		service, changes := h.u, len(h.transitions)
		for i, want := range []string{recovering, rescue, rescue} {
			before := time.Now()
			tx, err = winAction(t.Context(), h, h.vault, command{action: "watch"})
			if tx.Phase != want || tx.Attempts != min(2+i, 3) || h.u != service || len(h.transitions) != changes || h.restored != 0 {
				t.Fatal("retry changed the service, reset attempts or continued past rescue")
			}
			if i < 2 {
				if time.Since(before) != 12*time.Second || !errors.Is(err, errWinOriginalTimeout) {
					t.Fatal("a guard sweep received fresh startup time", err)
				}
			} else if err != nil || time.Since(before) != 0 {
				t.Fatal("rescue was not terminal")
			}
		}
	})
}

func TestWinColdStartRespectsTrialClock(t *testing.T) {
	for _, clock := range []string{"utc", "uptime"} {
		t.Run(clock, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := &startupWindows{mockWindows: syntheticWindows(t, true)}
				h.sameDevice()
				h.trap = func(op winChange) error {
					if op == startCore && h.u.full {
						if clock == "utc" {
							h.at.UTC += 15*60 - 2
						} else {
							h.at.Uptime += 15*time.Minute - 2*time.Second
						}
					}
					return nil
				}
				start := time.Now()
				tx, err := winAction(t.Context(), h, h.vault, command{action: "begin", preserve: true})
				// Two remaining trial seconds, then 48 seconds verifying the original.
				if time.Since(start) != 50*time.Second || tx.Phase != restored || tx.Candidate != "" ||
					wizardNotice(tx, err).Trial != "MIG09" || !errors.Is(err, errIdentity) {
					t.Fatal("a startup wait outlived the trial or truncated recovery", time.Since(start), err)
				}
				h.checkOriginal(t)
			})
		})
	}
}
