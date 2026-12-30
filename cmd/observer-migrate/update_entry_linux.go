//go:build linux && amd64

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	up "github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
)

func upgradeBoot(ctx context.Context, m linuxHost) error {
	r, e := readUpdate()
	if e != nil {
		return e
	}
	if r.ID == "" || r.Finished() || r.Stage == up.Prepared {
		return nil
	}
	// The only unconfirmed starts are by the independent operator, with its
	// process lock held and the correct active directory already in position.
	lock, e := upgradeLock()
	if e == nil {
		return errors.Join(errState, closeFile(lock))
	}
	if !errors.Is(e, errBusy) {
		return e
	}
	got, e := fileHash(ctx, kitDir+"/"+up.Manifest, false)
	if e != nil {
		return errKit
	}
	h := updater{linuxHost: m, id: r.ID}
	switch r.Stage {
	case up.Starting:
		if got != r.Approval.To {
			return errKit
		}
		return h.forward(ctx, r)
	case up.Recovering:
		if got == r.Approval.From {
			return nil
		}
	}
	return errState
}

func reportUpdate(w io.Writer, r up.Record) error {
	if r.ID == "" {
		_, e := fmt.Fprintln(w, "No Linux Full update is active.")
		return e
	}
	if !r.Valid() {
		return up.ErrState
	}
	line := fmt.Sprintf("Update %s  phase=%s  source=%s  target=%s  recovery=%d/%d", r.ID, r.Stage, r.Approval.FromCore, r.Approval.Version, r.Retries, up.Attempts)
	if r.Stage == up.Waiting {
		line += "  confirm-before=" + time.Unix(r.Start.UTC, 0).Add(up.Window).UTC().Format(time.RFC3339)
	}
	if _, e := fmt.Fprintln(w, line); e != nil {
		return e
	}
	if r.Stage == up.Prepared {
		_, e := fmt.Fprintf(w, "Independent operator %s/%s/operator\nEnable and check %s%s.timer before starting the trial. No VPN switch yet.\n", updatesDir, r.ID, updateUnit, r.ID)
		return e
	}
	return nil
}

func fromKit(ctx context.Context, m linuxHost, self string, r up.Record, write bool, w io.Writer) error {
	source := filepath.Dir(filepath.Dir(self))
	if self != source+"/"+updateTool || !sameRunningFile(self) || source == kitDir || strings.HasPrefix(source, kitDir+"/") || source == updatesDir ||
		strings.HasPrefix(source, updatesDir+"/") || safeDir(source, true) != nil {
		return errHost
	}
	a, e := verifyUpgrade(source, time.Now())
	if e != nil || r.ID != "" && !r.CanReplace(a) {
		return up.ErrAuthorization
	}
	old, e := inventory(ctx, kitDir, a.From, a.FromCore, false)
	if e != nil {
		return e
	}
	installed, e := readFile(kitDir+"/BUILD.txt", false, configLimit)
	if e != nil || !a.Advances(installed) {
		return up.ErrAuthorization
	}
	next, e := inventory(ctx, source, a.To, a.ToCore, true)
	if e != nil || a.Matches(old, next) != nil || stagedRelease(source) != nil {
		return errKit
	}
	h := updater{linuxHost: m}
	b, e := h.observeLive(ctx, a.FromCore, a.From)
	if e != nil {
		return e
	}
	if !write {
		_, e := fmt.Fprintf(w, "Linux update preflight passed. Core %s to %s. Collector active=%t. No changes.\n", a.FromCore, a.ToCore, b.LiveAgent)
		return e
	}
	nextRun, e := h.prepare(ctx, source, a, b)
	if e != nil {
		return e
	}
	return reportUpdate(w, nextRun)
}

func runUpdate(ctx context.Context, m linuxHost, c command, w io.Writer) (err error) {
	self, e := os.Executable()
	if e != nil {
		return errHost
	}
	if c.action == "update-status" || c.action == "update-idle" {
		r, e := readUpdate()
		if e != nil {
			return e
		}
		if c.action == "update-status" {
			return reportUpdate(w, r)
		}
		if self != kitDir+"/"+updateTool || r.ID != "" && !r.Finished() {
			return errBusy
		}
		_, e = fmt.Fprintln(w, "idle")
		return e
	}
	if c.action == "update-check" {
		r, e := readUpdate()
		if e != nil {
			return e
		}
		return fromKit(ctx, m, self, r, false, w)
	}
	if c.action == "update-prepare" && missing(updatesDir) {
		// Verify the candidate and source before writing even an empty directory.
		if e := fromKit(ctx, m, self, up.Record{}, false, io.Discard); e != nil {
			return e
		}
		if safeDir("/opt", false) != nil || os.Mkdir(updatesDir, 0700) != nil || syncDir("/opt") != nil {
			return errPersistent
		}
	}
	lock, e := upgradeLock()
	if c.action == "update-watch" && errors.Is(e, errBusy) {
		return nil
	}
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, closeFile(lock)) }()
	if !missing(migrationDir) {
		migration, e := m.lock()
		if c.action == "update-watch" && errors.Is(e, errBusy) {
			return nil
		}
		if e != nil {
			return e
		}
		defer func() { err = errors.Join(err, closeFile(migration)) }()
	}
	r, e := readUpdate()
	if e != nil {
		return e
	}
	if c.action == "update-prepare" {
		return fromKit(ctx, m, self, r, true, w)
	}
	if r.ID == "" || r.ID != c.id {
		if c.action == "update-watch" {
			return nil
		}
		return up.ErrState
	}
	h := updater{linuxHost: m, id: c.id}
	if self != h.operator() || !sameRunningFile(self) {
		return errHost
	}
	switch c.action {
	case "update-begin":
		e = up.Begin(ctx, h, &r)
	case "update-confirm":
		e = up.Confirm(ctx, h, &r)
	case "update-rollback":
		e = up.Rollback(h, &r)
	case "update-watch":
		return up.Watch(ctx, h, &r)
	default:
		return up.ErrState
	}
	// Never present an unwritten result as confirmed after an I/O failure.
	final, re := readUpdate()
	if re != nil || final.ID != r.ID {
		return errors.Join(e, errJournal)
	}
	return errors.Join(e, reportUpdate(w, final))
}
