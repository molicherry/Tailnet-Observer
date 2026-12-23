package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestAutoKeepsPreparedHostOffline(t *testing.T) {
	none := func() ([]net.Interface, error) { return nil, nil }
	missing := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	if m, err := detectHostInstallation(missing, none); err != nil || m != modeStandalone {
		t.Fatal("empty server should support automatic standalone enrollment")
	}
	for _, marker := range []string{"/opt/observer-full", "/var/lib/observer-tailscaled", "/etc/systemd/system/observer-tailscaled.service",
		"/var/lib/observer-migrate", hostSocket, "/usr/sbin/tailscaled", "/var/lib/tailscale",
		"/etc/default/tailscaled", "/etc/tailscale", "/run/tailscale", "/etc/systemd/system/tailscaled.socket"} {
		stat := func(path string) (os.FileInfo, error) {
			if path == marker {
				return nil, nil
			}
			return missing(path)
		}
		if m, err := detectHostInstallation(stat, none); err != nil || m != modeHost {
			t.Fatal("could silently create a second node while offline", marker)
		}
	}
	if m, err := detectHostInstallation(missing, func() ([]net.Interface, error) {
		return []net.Interface{{Name: linuxDevice}}, nil
	}); err != nil || m != modeHost {
		t.Fatal("interface ignored")
	}
	if m, err := detectHostInstallation(func(string) (os.FileInfo, error) { return nil, os.ErrPermission }, none); err == nil || m != "" {
		t.Fatal("unknown state treated as clean")
	}
}

func TestHostTransportReadsOnly(t *testing.T) {
	for _, path := range []string{"/localapi/v0/prefs", "/localapi/v0/status?peers=false", "/localapi/v0/whois?addr=100.64.0.3%3A8080", "/localapi/v0/whois?addr=%5Bfd7a%3A115c%3Aa1e0%3A%3A2%5D%3A8080"} {
		r, e := http.NewRequest(http.MethodGet, "http://local-tailscaled.sock"+path, nil)
		if e != nil || !allowedHostRead(r) {
			t.Fatal("read rejected", path)
		}
		for _, method := range []string{"PUT", "PATCH", "POST", "DELETE", "HEAD"} {
			r.Method = method
			if allowedHostRead(r) {
				t.Fatal("accepted unapproved method")
			}
		}
	}
	for _, u := range []string{"http://localhost/localapi/v0/prefs", "https://local-tailscaled.sock/localapi/v0/prefs", "http://local-tailscaled.sock/localapi/v0/status", "http://local-tailscaled.sock/localapi/v0/logout", "http://local-tailscaled.sock/localapi/v0/prefs?", "http://local-tailscaled.sock/localapi/v0/whois?addr=127.0.0.1%3A8080", "http://local-tailscaled.sock/localapi/v0/whois?addr=100.64.0.3%3A0", "http://local-tailscaled.sock/localapi/v0/whois?addr=100.64.0.3%3A3000&x=1", "http://local-tailscaled.sock/localapi/v0/whois?addr=100.64.0.3%3A3000&addr=100.64.0.3%3A3000"} {
		r, e := http.NewRequest(http.MethodGet, u, nil)
		if e != nil || allowedHostRead(r) {
			t.Fatal("accepted unapproved route")
		}
	}
	if _, e := listenHost(t.Context(), netip.MustParseAddr("127.0.0.1"), 1); e == nil {
		t.Fatal("accepted non-tailnet address")
	}
}

func modeRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	return dir
}

