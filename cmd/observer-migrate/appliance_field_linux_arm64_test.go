//go:build integration && busybox_field

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func init() { debug.SetMaxThreads(32) }

// This suite runs only in a disposable network namespace. No host init
// directory, daemon socket, state store, credentials or devices are mounted.
func bbRequireLab(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 || os.TempDir() != "/observer-lab" || safeDir(os.TempDir(), true) != nil ||
		bbMissing("/.dockerenv") || !bbMissing(socketPath) || !bbMissing("/dev/net/tun") ||
		!bbMissing("/sys/class/net/tailscale0") || bbHost() == nil {
		t.Fatal("refusing to run outside the isolated test container")
	}
	ns, e := net.Interfaces()
	if e != nil || len(ns) != 1 || ns[0].Name != "lo" {
		t.Fatal("expected network=none")
	}
	var st unix.Statfs_t
	if unix.Statfs(os.TempDir(), &st) != nil || st.Type != unix.TMPFS_MAGIC || !errors.Is(persistentDir(os.TempDir()), errPersistent) {
		t.Fatal("test must be on tmpfs and production migration must refuse it")
	}
	data, err := os.ReadFile("/proc/self/status")
	// Older ARM kernels support PR_GET_NO_NEW_PRIVS but do not expose it
	// in procfs. Query the actual inherited restriction on the calling task.
	nnp, nerr := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil || !bytes.Contains(data, []byte("CapEff:\t0000000000000000")) || nerr != nil || nnp != 1 {
		t.Fatal("expected drop all and no new privileges")
	}
}

const syntheticTarget = "../init.d/tailscale"

type bbCrashHost struct {
	*lab
	j    journal
	boot bbBoot
	cut  string
}

func bbFixture(root, cut string) *bbCrashHost {
	return &bbCrashHost{newLab(), journal{root}, bbBoot{root + "/init", root + "/operator"}, cut}
}

func (f *bbCrashHost) interrupt(at string) {
	if f.cut == at {
		os.Exit(77)
	}
}

func (f *bbCrashHost) save(t transaction) error {
	if err := f.j.save(t); err != nil {
		return err
	}
	f.disk = t
	if t.Phase == switching && t.Stopped != "" {
		f.interrupt("second-snapshot")
	}
	f.interrupt(t.Phase)
	return nil
}

func (f *bbCrashHost) backup(ctx context.Context, t transaction, stopped bool) (string, error) {
	dir := filepath.Join(f.j.dir, t.ID)
	if !stopped && bbPrivateDir(dir) != nil {
		return "", errBackup
	}
	b := snapshot{state: []byte("{\"_machinekey\":\"synthetic\",\"profile\":\"" + bbBackupName(stopped) + "\"}"), defaults: []byte(syntheticTarget), unit: []byte("test launcher")}
	defer b.clear()
	if e := bbPersist(ctx, dir+"/"+bbBackupName(stopped), b); e != nil {
		return "", e
	}
	return b.sum(), nil
}

func (f *bbCrashHost) stopOriginal(ctx context.Context, t transaction) error {
	if err := f.lab.stopOriginal(ctx, t); err != nil {
		return err
	}
	if err := f.boot.exchange(t.ID, syntheticTarget, true); err != nil {
		return err
	}
	f.interrupt("link-exchanged")
	return nil
}

func (f *bbCrashHost) startFull(ctx context.Context, t transaction) (string, error) {
	if _, e := bbBackups(ctx, f.j.dir, t); e != nil {
		return "", e
	}
	f.interrupt("core-start")
	return f.lab.startFull(ctx, t)
}

func (f *bbCrashHost) restore(ctx context.Context, t transaction) error {
	link, e := bbBackups(ctx, f.j.dir, t)
	if e != nil {
		return e
	}
	if err := f.lab.restore(ctx, t); err != nil {
		return err
	}
	return f.boot.exchange(t.ID, link, false)
}

func (f *bbCrashHost) command(ctx context.Context, action string) error {
	current, e := f.j.load()
	if e != nil {
		return e
	}
	f.disk = current
	return execute(ctx, f, &current, command{action: action, id: current.ID, expected: demoNode})
}

func newBBLab(t *testing.T) *bbCrashHost {
	t.Helper()
	root := t.TempDir()
	if os.Chmod(root, 0700) != nil {
		t.Fatal("private root")
	}
	f := bbFixture(root, "")
	if bbPrivateDir(f.boot.dir) != nil || os.Symlink(syntheticTarget, f.boot.active()) != nil {
		t.Fatal("init fixture")
	}
	return f
}

