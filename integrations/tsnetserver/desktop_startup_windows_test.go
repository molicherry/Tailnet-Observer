//go:build windows && observer_windows_full

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func startupFixture(t *testing.T, queue bool) (desktopStore, desktopChoice, liteCredential, windowsfull.MonitorStartup) {
	t.Helper()
	ctx := t.Context()
	s := desktopProfiles(filepath.Join(testutil.TempDir(t), "private"))
	src := liveNode{id: "second", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.4")}
	dst, err := parseJoin([]string{"100.64.0.1", "srv", "tn"})
	if err != nil || checkLiteDir(s.base, true) != nil {
		t.Fatal("store initialization")
	}
	dst.full = true
	choice, err := s.choice(ctx, desktopKey(dst, src), false)
	if err != nil || checkLiteDir(choice.root, true) != nil {
		t.Fatal("profile")
	}
	c, err := newWriter(dst, src)
	if err != nil || saveWriter(ctx, choice.root, c) != nil || s.remember(ctx, choice) != nil {
		t.Fatal("selection")
	}
	if queue {
		// A marker alone must not be treated as proof of current approval.
		if err := os.WriteFile(filepath.Join(choice.root, "pending.sqlite"), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opt := windowsfull.MonitorStartup{Mode: windowsfull.StartupEnable, Account: [32]byte{5, 1}}
	opt.Grant = startupGrant(opt.Account, choice, c)
	return s, choice, c, opt
}

func TestDesktopStartupProfileRequiresPriorDesktopUse(t *testing.T) {
	ctx := t.Context()
	s := desktopProfiles(filepath.Join(testutil.TempDir(t), "private"))
	if _, _, ok, err := s.startupProfile(ctx); ok || err != nil {
		t.Fatal("empty store")
	}
	if _, err := os.Stat(s.base); !os.IsNotExist(err) {
		t.Fatal("query created a directory")
	}
	s, choice, c, _ := startupFixture(t, false)
	if _, _, ok, err := s.startupProfile(ctx); ok || err != nil {
		t.Fatal("pending writer was offered")
	}
	if _, err := os.Stat(filepath.Join(choice.root, "pending.sqlite")); !os.IsNotExist(err) {
		t.Fatal("query created a queue")
	}
	s, choice, c, _ = startupFixture(t, true)
	if found, saved, ok, err := s.startupProfile(ctx); !ok || err != nil || found != choice || saved != c {
		t.Fatal("missing selected writer")
	}
	legacy := desktopProfiles(choice.root)
	if checkLiteDir(legacy.base, true) != nil {
		t.Fatal("desktop store")
	}
	if _, _, ok, err := legacy.startupProfile(ctx); ok || err != nil {
		t.Fatal("implicitly adopted command-line profile")
	}
	if err := os.WriteFile(filepath.Join(s.base, "current.sel"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.startupProfile(ctx); ok || !errors.Is(err, errDesktopStore) {
		t.Fatal("accepted damaged selection")
	}
}

func TestDesktopStartupPersistenceAndSeparation(t *testing.T) {
	ctx := t.Context()
	s, choice, c, opt := startupFixture(t, true)
	query := windowsfull.MonitorStartup{Mode: windowsfull.StartupQuery, Account: opt.Account}
	expect := func(store desktopStore, op windowsfull.MonitorStartup, grant [32]byte, want byte) {
		t.Helper()
		mode, err := store.startupSetting(ctx, op, grant)
		if err != nil || mode != want {
			t.Fatalf("preference %q, error %v", mode, err)
		}
	}
	expect(s, query, opt.Grant, windowsfull.StartupAsk)
	expect(s, opt, opt.Grant, windowsfull.StartupOn)
	reopened := desktopProfiles(s.legacy)
	expect(reopened, query, opt.Grant, windowsfull.StartupOn)
	for _, name := range []string{"account", "server", "slot", "writer"} {
		other, slot, cred := query, choice, c
		switch name {
		case "account":
			other.Account[0]++
		case "server":
			slot.key = strings.Repeat("a", 64)
		case "slot":
			slot.slot = strings.Repeat("b", 64)
		case "writer":
			cred.AgentID = "fc-" + strings.Repeat("1", 32)
		}
		newGrant := startupGrant(other.Account, slot, cred)
		if newGrant == opt.Grant {
			t.Fatal("reused grant", name)
		}
		expect(reopened, other, newGrant, windowsfull.StartupAsk)
		if _, err := s.startupSetting(ctx, opt, newGrant); !errors.Is(err, errTargetChanged) {
			t.Fatal("stale grant", name)
		}
	}
	stop := opt
	stop.Mode = windowsfull.StartupDisable
	expect(reopened, stop, stop.Grant, windowsfull.StartupOff)
	expect(desktopProfiles(s.legacy), query, opt.Grant, windowsfull.StartupOff)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.startupSetting(cancelled, opt, opt.Grant); err == nil {
		t.Fatal("write despite cancellation")
	}
	expect(reopened, query, opt.Grant, windowsfull.StartupOff)
	files, err := filepath.Glob(filepath.Join(s.base, "*.sel"))
	if err != nil || len(files) != 3 {
		t.Fatal("unexpected selector count")
	}
	preferences := 0
	for _, name := range files {
		if filepath.Base(name) == "current.sel" || filepath.Base(name) == choice.key+".sel" {
			continue
		}
		preferences++
		raw, err := os.ReadFile(name)
		if err != nil || len(raw) < 64 || bytes.Contains(raw, []byte(c.Token)) || bytes.Contains(raw, []byte(c.AgentID)) || bytes.Contains(raw, []byte(c.Namespace.ServerURL)) || bytes.Contains(raw, opt.Grant[:]) {
			t.Fatal("unprotected data")
		}
		if err := os.WriteFile(name, []byte("damaged"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if preferences != 1 {
		t.Fatal("missing preference file")
	}
	if _, err := s.startupSetting(ctx, query, opt.Grant); !errors.Is(err, errDesktopStore) {
		t.Fatal("unreadable preference accepted")
	}
	if _, err := s.startupSetting(ctx, opt, opt.Grant); !errors.Is(err, errDesktopStore) {
		t.Fatal("overwrote unreadable preference")
	}
	if selected, existing, ok, err := s.startupProfile(ctx); err != nil || !ok || selected != choice || existing != c {
		t.Fatal("profile damaged by preference")
	}
}

func TestDesktopStartupRequiresFreshAuthorization(t *testing.T) {
	lab := newCollectorTestServer(t)
	s, choice, c, opt := startupFixture(t, true)
	ctx := lab.ctx
	policy := withProof(lab.base, c)
	enable := opt
	disable := opt
	disable.Mode = windowsfull.StartupDisable
	opt.Mode = windowsfull.StartupResume
	write := func(o windowsfull.MonitorStartup) {
		t.Helper()
		if _, err := s.startupSetting(ctx, o, o.Grant); err != nil {
			t.Fatal(err)
		}
	}
	starts := 0
	events := []string{}
	stream := func(live context.Context) error {
		starts++
		lock, err := lockLite(choice.root)
		if err == nil {
			t.Fatal("writer lock released before stream", lock != nil)
		}
		return live.Err()
	}
	run := func() error {
		events = nil
		return s.resumeSelected(ctx, choice, c, opt, policy, func(msg string) { events = append(events, msg) }, stream)
	}
	if err := run(); !errors.Is(err, errTargetChanged) || lab.proof.Load() != 0 {
		t.Fatal("default contacted server")
	}
	write(enable)
	lab.offline.Store(true)
	if err := run(); err == nil || len(events) != 0 || lab.auth.Load() != 0 || starts != 0 {
		t.Fatal("offline capture or transmission")
	}
	lab.offline.Store(false)
	lab.lies.Store(true)
	if err := run(); err == nil || len(events) != 0 || lab.auth.Load() != 0 || starts != 0 {
		t.Fatal("bad proof")
	}
	lab.lies.Store(false)
	if state, err := requestCollector(ctx, policy, c); state != "pending" || err != nil {
		t.Fatal("request", err)
	}
	pending, cancel := context.WithCancel(ctx)
	defer cancel()
	err := s.resumeSelected(pending, choice, c, opt, policy, func(msg string) { events = append(events, msg); cancel() }, stream)
	if !errors.Is(err, context.Canceled) || strings.Join(events, ",") != "pending" || starts != 0 {
		t.Fatal("captured during pending approval")
	}
	if err := lab.cfg.Collectors.Decide(ctx, c.AgentID, "approve", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil || starts != 1 || strings.Join(events, ",") != "active" {
		t.Fatal("approved resume", err)
	}
	write(disable)
	before := lab.auth.Load()
	if err := run(); !errors.Is(err, errTargetChanged) || starts != 1 || lab.auth.Load() != before {
		t.Fatal("ignored explicit opt-out")
	}
	write(enable)
	// Change the preference after the challenge, before the server replies.
	verified := policy.VerifyTailnetPeer
	policy.VerifyTailnetPeer = func(check context.Context, ip netip.Addr, id string) error {
		if err := verified(check, ip, id); err != nil {
			return err
		}
		_, err := s.startupSetting(check, disable, disable.Grant)
		return err
	}
	if err := run(); !errors.Is(err, errTargetChanged) || len(events) != 0 || starts != 1 {
		t.Fatal("did not recheck preference", err)
	}
	policy.VerifyTailnetPeer = verified
	write(enable)
	if err := lab.cfg.Collectors.Decide(ctx, c.AgentID, "revoke", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := run(); !errors.Is(err, errDenied) || len(events) != 0 || starts != 1 {
		t.Fatal("revoked writer resumed", err)
	}
}

func TestDesktopStartupPipeReturnsWhileParentStaysOpen(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	input, parent, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := parent.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	}()
	h := windowsfull.MonitorHello{'T', 'O', 'F', '1', 9}
	target := windowsfull.MonitorTarget{Startup: windowsfull.MonitorStartup{Mode: windowsfull.StartupQuery, Account: [32]byte{3}}}
	b, err := windowsfull.MonitorRequest(h, target)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	var grant [32]byte
	grant[12] = 4
	done := make(chan error, 1)
	go func() {
		done <- monitorSession(ctx, input, &output, nil, func(live context.Context, hello windowsfull.MonitorHello, q windowsfull.MonitorTarget, notify func(string), samples chan<- lite.EchoSample) error {
			if hello != h || q != target || samples != nil {
				return errProfile
			}
			notify("startup/+" + hex.EncodeToString(grant[:]))
			return live.Err()
		})
	}()
	if n, err := parent.Write(b); n != len(b) || err != nil {
		t.Fatal("request")
	}
	select {
	case <-ctx.Done():
		t.Fatal("short worker waited for parent EOF")
	case err := <-done:
		if err != nil || !bytes.Equal(output.Bytes(), append([]byte{windowsfull.StartupOn}, grant[:]...)) {
			t.Fatal("missing dedicated reply", err)
		}
	}
	for _, raw := range []string{"startup/+bad", "startup/X" + strings.Repeat("a", 64), "startup/-" + strings.Repeat("x", 64), "startup/?" + strings.Repeat("a", 66)} {
		if !bytes.Equal(monitorFrame(raw), []byte{windowsfull.MonitorUnavailable}) {
			t.Fatal("unexpected reply")
		}
	}
}