func TestHostModeFreshAndLegacy(t *testing.T) {
	root := modeRoot(t)
	detect := func() (serverMode, error) { return modeHost, nil }
	if !serviceAccount() {
		if _, err := planInit(root, modeAuto, detect); err == nil {
			t.Fatal("privileged or shared user accepted")
		}
		return
	}
	for _, m := range []serverMode{modeHost, modeStandalone} {
		dir := modeRoot(t)
		calls := 0
		plan, err := planInit(dir, modeAuto, func() (serverMode, error) { calls++; return m, nil })
		if err != nil || plan.mode != m || !plan.first || calls != 1 {
			t.Fatal("fresh selection")
		}
		_, _, cfg := fakeHostIdentity(true)
		if m == modeStandalone {
			cfg.Host = nil
		}
		if e := plan.publish(t.Context(), cfg); e != nil {
			t.Fatal(e)
		}
		got, e := readServerSelection(dir)
		if e != nil || got.active != m || got.pending != "" {
			t.Fatal("selection not persisted")
		}
		if _, e = planInit(dir, modeAuto, detect); e == nil {
			t.Fatal("silently changed existing selection")
		}
		if _, e = planInit(dir, m, detect); e == nil {
			t.Fatal("overwrote profile")
		}
		other := modeHost
		if m == modeHost {
			other = modeStandalone
		}
		second, e := planInit(dir, other, func() (serverMode, error) { t.Fatal("unexpected autodetection"); return "", errHost })
		if e != nil || second.mode != other || second.first || plan.dir() == second.dir() {
			t.Fatal("profiles not isolated")
		}
		_, _, secondCfg := fakeHostIdentity(false)
		if other == modeStandalone {
			secondCfg.Host = nil
		}
		secondCfg.AgentID = "second"
		if e = second.publish(t.Context(), secondCfg); e != nil {
			t.Fatal(e)
		}
		current, e := activeAdminDir(dir, false)
		if e != nil || current != plan.dir() {
			t.Fatal("preparing a profile changed the active account")
		}
		if _, e := activeAdminDir(dir, true); (e == nil) != (m == modeStandalone) {
			t.Fatal("origin isolation failed")
		}
		if e = second.publish(t.Context(), secondCfg); e == nil {
			t.Fatal("replaced a profile")
		}
		for _, mode := range []serverMode{m, other, m} {
			if e = writeSelection(t.Context(), dir, modeSelection{active: mode}); e != nil {
				t.Fatal(e)
			}
			path, e := activeAdminDir(dir, false)
			if e != nil || path != mode.dir(dir) {
				t.Fatal("admin command routed to wrong profile")
			}
			c, e := loadConfig(path)
			if e != nil || (c.grant.AgentID == "second") != (mode == other) {
				t.Fatal("grant leakage")
			}
		}
		if e = os.Remove(filepath.Join(dir, modeFile)); e != nil {
			t.Fatal(e)
		}
		if _, e := readServerSelection(dir); e == nil {
			t.Fatal("missing selector after host pairing accepted")
		}
	}
	if _, err := planInit(root, modeAuto, func() (serverMode, error) { return "", errHost }); !errors.Is(err, errHost) {
		t.Fatal("detection failure triggered independent enrollment")
	}
	if err := os.Mkdir(filepath.Join(root, "tsnet"), 0700); err != nil {
		t.Fatal(err)
	}
	resume, err := planInit(root, modeAuto, detect)
	if err != nil || resume.mode != modeStandalone {
		t.Fatal("abandoned dedicated enrollment")
	}
	_, legacy := fixture()
	old := writeConfig(t, legacy, "")
	if dir, e := activeAdminDir(old, false); e != nil || dir != old {
		t.Fatal("legacy directory rejected")
	}
	if _, e := planInit(old, modeAuto, detect); e == nil {
		t.Fatal("adopted different host silently")
	}
	if e := serverModeCommand(t.Context(), old, []string{"switch", "host"}); !errors.Is(e, errModeProfile) {
		t.Fatal("unpaired switch accepted")
	}
}

