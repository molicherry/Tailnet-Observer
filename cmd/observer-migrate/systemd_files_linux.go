//go:build linux && amd64

package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func originalFiles(ctx context.Context) (snapshot, error) {
	var b snapshot
	if safeDir(oldDir, true) != nil {
		return b, errFile
	}
	var err error
	b.state, err = readFile(oldState, true, stateLimit)
	if err != nil || !fileStore(b.state) {
		b.clear()
		return snapshot{}, errFormat
	}
	b.defaults, err = readFile(defaults, false, configLimit)
	if err == nil {
		b.port, err = defaultPort(b.defaults)
	}
	if err == nil {
		b.unit, err = readFile(vendorUnit, false, configLimit)
	}
	binary, binErr := fileHash(ctx, oldBinary, true)
	if err != nil || binErr != nil || !stockUnit(b.unit) {
		b.clear()
		return snapshot{}, errCustom
	}
	b.installation = hash([]byte(binary + hash(b.defaults) + hash(b.unit)))
	return b, nil
}

func (b snapshot) persist(ctx context.Context, dir string) error {
	if os.Mkdir(dir, 0700) != nil || safeDir(dir, true) != nil {
		return errBackup
	}
	for _, item := range []struct {
		name string
		data []byte
	}{
		{"tailscaled.state", b.state}, {"defaults", b.defaults}, {original, b.unit},
	} {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(dir, item.name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|unix.O_NOFOLLOW, 0600)
		if err != nil || writeSync(f, item.data) != nil {
			return errBackup
		}
		got, err := readFile(path, true, stateLimit)
		ok := err == nil && bytes.Equal(got, item.data)
		clear(got)
		if !ok {
			return errBackup
		}
	}
	if syncDir(dir) != nil || syncDir(filepath.Dir(dir)) != nil {
		return errBackup
	}
	return nil
}

func (j journal) backup(ctx context.Context, t transaction, stopped bool) (string, error) {
	if !runID.MatchString(t.ID) || safeDir(j.dir, true) != nil {
		return "", errBackup
	}
	dir := filepath.Join(j.dir, t.ID)
	label := "before"
	if stopped {
		label = "stopped"
	} else if os.Mkdir(dir, 0700) != nil || syncDir(j.dir) != nil {
		return "", errBackup
	}
	if safeDir(dir, true) != nil {
		return "", errBackup
	}
	b, err := originalFiles(ctx)
	if err != nil {
		return "", err
	}
	defer b.clear()
	if b.installation != t.Original.Installation {
		return "", errChanged
	}
	if err = b.persist(ctx, filepath.Join(dir, label)); err != nil {
		return "", err
	}
	again, err := originalFiles(ctx)
	if err != nil {
		return "", err
	}
	defer again.clear()
	if b.sum() != again.sum() || b.installation != again.installation {
		return "", errBackup
	}
	return b.sum(), nil
}

func (j journal) verifyBackups(ctx context.Context, t transaction) error {
	if !t.valid() || safeDir(j.dir, true) != nil {
		return errBackup
	}
	for _, backup := range []struct{ name, sum string }{{"before", t.Before}, {"stopped", t.Stopped}} {
		dir := filepath.Join(j.dir, t.ID, backup.name)
		if safeDir(dir, true) != nil || safeDir(filepath.Dir(dir), true) != nil {
			return errBackup
		}
		var sums string
		for _, file := range []string{"tailscaled.state", "defaults", original} {
			if err := ctx.Err(); err != nil {
				return err
			}
			b, err := readFile(filepath.Join(dir, file), true, stateLimit)
			if err != nil {
				return errBackup
			}
			sums += hash(b)
			clear(b)
		}
		if hash([]byte(sums)) != backup.sum {
			return errBackup
		}
	}
	return nil
}

func checkKit(ctx context.Context) error {
	raw, err := readFile(kitDir+"/SHA256SUMS", false, configLimit)
	if err != nil {
		return errKit
	}
	expected := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		sum, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "  ")
		if !ok || !digest.MatchString(sum) || !fs.ValidPath(name) || expected[name] != "" {
			return errKit
		}
		expected[name] = sum
	}
	for _, name := range []string{"bin/observer-migrate", "bin/tailscale", "bin/tailscaled", "bin/observer-agent-full", "bin/tailnet-observer", "preflight.sh",
		"systemd/" + agent, "systemd/" + core, "systemd/" + guard, "systemd/" + timer} {
		unit, systemd := strings.CutPrefix(name, "systemd/")
		sum, err := fileHash(ctx, kitDir+"/"+name, !systemd)
		if err != nil || sum != expected[name] {
			return errKit
		}
		if systemd {
			got, err := fileHash(ctx, unitsDir+unit, false)
			if err != nil || got != sum {
				return errKit
			}
		}
	}
	return nil
}
