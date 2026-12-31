//go:build integration && busybox_field

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// The only synthetic boundaries here are the two daemons, kernel addresses,
// clock and process control. Use the shipping LocalAPI decoder, admission,
// journal, interrupted-write handling, snapshots and boot-link exchange.
type bbLabAPI struct {
	st                localStatus
	prefs             preferences
	frame             full.Frame
	kernel            []netip.Addr
	changeAfterStatus func()
}

func bbTestAPI(t *testing.T, version string) *bbLabAPI {
	t.Helper()
	a := &bbLabAPI{prefs: preferences{WantRunning: true, NetfilterMode: 2, CorpDNS: true}}
	if err := json.Unmarshal([]byte(testStatus), &a.st); err != nil {
		t.Fatal(err)
	}
	a.st.Version = version
	a.st.Self.HostName = "demo-arm64"
	a.st.Self.UserID = 9
	a.st.TailscaleIPs = append(a.st.TailscaleIPs, netip.MustParseAddr("fd7a:115c:a1e0::a"))
	a.kernel = append([]netip.Addr(nil), a.st.TailscaleIPs...)
	a.frame = full.Frame{Revision: ingest.LinuxFullRevision, LinuxProfile: ingest.LinuxFullVersion, Self: a.st.Self.ID, Source: "mc-" + demoRun, Peers: map[string]protocol.CorePeer{}}
	return a
}

func (a *bbLabAPI) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || req.Body != nil || req.Host != "local-tailscaled.sock" || req.Context().Err() != nil {
		return nil, errLocal
	}
	var payload any
	switch req.URL.RequestURI() {
	case "/localapi/v0/status?peers=false":
		payload = a.st
	case "/localapi/v0/prefs":
		payload = a.prefs
	case "/localapi/v0/observer/full":
		if a.st.Version != fullVersion {
			return nil, errLocal
		}
		payload = a.frame
	default:
		return nil, errLocal
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if a.changeAfterStatus != nil && req.URL.Path == "/localapi/v0/status" {
		a.changeAfterStatus()
		a.changeAfterStatus = nil
	}
	return &http.Response{Body: io.NopCloser(bytes.NewReader(body)), StatusCode: 200}, nil
}

func (a *bbLabAPI) query(ctx context.Context, probe linuxProbe) (identity, string, error) {
	checks := 0
	id, v, err := probe.read(ctx, a, func() error { checks++; return ctx.Err() }, func() ([]netip.Addr, error) { return a.kernel, nil })
	if err == nil && checks != 2 {
		return identity{}, "", errIdentity
	}
	return id, v, err
}

type bbTransferLab struct {
	*bbCrashHost
	stock, candidate *bbLabAPI
	original         string
	originalLink     os.FileInfo
	realPrelogin     func(linuxProbe) error
}

func bbLabStore(stage string) []byte {
	return []byte(`{"_machinekey":"opaque-marker","_profiles":"opaque-marker","profile-demo":"` + stage + `"}`)
}

func newBBTransferLab(t *testing.T) *bbTransferLab {
	t.Helper()
	l := bbTransferFixture(t, newBBLab(t))
	if bbPrivateWrite(l.original, bbLabStore("before")) != nil {
		t.Fatal("stock fixture")
	}
	return l
}

func bbTransferFixture(t *testing.T, f *bbCrashHost) *bbTransferLab {
	t.Helper()
	f.base = testBB1064Baseline()
	l := &bbTransferLab{bbCrashHost: f, stock: bbTestAPI(t, bb1064Version), candidate: bbTestAPI(t, fullVersion), original: f.j.dir + "/original.state"}
	var e error
	l.originalLink, e = os.Lstat(f.boot.active())
	if e != nil {
		t.Fatal("stock fixture")
	}
	return l
}

func (l *bbTransferLab) preflight(ctx context.Context) (baseline, error) {
	b := l.base
	b.Version = ""
	var e error
	b.Identity, b.Version, e = l.stock.query(ctx, bbProbe(b, false, true))
	if e != nil {
		return baseline{}, e
	}
	data, err := readFile(l.original, true, stateLimit)
	if err != nil || b.bbCheckProfile(data) != nil {
		return baseline{}, errFormat
	}
	return b, l.event("plan")
}

