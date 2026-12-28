package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	kitrelease "github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

func TestWinServiceScope(t *testing.T) {
	p := windowsfull.TrialPaths{Original: `C:\Program Files\Tailscale\tailscaled.exe`, FullDir: `C:\Program Files\Tailnet Observer Full`}
	c := mgr.Config{ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, ServiceStartName: "LocalSystem", StartType: windows.SERVICE_AUTO_START,
		BinaryPathName: `"` + p.Original + `"`, DisplayName: "Tailscale"}
	orig, err := fixedUnit(p, c)
	if err != nil || !orig.valid() || orig.full || !orig.automatic {
		t.Fatal(err)
	}
	for _, edit := range []func(*mgr.Config){
		func(c *mgr.Config) { c.ServiceType = windows.SERVICE_WIN32_SHARE_PROCESS },
		func(c *mgr.Config) { c.BinaryPathName += " --state=other" },
		func(c *mgr.Config) { c.ServiceStartName = "LocalService" },
		func(c *mgr.Config) { c.DisplayName = windowsfull.TrialName },
		func(c *mgr.Config) { c.StartType = windows.SERVICE_DISABLED },
		func(c *mgr.Config) { c.DelayedAutoStart = true },
		func(c *mgr.Config) { c.BinaryPathName = p.Original },
	} {
		other := c
		edit(&other)
		if _, err := fixedUnit(p, other); err == nil {
			t.Fatal("accepted a different service")
		}
	}
	c.DisplayName = windowsfull.TrialName
	c.BinaryPathName = `"` + p.Core(true) + `"`
	c.StartType = windows.SERVICE_DEMAND_START
	trial, err := fixedUnit(p, c)
	if err != nil || !trial.full || trial.automatic || orig.layout != trial.layout {
		t.Fatal("isolated layout", err)
	}
	c.Dependencies = []string{"another"}
	altered, err := fixedUnit(p, c)
	if err != nil || orig.layout == altered.layout {
		t.Fatal("missed service change", err)
	}
	for _, bad := range []struct {
		from winUnit
		op   winChange
		auto bool
	}{
		{orig, stageCore, true}, {orig, commitCore, true}, {orig, originalCore, true}, {trial, stageCore, false},
		{trial, startCore, true}, {orig, startCore, false}, {trial, stopCore, false}, {trial, commitCore, true}, {orig, winChange(255), false},
	} {
		if _, _, err := targetUnit(bad.from, bad.op, bad.auto); err == nil {
			t.Fatal("forbidden change", bad.op)
		}
	}
	trial.running = true
	trial.instance = demoRun
	if _, _, err := targetUnit(trial, originalCore, false); err == nil {
		t.Fatal("switched a running core")
	}
}

func TestWinGuardScope(t *testing.T) {
	path := `C:\Program Files\Tailnet Observer Recovery\observer-migrate.exe`
	c := mgr.Config{ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, ServiceStartName: "LocalSystem", StartType: windows.SERVICE_AUTO_START,
		BinaryPathName: `"` + path + `" windows guard`}
	actions := []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 3 * time.Second}}
	if !reliableRecovery(c, actions, path) || reliableRecovery(c, nil, path) || reliableRecovery(c, actions, path+"x") {
		t.Fatal("invalid guard class")
	}
	for _, a := range []mgr.RecoveryAction{{Type: mgr.ComputerReboot}, {Type: mgr.ServiceRestart, Delay: time.Minute}, {Type: mgr.RunCommand}, {Type: mgr.NoAction}} {
		if reliableRecovery(c, append(actions, a), path) {
			t.Fatal("unsafe guard action")
		}
	}
	c.Dependencies = []string{"Tailscale"}
	if reliableRecovery(c, actions, path) {
		t.Fatal("guard depends on VPN")
	}
}

type fixtureAPI func(*http.Request) (*http.Response, error)

func (f fixtureAPI) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMeasuredOriginalBuild(t *testing.T) {
	const file, sum, stamp = "1.106.6", kitrelease.WindowsStock1066Service, kitrelease.WindowsStock1066Stamp
	for _, c := range []struct {
		name, pe, sha, first, last string
		trial, ok                  bool
	}{
		{"official", file, sum, stamp, stamp, false, true},
		{"unmeasured", "", "", stamp, stamp, false, false},
		{"wrong PE", "1.106.4", sum, stamp, stamp, false, false},
		{"other service", file, strings.Repeat("f", 64), stamp, stamp, false, false},
		{"other stamp", file, sum, stamp + "1", stamp + "1", false, false},
		{"plain stamp on revision", file, sum, file, file, false, false},
		{"changed after first read", file, sum, stamp, file, false, false},
		{"candidate must match Full", file, sum, stamp, stamp, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var states, prefs int
			rt := fixtureAPI(func(r *http.Request) (*http.Response, error) {
				var data string
				switch r.URL.RequestURI() {
				case "/localapi/v0/status?peers=false":
					v := c.first
					if states > 0 {
						v = c.last
					}
					states++
					data = strings.Replace(strings.Replace(testStatus, "1.106.4", v, 1), `"ID":"client-a"`, `"ID":"client-a","HostName":"synthetic"`, 1)
				case "/localapi/v0/prefs":
					prefs++
					data = `{"WantRunning":true,"ForceDaemon":true,"NetfilterMode":2}`
				default:
					t.Fatal("unexpected request")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
			})
			id, v, err := observeMeasuredWindows(t.Context(), rt, c.trial, func() ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("100.64.0.10")}, nil
			}, c.pe, c.sha, nil)
			if c.ok {
				if err != nil || states != 2 || prefs != 2 || v != file || !id.Policy.Unattended || id.Node != hash([]byte("client-a")) {
					t.Fatal("expected verified original", err)
				}
			} else if err == nil || v != "" || id != (identity{}) {
				t.Fatal("accepted uncertain version")
			}
		})
	}
}

