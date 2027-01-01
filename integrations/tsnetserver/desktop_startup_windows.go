//go:build windows && observer_windows_full

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/client/local"
)

// A local choice is scoped to a specific, already-selected writer. Neither
// the service PID nor timestamps belong to this durable scope. A renewed
// registration, even for the same destination, gets a different grant.
func startupGrant(account [32]byte, choice desktopChoice, c liteCredential) [32]byte {
	return sha256.Sum256([]byte("desktop-startup-v1\x00" + string(account[:]) + "\x00" + choice.key + "\x00" + choice.slot + "\x00" + c.AgentID))
}

func (s desktopStore) startupSetting(ctx context.Context, opt windowsfull.MonitorStartup, grant [32]byte) (byte, error) {
	if !opt.Valid() || grant == [32]byte{} || (opt.Mode != windowsfull.StartupQuery && opt.Grant != grant) {
		return 0, errTargetChanged
	}
	// Reuse the atomic, current-user DPAPI selector format. Domain separation
	// keeps preference names distinct from receiver selectors in the same dir.
	key := func(label string) string {
		h := sha256.Sum256([]byte("desktop-startup-v1/" + label + "\x00" + string(grant[:])))
		return hex.EncodeToString(h[:])
	}
	name, on, off := key("choice"), key("on"), key("off")
	value, err := s.selector(ctx, name)
	if err != nil || value != "" && value != on && value != off {
		return 0, errDesktopStore
	}
	if opt.Mode == windowsfull.StartupEnable || opt.Mode == windowsfull.StartupDisable {
		want := off
		if opt.Mode == windowsfull.StartupEnable {
			want = on
		}
		if s.selectName(ctx, name, want) != nil {
			return 0, errDesktopStore
		}
		value, err = s.selector(ctx, name)
		if err != nil || value != want {
			return 0, errDesktopStore
		}
	}
	switch value {
	case on:
		return windowsfull.StartupOn, nil
	case off:
		return windowsfull.StartupOff, nil
	default:
		return windowsfull.StartupAsk, nil
	}
}

// A query must not create directories or implicitly adopt the command-line
// writer. A queue is evidence of prior use only, never of current approval.
func (s desktopStore) startupProfile(ctx context.Context) (desktopChoice, liteCredential, bool, error) {
	var none desktopChoice
	var empty liteCredential
	if _, err := os.Lstat(s.base); errors.Is(err, os.ErrNotExist) {
		return none, empty, false, nil
	}
	if checkLiteDir(s.base, false) != nil {
		return none, empty, false, errDesktopStore
	}
	choice, err := s.current(ctx)
	if err != nil {
		return none, empty, false, errDesktopStore
	}
	if choice.key == "" {
		return none, empty, false, nil
	}
	saved, err := monitorProfile(ctx, choice.root)
	if err != nil || choice.key != credentialKey(saved) {
		return none, empty, false, errDesktopStore
	}
	info, err := os.Lstat(filepath.Join(choice.root, "pending.sqlite"))
	if errors.Is(err, os.ErrNotExist) {
		return none, empty, false, nil
	}
	if err != nil || !info.Mode().IsRegular() || ctx.Err() != nil {
		return none, empty, false, errDesktopStore
	}
	return choice, saved, true, nil
}

// This short-lived worker can query or change only a local preference. The
// live writer may hold its queue lock. It is never started or stopped here.
func desktopPreference(ctx context.Context, s desktopStore, instance windowsfull.Installation, hello windowsfull.MonitorHello, opt windowsfull.MonitorStartup, notify func(string)) error {
	if !opt.Valid() || opt.Mode == windowsfull.StartupResume {
		return errProfile
	}
	choice, c, exists, err := s.startupProfile(ctx)
	if err != nil {
		return err
	}
	binding, ok := instance.MonitorBinding(c.Namespace.LocalNodeID)
	if !exists || !ok || binding != hello {
		if opt.Mode != windowsfull.StartupQuery {
			return errTargetChanged
		}
		notify("no-profile")
		return nil
	}
	grant := startupGrant(opt.Account, choice, c)
	setting, err := s.startupSetting(ctx, opt, grant)
	if err != nil {
		return err
	}
	notify("startup/" + string(setting) + hex.EncodeToString(grant[:]))
	return nil
}

// The desktop lock is already held. Recheck the selected grant under the
// same writer lock used by the CLI. No offline resume before a fresh public
// decision and no focus, enrollment, key generation or fallback address.
func resumeDesktop(ctx context.Context, s desktopStore, lc *local.Client, selected desktopChoice, c liteCredential, opt windowsfull.MonitorStartup, notify func(string)) error {
	policy, err := collectorPolicy(ctx, lc, c)
	if err != nil {
		return err
	}
	return s.resumeSelected(ctx, selected, c, opt, policy, notify, func(live context.Context) error {
		return streamWriter(live, selected.root, lc, c, policy, proofTailnet(c.Namespace.TailnetID), "", false, notify, echoTarget{})
	})
}

func (s desktopStore) resumeSelected(ctx context.Context, selected desktopChoice, c liteCredential, opt windowsfull.MonitorStartup, policy sdk.DialPolicyConfig, notify func(string), stream func(context.Context) error) (err error) {
	if !opt.Valid() || opt.Mode != windowsfull.StartupResume || selected.key == "" {
		return errTargetChanged
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	lock, err := lockLite(selected.root)
	if err != nil {
		return errDesktopLock
	}
	defer func() {
		if e := lock.Close(); e != nil {
			err = errors.Join(err, errDesktopStore)
		}
	}()
	verify := func() error {
		check, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		choice, saved, exists, err := s.startupProfile(check)
		if err != nil {
			return err
		}
		if !exists || choice != selected || saved != c {
			return errTargetChanged
		}
		setting, err := s.startupSetting(check, opt, startupGrant(opt.Account, choice, saved))
		if err != nil {
			return err
		}
		if setting != windowsfull.StartupOn {
			return errTargetChanged
		}
		return check.Err()
	}
	if err := verify(); err != nil {
		return err
	}
	// A previous queue is not permission to start capturing while offline.
	if err := awaitWriter(ctx, policy, c, false, func(event string) {
		if event != "active" {
			notify(event)
		}
	}); err != nil {
		return err
	}
	if err := verify(); err != nil {
		return err
	}
	notify("active")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return stream(ctx)
}