func (l *bbTransferLab) stopOriginal(ctx context.Context, tr transaction) error {
	if e := l.bbCrashHost.stopOriginal(ctx, tr); e != nil {
		return e
	}
	return bbAtomicWrite(l.original, bbLabStore("stopped"))
}

func (l *bbTransferLab) backup(ctx context.Context, tr transaction, stopped bool) (string, error) {
	dir := filepath.Join(l.j.dir, tr.ID)
	if !stopped && bbPrivateDir(dir) != nil {
		return "", errBackup
	}
	raw, e := readFile(l.original, true, stateLimit)
	if e != nil || tr.Original.bbCheckProfile(raw) != nil {
		return "", errFormat
	}
	b := snapshot{state: raw, unit: []byte("test launcher"), defaults: []byte(syntheticTarget)}
	defer b.clear()
	if e = bbPersist(ctx, filepath.Join(dir, bbBackupName(stopped)), b); e != nil {
		return "", e
	}
	return b.sum(), nil
}

func (l *bbTransferLab) startFull(ctx context.Context, tr transaction) (string, error) {
	if _, e := bbBackups(ctx, l.j.dir, tr); e != nil {
		return "", e
	}
	if e := bbInitializeFull(ctx, l.j.dir, tr); e != nil {
		return "", e
	}
	dir := filepath.Join(l.j.dir, tr.ID, "full")
	copied, err := readFile(dir+"/tailscaled.state", true, stateLimit)
	if err != nil || !bytes.Equal(copied, bbLabStore("stopped")) || bbInitializeFull(ctx, l.j.dir, tr) == nil {
		return "", errBackup
	}
	l.interrupt("initialized")
	// Simulate Full persisting a new profile. A rollback must never use it.
	if e := bbAtomicWrite(dir+"/tailscaled.state", bbLabStore("new-core")); e != nil {
		return "", e
	}
	probe := bbProbe(tr.Original, true, true)
	var id identity
	if l.realPrelogin != nil {
		err = l.realPrelogin(probe)
	} else {
		id, _, err = l.candidate.query(ctx, probe)
	}
	ok, e := bbTrialReady(tr, id, err)
	if e != nil {
		return "", e
	}
	if !ok {
		return "", errBBStart
	}
	if _, e := l.lab.startFull(ctx, tr); e != nil {
		return "", e
	}
	return strings.Repeat("c", 32), nil
}

func (l *bbTransferLab) inspect(ctx context.Context, tr transaction) (identity, error) {
	id, _, e := l.candidate.query(ctx, bbProbe(tr.Original, true, tr.preserves()))
	return id, e
}

func (l *bbTransferLab) restore(ctx context.Context, tr transaction) error {
	if _, e := bbBackups(ctx, l.j.dir, tr); e != nil {
		return e
	}
	raw, e := readFile(l.original, true, stateLimit)
	if e != nil || tr.Stopped != "" && !bytes.Equal(raw, bbLabStore("stopped")) {
		return errChanged
	}
	id, v, e := l.stock.query(ctx, bbProbe(tr.Original, false, true))
	if e != nil || v != tr.Original.Version || id != tr.Original.Identity {
		return errIdentity
	}
	return l.bbCrashHost.restore(ctx, tr)
}

func (l *bbTransferLab) runStep(ctx context.Context, action string) error {
	tr, e := l.j.load()
	if e != nil {
		return e
	}
	l.disk = tr
	return execute(ctx, l, &tr, command{action: action, id: tr.ID, preserve: true, sameNode: true})
}

func (l *bbTransferLab) assertRestored(t *testing.T) {
	t.Helper()
	tr, e := l.j.load()
	if e != nil || tr.Phase != restored || !tr.preserves() || tr.Original.Version != bb1064Version || tr.Attempts != 0 {
		t.Fatal("recovery not verified", e, tr.Phase)
	}
	orig, e := os.Lstat(l.boot.active())
	if e != nil || !os.SameFile(l.originalLink, orig) {
		t.Fatal("original link inode changed")
	}
	if _, e := bbBackups(t.Context(), l.j.dir, tr); e != nil {
		t.Fatal("backup damaged", e)
	}
	raw, e := readFile(l.original, true, stateLimit)
	if e != nil || !bytes.Equal(raw, bbLabStore("stopped")) {
		t.Fatal("stock state overwritten")
	}
}