func TestWinObservation(t *testing.T) {
	for _, test := range []string{"original", "candidate", "pending", "starting", "wrong build", "wrong frame", "previous frame revision", "unknown frame revision", "stale", "name changed", "owner changed", "tag changed", "address changed", "user changed", "tunnel gone", "missing prefs", "redirect", "custom"} {
		t.Run(test, func(t *testing.T) {
			trial := test != "original"
			status := strings.Replace(testStatus, `"ID":"client-a"`, `"ID":"client-a","HostName":"synthetic","UserID":4,"Tags":["tag:lab"]`, 1)
			if trial && test != "wrong build" {
				status = strings.Replace(status, "1.106.4", kitrelease.WindowsCoreLong, 1)
			}
			if test == "pending" {
				status = strings.Replace(status, "Running", "NeedsLogin", 1)
			} else if test == "starting" {
				status = strings.Replace(status, "Running", "Starting", 1)
			}
			prefs := `{"WantRunning":true,"ForceDaemon":true,"NetfilterMode":2}`
			count := map[string]int{}
			rt := fixtureAPI(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" || r.Host != "local-tailscaled.sock" || r.Body != nil || len(r.Header) != 0 {
					t.Fatal("unexpected API request")
				}
				path := r.URL.RequestURI()
				count[path]++
				var b string
				code := 200
				switch path {
				case "/localapi/v0/status?peers=false":
					b = status
					if test == "redirect" {
						code = 302
					}
					if count[path] > 1 && test == "stale" {
						b = strings.Replace(b, "client-a", "client-b", 1)
					}
					if count[path] > 1 {
						switch test {
						case "name changed":
							b = strings.Replace(b, "synthetic", "another", 1)
						case "owner changed":
							b = strings.Replace(b, `"UserID":4`, `"UserID":8`, 1)
						case "tag changed":
							b = strings.Replace(b, "tag:lab", "tag:other", 1)
						case "address changed":
							b = strings.Replace(b, "100.64.0.10", "100.64.0.11", 1)
						}
					}
				case "/localapi/v0/prefs":
					b = prefs
					if test == "missing prefs" {
						b = "{}"
					}
					if count[path] > 1 && test == "user changed" {
						b = strings.Replace(b, `"ForceDaemon":true`, `"ForceDaemon":false`, 1)
					}
					if test == "custom" {
						b = strings.Replace(b, "{", `{"RunSSH":true,`, 1)
					}
				case "/localapi/v0/observer/full":
					if !trial {
						t.Fatal("queried original for Full data")
					}
					revision := ingest.WindowsFullRevision
					switch test {
					case "previous frame revision":
						revision = ingest.FullRevision
					case "unknown frame revision":
						revision = strings.Repeat("0", 40)
					}
					b = fmt.Sprintf(`{"Revision":"%s","Self":"client-a","Source":"mc-%s","Peers":{}}`, revision, demoRun)
					if test == "wrong frame" {
						b = strings.Replace(b, "client-a", "another", 1)
					}
				default:
					t.Fatal("non-whitelisted API request")
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(b))}, nil
			})
			id, v, err := observeWindows(t.Context(), rt, trial, func() ([]netip.Addr, error) {
				if test == "tunnel gone" {
					return nil, errIdentity
				}
				if test == "address changed" && count["/localapi/v0/status?peers=false"] > 1 {
					return []netip.Addr{netip.MustParseAddr("100.64.0.11")}, nil
				}
				return []netip.Addr{netip.MustParseAddr("100.64.0.10")}, nil
			})
			switch test {
			case "candidate", "original":
				if err != nil || id.Node != hash([]byte("client-a")) || !id.Policy.Unattended || v == "" || !digest.MatchString(id.Addresses) || !digest.MatchString(id.Device) {
					t.Fatal("identity not verified", err)
				}
				if trial && (v != kitrelease.WindowsCoreLong || count["/localapi/v0/observer/full"] != 1 ||
					count["/localapi/v0/status?peers=false"] != 2 || count["/localapi/v0/prefs"] != 2) {
					t.Fatal("candidate verification did not bracket the Windows frame")
				}
			case "previous frame revision", "unknown frame revision", "wrong frame":
				if !errors.Is(err, errIdentity) || id != (identity{}) || v != "" || count["/localapi/v0/observer/full"] != 1 {
					t.Fatal("failed to reject mismatched candidate evidence", err)
				}
			case "pending", "starting":
				if !errors.Is(err, errPending) || errors.Is(err, errStarting) != (test == "starting") || len(count) != 1 {
					t.Fatal("unexpected pending behavior", err)
				}
			default:
				if err == nil || id != (identity{}) || v != "" {
					t.Fatal("accepted changed evidence")
				}
			}
		})
	}
	// Invalid ownership cannot trigger even a local named pipe open.
	tr := windowsTransport(winUnit{})
	if _, err := tr.DialContext(t.Context(), "tcp", "local-tailscaled.sock:80"); !errors.Is(err, errLocal) {
		t.Fatal("no owner")
	}
	if _, err := tr.DialContext(t.Context(), "tcp", "example.invalid:80"); !errors.Is(err, errLocal) {
		t.Fatal("wrong endpoint")
	}
}
