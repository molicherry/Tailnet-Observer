package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const modeFile = "server-mode"

var errModeBusy = errors.New("server mode is busy, finish the current operation and retry")

func trustedServiceRoot(root string) bool {
	real, err := filepath.EvalSymlinks(root)
	var st unix.Stat_t
	return serviceAccount() && localRoot(root) && err == nil && real == root && unix.Lstat(root, &st) == nil &&
		st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Mode&07777 == 0700 && st.Uid == uint32(os.Geteuid())
}

func modeFD(root, name string, flags int) (*os.File, error) {
	if !trustedServiceRoot(root) {
		return nil, errProfile
	}
	f, err := os.OpenFile(filepath.Join(root, name), flags|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, os.ErrNotExist
		}
		return nil, errMode
	}
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 || st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) {
		return nil, errors.Join(errMode, f.Close())
	}
	return f, nil
}

// Keep the lifetime lock on the legacy root. Separate short-lived locks allow
// pairing the other identity without taking the running listener offline.
func selectorLock(root, name string) (func() error, error) {
	f, err := modeFD(root, name, os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, err
	}
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return nil, errors.Join(errModeBusy, f.Close())
	}
	return func() error {
		if f == nil {
			return nil
		}
		err := f.Close()
		f = nil
		if err != nil {
			return errModeBusy
		}
		return nil
	}, nil
}

func hasProfile(root string, m serverMode) (bool, error) {
	dir := m.dir(root)
	if m == modeHost {
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			return false, nil
		}
	}
	if !trustedServiceRoot(dir) {
		return false, errProfile
	}
	f, err := modeFD(dir, "config.json", os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if f.Close() != nil {
		return false, errProfile
	}
	return true, nil
}

func readServerSelection(root string) (modeSelection, error) {
	f, err := modeFD(root, modeFile, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		// Only the old standalone format may omit a selector. A lost selector
		// must not silently choose another identity after a host enrollment.
		host, e := hasProfile(root, modeHost)
		if e != nil || host {
			return modeSelection{}, errMode
		}
		return modeSelection{active: modeStandalone}, nil
	}
	if err != nil {
		return modeSelection{}, err
	}
	b, readErr := io.ReadAll(io.LimitReader(f, 128))
	if f.Close() != nil || readErr != nil {
		return modeSelection{}, errMode
	}
	return decodeSelection(string(b))
}

func syncModeDir(root string) error {
	f, err := os.Open(root)
	if err != nil {
		return errMode
	}
	syncErr := f.Sync()
	if f.Close() != nil || syncErr != nil {
		return errMode
	}
	return nil
}

