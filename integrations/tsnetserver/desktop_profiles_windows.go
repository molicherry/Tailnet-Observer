//go:build windows && observer_windows_full

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"golang.org/x/sys/windows"
)

// Each desktop destination has its own writer and outbox. An optional
// replacement generation is created only after an explicit new application.
// Private local selectors contain fixed-length opaque names, never paths.
type desktopStore struct {
	legacy string
	base   string
}

func desktopProfiles(root string) desktopStore {
	return desktopStore{legacy: root, base: root + "-Desktop"}
}

func desktopKey(t joinTarget, src liveNode) string {
	h := sha256.Sum256([]byte(t.ns.ServerURL + "\x00" + t.ip.String() + "\x00" + t.ns.ServerNodeID + "\x00" +
		t.ns.TailnetID + "\x00" + src.id + "\x00" + src.ip.String()))
	return hex.EncodeToString(h[:])
}

func credentialKey(c liteCredential) string {
	return desktopKey(joinTarget{ns: c.Namespace, ip: c.ServerIP, full: true},
		liveNode{id: c.Namespace.LocalNodeID, tailnet: c.Namespace.TailnetID, ip: c.LocalIP})
}

func (s desktopStore) selector(ctx context.Context, name string) (string, error) {
	if name != "current" && !fieldHostSHA.MatchString(name) {
		return "", errProfile
	}
	p := filepath.Join(s.base, name+".sel")
	if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
		return "", ctx.Err()
	}
	sealed, err := readPrivate(ctx, p)
	if err != nil {
		return "", errProfile
	}
	defer clear(sealed)
	data, err := dpapi(sealed, s.base, "desktop-selection-"+name, false)
	if err != nil || !fieldHostSHA.Match(data) {
		return "", errProfile
	}
	defer clear(data)
	return string(data), ctx.Err()
}

// Only the current account can access base. Commit one encrypted selector
// atomically; profile files and outboxes are never replaced.
func (s desktopStore) selectName(ctx context.Context, name, value string) (err error) {
	if !fieldHostSHA.MatchString(value) {
		return errProfile
	}
	old, err := s.selector(ctx, name)
	if err != nil || old == value {
		return err
	}
	data, err := dpapi([]byte(value), s.base, "desktop-selection-"+name, true)
	if err != nil {
		return errProfile
	}
	defer clear(data)
	dst := filepath.Join(s.base, name+".sel")
	if old == "" {
		return publishPrivate(ctx, dst, data)
	}
	tmp := filepath.Join(s.base, ".choice-"+rand.Text())
	if err := publishPrivate(ctx, tmp, data); err != nil {
		return err
	}
	moved := false
	defer func() {
		if !moved {
			err = errors.Join(err, os.Remove(tmp))
		}
	}()
	from, e1 := windows.UTF16PtrFromString(tmp)
	to, e2 := windows.UTF16PtrFromString(dst)
	if e1 != nil || e2 != nil || ctx.Err() != nil || checkWriterFile(dst) != nil ||
		windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH) != nil {
		return errProfile
	}
	moved = true
	return nil
}

type desktopChoice struct {
	key, slot, root string
}

// A CLI attempt can leave an empty directory or just the Windows lock.
// Discovery, enrollment and pending-request recovery must agree about it.
func (s desktopStore) legacyWriter(ctx context.Context) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if _, err := os.Lstat(s.legacy); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil || checkLiteDir(s.legacy, false) != nil {
		return false, errProfile
	}
	return writerDirectory(s.legacy)
}

func (s desktopStore) choice(ctx context.Context, key string, renew bool) (desktopChoice, error) {
	var none desktopChoice
	if !fieldHostSHA.MatchString(key) || ctx.Err() != nil {
		return none, errProfile
	}
	slot, err := s.selector(ctx, key)
	if err != nil {
		return none, err
	}
	if renew {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			return none, errProfile
		}
		slot = hex.EncodeToString(b[:])
	} else if slot == "" {
		// An existing command-line grant is eligible only for its exact
		// destination AND local identity. Never create a CLI profile here.
		if exists, err := s.legacyWriter(ctx); err != nil {
			return none, err
		} else if exists {
			c, err := loadWriter(ctx, s.legacy)
			if err != nil || !ingest.FullCollector(c.AgentID) {
				return none, errProfile
			}
			if credentialKey(c) == key {
				return desktopChoice{key: key, root: s.legacy}, nil
			}
		}
		slot = key
	}
	return desktopChoice{key: key, slot: slot, root: filepath.Join(s.base, "profile-"+slot)}, nil
}

func (s desktopStore) remember(ctx context.Context, c desktopChoice) error {
	if c.slot != "" {
		if err := s.selectName(ctx, c.key, c.slot); err != nil {
			return err
		}
	}
	return s.selectName(ctx, "current", c.key)
}

// Keep an initial application resumable. On a change, a pending application
// may remember its own slot, never replace the existing destination or its
// current generation. The desktop holds the store lock throughout the poll.
func (s desktopStore) stageApplication(ctx context.Context, c desktopChoice) error {
	current, err := s.current(ctx)
	if err != nil {
		return err
	}
	if current.key == "" {
		if exists, err := s.legacyWriter(ctx); err != nil {
			return err
		} else if !exists {
			return s.remember(ctx, c)
		}
		saved, err := monitorProfile(ctx, current.root)
		if err != nil {
			return err
		}
		current.key = credentialKey(saved)
	}
	if c.key != current.key && c.slot != "" {
		if old, err := s.selector(ctx, c.key); err != nil || old != "" {
			return err
		}
		return s.selectName(ctx, c.key, c.slot)
	}
	return ctx.Err()
}

// An invalid selection must never silently fall back to the legacy profile.
func (s desktopStore) current(ctx context.Context) (desktopChoice, error) {
	key, err := s.selector(ctx, "current")
	if err != nil {
		return desktopChoice{}, err
	}
	if key == "" {
		return desktopChoice{root: s.legacy}, nil
	}
	return s.choice(ctx, key, false)
}