// The helper abandons the real on-disk lock/journal at each selected
// transition. The parent opens them anew without sharing any in-memory state.
func TestBusyBoxInterruptedTransactions(t *testing.T) {
	bbRequireLab(t)
	if root := os.Getenv("OBSERVER_SYNTHETIC_ROOT"); root != "" {
		if filepath.Dir(root) != os.TempDir() && filepath.Dir(filepath.Dir(root)) != os.TempDir() || safeDir(root, true) != nil {
			t.Fatal("fixture escaped lab")
		}
		f := bbFixture(root, os.Getenv("OBSERVER_SYNTHETIC_CUT"))
		lock, e := f.j.lock()
		if e != nil {
			t.Fatal(e)
		}
		defer func() {
			if closeFile(lock) != nil {
				t.Error("lock release")
			}
		}()
		for _, v := range []string{"begin", "verify", "confirm", "rollback"} {
			if e := f.command(t.Context(), v); e != nil {
				t.Fatal(e)
			}
		}
		t.Fatal("unexpected end of child process")
	}
	for _, point := range []string{switching, "link-exchanged", "second-snapshot", "core-start", waiting, verified, committing, committed, recovering, restored} {
		t.Run(point, func(t *testing.T) {
			f := newBBLab(t)
			link, e := os.Lstat(f.boot.active())
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			exe, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			c := exec.CommandContext(ctx, exe, "-test.run=^TestBusyBoxInterruptedTransactions$")
			c.Env = append(bbEnv(), "TMPDIR="+os.TempDir(), "OBSERVER_SYNTHETIC_ROOT="+f.j.dir, "OBSERVER_SYNTHETIC_CUT="+point)
			var failed *exec.ExitError
			if err := c.Run(); !errors.As(err, &failed) || failed.ExitCode() != 77 {
				t.Fatalf("child did not stop at %s", point)
			}
			lock, e := f.j.lock()
			if e != nil {
				t.Fatal(e)
			}
			defer func() {
				if closeFile(lock) != nil {
					t.Error("lock")
				}
			}()
			if _, e = f.j.lock(); !errors.Is(e, errBusy) {
				t.Fatal("simultaneous writer")
			}
			current, e := f.j.load()
			if e != nil || !current.valid() {
				t.Fatal("crash did not leave a recoverable journal")
			}
			if _, e = bbBackups(ctx, f.j.dir, current); e != nil {
				t.Fatal("backup missing after crash")
			}
			f.at.Boot = hash([]byte("new synthetic boot"))
			starts := 0
			done, e := bbDispatch(ctx, f, &current, current.ID, func() error { starts++; return nil })
			if e != nil && !errors.Is(e, errExpired) {
				t.Fatal(e)
			}
			if point == committed {
				if done || starts != 1 || current.Phase != committed {
					t.Fatal("lost durable commit")
				}
				if e = f.command(ctx, "rollback"); e != nil {
					t.Fatal(e)
				}
			} else if !done || starts != 0 || current.Phase != restored {
				t.Fatal("restarted unconfirmed Full")
			}
			recovered, e := f.j.load()
			original, statErr := os.Lstat(f.boot.active())
			if e != nil || recovered.Phase != restored || statErr != nil || !os.SameFile(original, link) {
				t.Fatal("original startup entry was not restored by inode")
			}
		})
	}
}