func TestBusyBox1064TransferAndReturn(t *testing.T) {
	bbRequireLab(t)
	l := newBBTransferLab(t)
	var msg bytes.Buffer
	if e := l.runStep(t.Context(), "plan"); e != nil || l.mutations != 0 || !bbMissing(l.j.dir+"/"+journalName) {
		t.Fatal("plan wrote transaction", e)
	}
	if bbReport(&msg, command{action: "plan"}, transaction{}, nil) != nil || !strings.Contains(msg.String(), "plan --preserve") || strings.Contains(msg.String(), "Separate login required") {
		t.Fatal("wrong preflight advice")
	}
	for _, step := range []struct{ action, phase string }{{"begin", awaitingIdentity}, {"verify", verified}, {"confirm", committed}} {
		if e := l.runStep(t.Context(), step.action); e != nil {
			t.Fatal(step.action, e)
		}
		tr, e := l.j.load()
		if e != nil || tr.Schema != linuxPreserveSchema || tr.Phase != step.phase || !bbMatch(tr, tr.Original.Identity) || tr.Stopped == tr.Before {
			t.Fatal("lost identity or snapshot", step.action)
		}
		if _, on, e := l.boot.read(tr.ID); e != nil || !on {
			t.Fatal("wrong startup link")
		}
		if step.action == "begin" {
			msg.Reset()
			if bbReport(&msg, command{action: "begin", preserve: true}, tr, nil) != nil || !strings.Contains(msg.String(), "--same-node") || strings.Contains(msg.String(), " up --") {
				t.Fatal("asked for login")
			}
			raw, err := readFile(filepath.Join(l.j.dir, journalName), true, 8192)
			if err != nil {
				t.Fatal("journal unreadable")
			}
			for _, v := range []string{"client-a", "network-test", "demo-arm64", "opaque-marker", "100.64.0.10", "_profiles"} {
				if bytes.Contains(raw, []byte(v)) {
					t.Fatal("cleartext data in journal")
				}
			}
			for _, bad := range []func(*transaction){
				func(b *transaction) { b.Original.Daemon = hash([]byte("wrong daemon")) },
				func(b *transaction) { b.Original.Installation = hash([]byte("wrong pair")) },
				func(b *transaction) { b.Original.Version = "1.106.4" },
				func(b *transaction) { b.Original.Version = "1.106.6" },
				func(b *transaction) { b.Candidate = hash([]byte("other node")) },
				func(b *transaction) { b.Phase = waiting },
				func(b *transaction) { b.Schema = schema },
			} {
				invalid := tr
				bad(&invalid)
				data, err := json.Marshal(invalid)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := decodeJournal(data); !errors.Is(err, errInvalid) {
					t.Fatal("accepted altered migration")
				}
			}
		}
	}
	tr, e := l.j.load()
	if e != nil {
		t.Fatal(e)
	}
	l.at.Boot = hash([]byte("later boot"))
	starts := 0
	done, e := bbDispatch(t.Context(), l, &tr, tr.ID, func() error {
		starts++
		if bbInitializeFull(t.Context(), l.j.dir, tr) == nil {
			return errBackup
		}
		raw, e := readFile(filepath.Join(l.j.dir, tr.ID, "full", "tailscaled.state"), true, stateLimit)
		if e != nil || !bytes.Equal(raw, bbLabStore("new-core")) {
			return errBackup
		}
		return nil
	})
	if done || e != nil || starts != 1 {
		t.Fatal("committed reboot replayed the handoff")
	}
	if e := l.runStep(t.Context(), "rollback"); e != nil {
		t.Fatal(e)
	}
	l.assertRestored(t)
}