func TestHostModeFileSafety(t *testing.T) {
	root := modeRoot(t)
	if !serviceAccount() {
		if e := writeSelection(t.Context(), root, modeSelection{active: modeHost}); e == nil {
			t.Fatal("wrote as privileged user")
		}
		return
	}
	for _, name := range []string{modeFile, ".server-mode.lock", "host", "config.json"} {
		dir := modeRoot(t)
		if err := os.Symlink(filepath.Join(root, "missing"), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		if err := serverModeCommand(t.Context(), dir, []string{"switch", "host"}); err == nil || errors.Is(err, errModeProfile) {
			t.Fatal("followed invalid link", name)
		}
	}
	path := filepath.Join(root, modeFile)
	if e := os.WriteFile(path, []byte("v1 host  \n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := readServerSelection(root); e == nil {
		t.Fatal("world-readable selection")
	}
	if e := os.Chmod(path, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Link(path, filepath.Join(root, "extra")); e != nil {
		t.Fatal(e)
	}
	if _, e := readServerSelection(root); e == nil {
		t.Fatal("hardlinked selector")
	}
}

func TestHostModeConcurrentSelection(t *testing.T) {
	if !serviceAccount() {
		if _, err := selectorLock(modeRoot(t), ".server-mode.lock"); err == nil {
			t.Fatal("privileged lock")
		}
		return
	}
	dir := modeRoot(t)
	pending := modeSelection{active: modeStandalone, pending: modeHost}
	if e := writeSelection(t.Context(), dir, pending); e != nil {
		t.Fatal(e)
	}
	unlock, e := selectorLock(dir, ".server-mode.lock")
	if e != nil {
		t.Fatal(e)
	}
	if e := serverModeCommand(t.Context(), dir, []string{"cancel"}); !errors.Is(e, errModeBusy) {
		t.Fatal("concurrent switch allowed")
	}
	if e = unlock(); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	var successes atomic.Int32
	for range 12 {
		wg.Go(func() {
			if e := serverModeCommand(t.Context(), dir, []string{"cancel"}); e == nil {
				successes.Add(1)
			}
			if s, e := readServerSelection(dir); e != nil || s.active != modeStandalone {
				t.Error("partial selector")
			}
		})
	}
	wg.Wait()
	if s, e := readServerSelection(dir); e != nil || s.pending != "" || successes.Load() != 1 {
		t.Fatal("cancel was not exclusive")
	}
}

type receiptExchange struct {
	finish func(string) (fieldPair, error)
	in     chan string
	bad    bool
}

func (r receiptExchange) Write(p []byte) (int, error) {
	lines := strings.Split(string(p), "\n")
	if len(lines) < 3 {
		return 0, errIdentity
	}
	pair, e := finishServicePair(lines[1], r.finish)
	if e != nil {
		return 0, e
	}
	receipt := serviceProof(pair, "client")
	if r.bad {
		receipt = "invalid"
	}
	r.in <- "TOP1OK." + receipt
	return len(p), nil
}

func TestHostPrivatePairing(t *testing.T) {
	if !serviceAccount() {
		if trustedServiceRoot(modeRoot(t)) {
			t.Fatal("privileged directory")
		}
		return
	}
	for _, scenario := range []string{"current", "legacy", "wrong-net", "changed-reader", "bad-receipt", "occupied", "host-lost"} {
		t.Run(scenario, func(t *testing.T) {
			root := modeRoot(t)
			plan, e := planInit(root, modeHost, nil)
			if e != nil {
				t.Fatal(e)
			}
			f, sys, _ := fakeHostIdentity(scenario == "legacy")
			src := liveNode{"reader", "tn", netip.MustParseAddrPort(remote).Addr()}
			if scenario == "wrong-net" {
				src.tailnet = "elsewhere"
			}
			if scenario == "changed-reader" {
				f.peer.Node.StableID = "other"
			}
			req, finish, e := servicePairing.start(src, "")
			if e != nil {
				t.Fatal(e)
			}
			in := make(chan string, 1)
			term := fieldConsole{in, receiptExchange{finish, in, scenario == "bad-receipt"}}
			e = plan.pairHost(t.Context(), term, req, src, sys, func(context.Context, hostSnapshot) error {
				if scenario == "occupied" {
					return errHostListen
				}
				if scenario == "host-lost" {
					f.idx++
				}
				return nil
			})
			success := scenario == "legacy" || scenario == "current"
			if (e == nil) != success {
				t.Fatalf("pairing mismatch: %v", e)
			}
			_, e = os.Lstat(filepath.Join(root, "tsnet"))
			if !os.IsNotExist(e) {
				t.Fatal("unexpected tsnet state")
			}
			cfg, e := profileConfig(root, modeHost)
			if (e == nil) != success {
				t.Fatal("published wrong profile")
			}
			if success {
				if cfg.host.RequirePairedNetwork != (scenario == "legacy") {
					t.Fatal("legacy handling not pinned")
				}
				data, err := os.ReadFile(filepath.Join(plan.dir(), "config.json"))
				if err != nil || !json.Valid(data) || strings.Contains(string(data), req) {
					t.Fatal("unexpected transcript persistence")
				}
			}
		})
	}
}