func TestBusyBoxNativePrivateFiles(t *testing.T) {
	bbRequireLab(t)
	f := newBBLab(t)
	if e := f.command(t.Context(), "begin"); e != nil {
		t.Fatal(e)
	}
	tr, e := f.j.load()
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(f.j.dir, tr.ID)
	s, e := bbLoadSnapshot(t.Context(), dir+"/stopped", tr.Stopped)
	if e != nil {
		t.Fatal(e)
	}
	defer s.clear()
	if bbPrivateDir(dir+"/full") != nil || materializeInitialState(t.Context(), dir+"/full", s, tr.Stopped) != nil {
		t.Fatal("one-time transfer")
	}
	if materializeInitialState(t.Context(), dir+"/full", s, tr.Stopped) == nil {
		t.Fatal("overwrote initial state")
	}
	if _, e = bbBackups(t.Context(), f.j.dir, tr); e != nil {
		t.Fatal(e)
	}
	if e = os.Link(dir+"/stopped/tailscaled.state", dir+"/alias"); e != nil {
		t.Fatal(e)
	}
	if _, e = bbBackups(t.Context(), f.j.dir, tr); e == nil {
		t.Fatal("hard-linked snapshot")
	}
	if e = os.Remove(dir + "/alias"); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(dir+"/before/tailscaled.state", []byte("damaged"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = bbBackups(t.Context(), f.j.dir, tr); e == nil {
		t.Fatal("tampered backup")
	}
	f.at.UTC += int64(window / time.Second)
	for i := 1; i <= maxAttempts; i++ {
		done, e := bbDispatch(t.Context(), f, &tr, tr.ID, func() error { t.Fatal("started"); return nil })
		if !errors.Is(e, errRestore) || tr.Attempts != i || done != (i == maxAttempts) {
			t.Fatal("recovery bounds")
		}
	}
	if tr.Phase != rescue {
		t.Fatal("missing rescue state")
	}
	if e = os.WriteFile(f.j.dir+"/"+journalName, []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = f.j.load(); e == nil {
		t.Fatal("accepted corrupted journal")
	}
}

func TestBusyBoxNativeStartupProtection(t *testing.T) {
	bbRequireLab(t)
	f := newBBLab(t)
	if e := os.Symlink("unrelated", f.boot.reserve(demoRun)); e != nil {
		t.Fatal(e)
	}
	if f.boot.exchange(demoRun, syntheticTarget, true) == nil {
		t.Fatal("replaced an unrelated link")
	}
	if s, e := os.Readlink(f.boot.active()); e != nil || s != syntheticTarget {
		t.Fatal("original link changed")
	}
	if e := os.Chmod(f.boot.dir, 0777); e != nil {
		t.Fatal(e)
	}
	if _, _, e := f.boot.read(""); e == nil {
		t.Fatal("world-writable startup")
	}
}

// A real, read-only Full binary uses only userspace networking and a memory
// store. No login command, TUN device or persistent profile is provided.
func TestBusyBoxNativePrelogin(t *testing.T) {
	bbRequireLab(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	// The test package is linked by its import path, unlike the shipping
	// main binary. Never derive the expected pin from the mounted tree.
	if !digest.MatchString(busyBoxManifest) {
		t.Fatal("test operator missing independent manifest pin")
	}
	if bbVerifyTree(ctx, kitDir, busyBoxManifest) != nil {
		t.Fatal("offline tree not pinned")
	}
	for path, want := range map[string]string{bbAgent: "Tailnet Observer 25j", fullBinary: "1.106.6"} {
		if path == bbAgent {
			path = kitDir + "/bin/observer-agent-full"
		}
		c := exec.CommandContext(ctx, path, "--version")
		c.Env = bbEnv()
		data, e := c.Output()
		if e != nil {
			t.Fatal("version query failed")
		}
		if !strings.HasPrefix(string(data), want) {
			t.Fatal("unexpected version")
		}
	}
	root := t.TempDir()
	socket := root + "/control.sock"
	spec := bbSpec{path: fullBinary, args: []string{"--tun=userspace-networking", "--state=mem:", "--statedir=" + root, "--socket=" + socket, "--port=0"}}
	p, e := spec.launch(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if e := p.stop(ctx); e != nil {
			t.Error("memory-only core did not exit cleanly", e)
		}
	}()
	imposter := p
	imposter.instance = demoRun
	if imposter.stop(ctx) == nil || p.verify() != nil {
		t.Fatal("wrong invocation signalled")
	}
	ready, cancelReady := context.WithTimeout(ctx, 15*time.Second)
	defer cancelReady()
	rt := &http.Transport{DisableKeepAlives: true, DialContext: func(d context.Context, _, _ string) (net.Conn, error) { return connectLocal(d, socket, p.pid) }}
	defer rt.CloseIdleConnections()
	for ready.Err() == nil {
		var st localStatus
		if readLocal(ready, rt, "status?peers=false", &st) == nil {
			if st.TUN {
				t.Fatal("unexpected active VPN")
			}
			if st.Version != fullVersion || p.verify() != nil {
				t.Fatal("wrong core")
			}
			if st.BackendState != "NeedsLogin" {
				if st.BackendState != "Starting" && st.BackendState != "NoState" {
					t.Fatal("unexpected backend state before login")
				}
				if bbSleep(ready, 200*time.Millisecond) != nil {
					break
				}
				continue
			}
			if c, e := connectLocal(ctx, socket, p.pid+1); e == nil {
				if c.Close() != nil {
					t.Error("socket close")
				}
				t.Fatal("wrong peer accepted")
			}
			second, e := bbFind(ctx, spec)
			if e != nil || second.instance != p.instance {
				t.Fatal("lost invocation")
			}
			t.Run("preserve-1064-refuses-real-login", func(t *testing.T) {
				l := newBBTransferLab(t)
				called := false
				l.realPrelogin = func(probe linuxProbe) error {
					called = true
					_, _, err := probe.read(ready, rt, p.verify, func() ([]netip.Addr, error) {
						t.Fatal("checked an interface for an unauthenticated core")
						return nil, errIdentity
					})
					if !errors.Is(err, errIdentity) || errors.Is(err, errPending) {
						t.Fatal("real login request was not rejected immediately", err)
					}
					return err
				}
				if e := l.runStep(t.Context(), "begin"); !called || !errors.Is(e, errIdentity) {
					t.Fatal("accepted a logged-out core", e)
				}
				l.assertRestored(t)
			})
			t.Log(fmt.Sprint("isolated core ", fullVersion, " · NeedsLogin · TUN=false"))
			return
		}
		if bbSleep(ready, 200*time.Millisecond) != nil {
			break
		}
	}
	t.Fatal("missing offline pre-login state")
}
