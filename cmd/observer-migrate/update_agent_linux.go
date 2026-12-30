//go:build linux && amd64

package main

import (
	"context"
	"os"
	"path/filepath"

	up "github.com/molicherry/Tailnet-Observer/internal/linuxupdate"
	"golang.org/x/sys/unix"
)

// The adjacent file is not a loadable unit or a drop-in. It is the other
// half of the exchange, including when the original kit is restored.
type agentUnits struct {
	active, retained string
}

func unitFiles(dir, id string) (agentUnits, error) {
	if !runID.MatchString(id) || safeDir(dir, false) != nil {
		return agentUnits{}, errFile
	}
	return agentUnits{filepath.Join(dir, agent), filepath.Join(dir, ".observer-full-update-"+id+".agent")}, nil
}

func unitDigest(path string) (string, error) {
	st, e := os.Lstat(path)
	if e != nil || !trusted(st, false) || !st.Mode().IsRegular() || st.Mode().Perm() != 0644 {
		return "", errFile
	}
	b, e := readFile(path, false, 8192)
	if e != nil {
		return "", errFile
	}
	return up.SHA(b), nil
}

func (u agentUnits) pair() (string, string, error) {
	a, e := unitDigest(u.active)
	b, other := unitDigest(u.retained)
	if e != nil || other != nil {
		return "", "", errFile
	}
	return a, b, nil
}

func (u agentUnits) stage(ctx context.Context, from string) error {
	current, e := unitDigest(u.active)
	fresh, other := unitDigest(from)
	if e != nil || other != nil || current != up.LegacyAgentUnit || fresh != up.CurrentAgentUnit {
		return errKit
	}
	if cloneFile(ctx, from, u.retained, 0644) != nil || syncDir(filepath.Dir(u.active)) != nil {
		return errFile
	}
	a, b, e := u.pair()
	if e != nil || a != current || b != fresh {
		return errKit
	}
	return nil
}

// Never reload an unverified unit or exchange a second time after an
// interrupted forward move. Recovery inspects both names, not only the kit.
func (u agentUnits) apply(ctx context.Context, r up.Record, swapped bool, s services) error {
	before, after, e := u.pair()
	if e != nil {
		return e
	}
	step, e := r.AgentPlan(swapped, before, after)
	if e != nil || ctx.Err() != nil {
		return errChanged
	}
	switch step {
	case up.KeepAgentUnit:
		return nil
	case up.SwapAgentUnit:
		if unix.Renameat2(unix.AT_FDCWD, u.active, unix.AT_FDCWD, u.retained, unix.RENAME_EXCHANGE) != nil ||
			syncDir(filepath.Dir(u.active)) != nil {
			return errFile
		}
		before, after = after, before
	case up.ReloadAgentUnit:
		// Both files were restored by a previous recovery attempt.
	default:
		return errChanged
	}
	a, b, e := u.pair()
	if e != nil || a != before || b != after {
		return errChanged
	}
	if _, e := s.run(ctx, "daemon-reload"); e != nil {
		return errManager
	}
	a, b, e = u.pair()
	if e != nil || a != before || b != after {
		return errChanged
	}
	return nil
}

func (h updater) agentFiles(ctx context.Context, r up.Record, swapped bool) error {
	if !r.Approval.UpdatesAgentUnit() {
		return nil
	}
	if r.ID != h.id {
		return up.ErrState
	}
	u, e := unitFiles(filepath.Clean(unitsDir), r.ID)
	if e != nil {
		return e
	}
	return u.apply(ctx, r, swapped, h.services)
}