// The selector contains fixed mode names only. Never replace a profile.
func writeSelection(ctx context.Context, root string, s modeSelection) (err error) {
	if !s.valid() || !trustedServiceRoot(root) {
		return errMode
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.CreateTemp(root, ".mode-")
	if err != nil {
		return errMode
	}
	moved := false
	defer func() {
		if !moved && os.Remove(f.Name()) != nil {
			err = errors.Join(err, errMode)
		}
	}()
	_, writeErr := io.WriteString(f, s.encode())
	syncErr := f.Sync()
	if f.Close() != nil || writeErr != nil || syncErr != nil {
		return errMode
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if os.Rename(f.Name(), filepath.Join(root, modeFile)) != nil {
		return errMode
	}
	moved = true
	return syncModeDir(root)
}

func profileConfig(root string, m serverMode) (*listenerConfig, error) {
	if !m.explicit() {
		return nil, errMode
	}
	present, err := hasProfile(root, m)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, errModeProfile
	}
	cfg, err := loadConfig(m.dir(root))
	if err != nil || (cfg.host != nil) != (m == modeHost) {
		return nil, errConfig
	}
	return cfg, nil
}

func activeAdminDir(root string, origin bool) (string, error) {
	s, err := readServerSelection(root)
	if err != nil {
		return "", err
	}
	if origin && s.active == modeHost {
		return "", errHostOrigins
	}
	if _, err := profileConfig(root, s.active); err != nil {
		return "", err
	}
	return s.active.dir(root), nil
}

func serverModeCommand(ctx context.Context, root string, args []string) (err error) {
	if !trustedServiceRoot(root) {
		return errProfile
	}
	if len(args) == 1 && args[0] == "status" {
		s, err := readServerSelection(root)
		if err != nil {
			return err
		}
		state := func(m serverMode) string {
			_, e := profileConfig(root, m)
			if errors.Is(e, errModeProfile) {
				return "not-paired"
			}
			if e != nil {
				return "invalid"
			}
			return "configured"
		}
		_, err = fmt.Println(s.status(state(modeHost), state(modeStandalone)))
		return err
	}
	if len(args) == 1 && args[0] == "check" || len(args) == 2 && args[0] == "check" && args[1] == "--ipv6" {
		return checkHostStatus(ctx, len(args) == 2)
	}
	cancel := len(args) == 1 && args[0] == "cancel"
	if !cancel && (len(args) != 2 || args[0] != "switch" || !serverMode(args[1]).explicit()) {
		return errors.New("usage: server-mode ABSOLUTE_DIR status | check [--ipv6] | switch host|standalone | cancel")
	}
	unlock, err := selectorLock(root, ".server-mode.lock")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	current, err := readServerSelection(root)
	if err != nil {
		return err
	}
	if cancel {
		if current.pending == "" {
			return errors.New("no pending mode switch")
		}
		if err := writeSelection(ctx, root, modeSelection{active: current.active}); err != nil {
			return err
		}
		fmt.Println("Pending switch cancelled. The selected profile is unchanged.")
		return nil
	}
	next, err := current.request(serverMode(args[1]))
	if err != nil {
		return errors.New("mode already selected or another switch pending, check server-mode DIR status")
	}
	if _, err := profileConfig(root, current.active); err != nil {
		return err
	}
	cfg, err := profileConfig(root, next.pending)
	if err != nil {
		return err
	}
	if next.pending == modeHost {
		guard, err := configuredHost(ctx, cfg)
		if err != nil {
			return err
		}
		if err := guard.check(ctx, true); err != nil {
			return err
		}
		if err := probeHostBind(ctx, hostSnapshot{ip: guard.v.serverIP, index: guard.index}); err != nil {
			return err
		}
	} else if _, err := existingServer(filepath.Join(root, "tsnet"), cfg.grant.Namespace.ServerNodeID); err != nil {
		return err
	}
	if err := writeSelection(ctx, root, next); err != nil {
		return err
	}
	fmt.Printf("Switch to %s staged for next restart. Verify server-mode status after restarting Observer. Use this profile's own clients and dashboard.\n", next.pending)
	return nil
}

func runSelectedServer(ctx context.Context, root string, origins bool) (err error) {
	return serveSelected(ctx, root, origins, openPrivateEndpoint)
}

func serveSelected(ctx context.Context, root string, origins bool, open endpointOpener) (err error) {
	if !trustedServiceRoot(root) {
		return errProfile
	}
	lock, err := lockService(root)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	unlock, err := selectorLock(root, ".server-mode.lock")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	s, err := readServerSelection(root)
	if err != nil {
		return err
	}
	return startSelected(ctx, s, func(next modeSelection) error { return writeSelection(ctx, root, next) }, unlock,
		func(m serverMode, ready func() error) (err error) {
			if m == modeHost {
				if origins {
					return errHostOrigins
				}
				hostLock, err := lockService(m.dir(root))
				if err != nil {
					return err
				}
				defer func() { err = errors.Join(err, hostLock.Close()) }()
			}
			cfg, err := profileConfig(root, m)
			if err != nil {
				return err
			}
			return serveProfile(ctx, m.dir(root), cfg, origins, ready, open)
		}, func(m serverMode) {
			fmt.Fprintf(os.Stderr, "Startup check for %s failed. Restoring previous selection.\n", m)
		})
}