func TestBusyBox1064RejectBeforeStop(t *testing.T) {
	bbRequireLab(t)
	for name, change := range map[string]func(*bbTransferLab){
		"unknown-build": func(l *bbTransferLab) { l.stock.st.Version = "1.106.4-tabcdef012" },
		"wrong-daemon":  func(l *bbTransferLab) { l.base.Daemon = hash([]byte("wrong")) },
		"wrong-cli": func(l *bbTransferLab) {
			l.base.Installation = bbInstallation(l.base.Daemon, hash([]byte("other")), syntheticTarget)
		},
		"wrong-link":               func(l *bbTransferLab) { l.base.Installation = bbInstallation(l.base.Daemon, bb1064CLI, "unknown") },
		"no-profiles":              func(l *bbTransferLab) {},
		"different-on-second-read": func(l *bbTransferLab) { l.stock.changeAfterStatus = func() { l.stock.st.Self.UserID++ } },
		"changed-during-backup": func(l *bbTransferLab) {
			l.hook = func(s string) {
				if s == "plan" {
					l.base.Installation = hash([]byte("replaced"))
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newBBTransferLab(t)
			if name == "no-profiles" && bbAtomicWrite(l.original, []byte(`{"_machinekey":"opaque-marker"}`)) != nil {
				t.Fatal("write marker")
			}
			change(l)
			if e := l.runStep(t.Context(), "begin"); e == nil || l.mutations != 0 || !bbMissing(l.j.dir+"/"+journalName) {
				t.Fatal("accepted unverified stock")
			}
			file, e := os.Lstat(l.boot.active())
			if e != nil || !os.SameFile(file, l.originalLink) {
				t.Fatal("boot changed")
			}
		})
	}
}

func TestBusyBox1064RollbackOnDrift(t *testing.T) {
	bbRequireLab(t)
	for _, stage := range []string{"begin", "verify", "confirm"} {
		for name, change := range map[string]func(*bbLabAPI){
			"node":          func(a *bbLabAPI) { a.st.Self.ID = "other-node"; a.frame.Self = a.st.Self.ID },
			"account":       func(a *bbLabAPI) { a.st.Self.UserID++ },
			"host":          func(a *bbLabAPI) { a.st.Self.HostName = "other-device" },
			"tags":          func(a *bbLabAPI) { a.st.Self.Tags = []string{"tag:sample"} },
			"network":       func(a *bbLabAPI) { a.st.CurrentTailnet.StableID = "other-network" },
			"ipv6":          func(a *bbLabAPI) { a.st.TailscaleIPs = a.st.TailscaleIPs[:1] },
			"kernel":        func(a *bbLabAPI) { a.kernel = a.kernel[1:] },
			"policy":        func(a *bbLabAPI) { a.prefs.CorpDNS = false },
			"routes":        func(a *bbLabAPI) { a.prefs.RouteAll = true },
			"login":         func(a *bbLabAPI) { a.st.BackendState = "NeedsLogin" },
			"approval":      func(a *bbLabAPI) { a.st.BackendState = "NeedsMachineAuth" },
			"expired":       func(a *bbLabAPI) { a.st.Self.Expired = true },
			"not-full":      func(a *bbLabAPI) { a.frame.LinuxProfile = "" },
			"between-reads": func(a *bbLabAPI) { a.changeAfterStatus = func() { a.st.Self.HostName = "changed" } },
		} {
			t.Run(stage+"/"+name, func(t *testing.T) {
				l := newBBTransferLab(t)
				for _, step := range []string{"begin", "verify", "confirm"} {
					if step == stage {
						break
					}
					if e := l.runStep(t.Context(), step); e != nil {
						t.Fatal(e)
					}
				}
				change(l.candidate)
				if e := l.runStep(t.Context(), stage); !errors.Is(e, errIdentity) {
					t.Fatal("wrong failure", e)
				}
				l.assertRestored(t)
			})
		}
	}
}

func TestBusyBox1064UnconfirmedRecovery(t *testing.T) {
	bbRequireLab(t)
	for _, scenario := range []string{"timeout", "reboot", "timeout-after-verify", "reboot-after-verify", "unsafe-recovery", "wrong-stock-version", "damaged-copy"} {
		t.Run(scenario, func(t *testing.T) {
			l := newBBTransferLab(t)
			if e := l.runStep(t.Context(), "begin"); e != nil {
				t.Fatal(e)
			}
			if strings.HasSuffix(scenario, "after-verify") {
				if e := l.runStep(t.Context(), "verify"); e != nil {
					t.Fatal(e)
				}
			}
			tr, e := l.j.load()
			if e != nil {
				t.Fatal(e)
			}
			if strings.HasPrefix(scenario, "reboot") {
				l.at.Boot = hash([]byte("second boot"))
			} else {
				l.at.UTC += int64(window / time.Second)
			}
			switch scenario {
			case "wrong-stock-version":
				l.stock.st.Version = "1.106.6"
			case "unsafe-recovery":
				l.stock.st.Self.ID = "unexpected-stock"
			case "damaged-copy":
				if bbAtomicWrite(filepath.Join(l.j.dir, tr.ID, "stopped", "tailscaled.state"), bbLabStore("tampered")) != nil {
					t.Fatal("bad fixture")
				}
			}
			for i := 1; i <= maxAttempts; i++ {
				done, e := bbDispatch(t.Context(), l, &tr, tr.ID, func() error { t.Fatal("started unconfirmed core"); return nil })
				switch scenario {
				case "unsafe-recovery", "wrong-stock-version", "damaged-copy":
					if !errors.Is(e, errRestore) || tr.Attempts != i || done != (i == maxAttempts) {
						t.Fatal("unverified recovery", e)
					}
					if _, on, x := l.boot.read(tr.ID); x != nil || !on {
						t.Fatal("released recovery hook early")
					}
					tr, e = l.j.load()
					if e != nil {
						t.Fatal(e)
					}
				default:
					if !done || !errors.Is(e, errExpired) {
						t.Fatal("expiry", e)
					}
					l.assertRestored(t)
					return
				}
			}
			if tr.Phase != rescue {
				t.Fatal("exceeded recovery limit")
			}
		})
	}
}

// Kill only a synthetic helper, then have a fresh supervisor recover the
// durable journal. No daemon, host init script or device state is involved.
func TestBusyBox1064InterruptedHandoff(t *testing.T) {
	bbRequireLab(t)
	if root := os.Getenv("OBSERVER_TRANSFER_ROOT"); root != "" {
		if filepath.Dir(root) != os.TempDir() && filepath.Dir(filepath.Dir(root)) != os.TempDir() || safeDir(root, true) != nil {
			t.Fatal("fixture escaped lab")
		}
		l := bbTransferFixture(t, bbFixture(root, os.Getenv("OBSERVER_TRANSFER_STEP")))
		lock, e := l.j.lock()
		if e != nil {
			t.Fatal(e)
		}
		defer func() {
			if closeFile(lock) != nil {
				t.Error("unlock")
			}
		}()
		for _, action := range []string{"begin", "verify", "confirm", "rollback"} {
			if e := l.runStep(t.Context(), action); e != nil {
				t.Fatal(action, e)
			}
		}
		t.Fatal("did not interrupt transaction")
	}
	for _, point := range []string{"second-snapshot", "initialized", awaitingIdentity, verified, committing, recovering} {
		t.Run(point, func(t *testing.T) {
			l := newBBTransferLab(t)
			exe, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			c := exec.CommandContext(ctx, exe, "-test.run=^TestBusyBox1064InterruptedHandoff$")
			c.Env = append(bbEnv(), "TMPDIR="+os.TempDir(), "OBSERVER_TRANSFER_ROOT="+l.j.dir, "OBSERVER_TRANSFER_STEP="+point)
			var failure *exec.ExitError
			if err := c.Run(); !errors.As(err, &failure) || failure.ExitCode() != 77 {
				t.Fatal("interruption was not reached", err)
			}
			lock, e := l.j.lock()
			if e != nil {
				t.Fatal(e)
			}
			defer func() {
				if closeFile(lock) != nil {
					t.Error("unlock")
				}
			}()
			tr, e := l.j.load()
			if e != nil || !tr.preserves() || tr.Stopped == "" {
				t.Fatal("not a recoverable handoff", e)
			}
			l.at.Boot = hash([]byte("boot after interruption"))
			done, e := bbDispatch(ctx, l, &tr, tr.ID, func() error { t.Fatal("resumed candidate"); return nil })
			if !done || e != nil && !errors.Is(e, errExpired) {
				t.Fatal("failed recovery", e)
			}
			l.assertRestored(t)
		})
	}
}
