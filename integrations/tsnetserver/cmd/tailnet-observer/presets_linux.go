//go:build !observer_container

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"golang.org/x/sys/unix"
	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
)

const pathDirectory = ".tailnet-observer-paths"

func homeForPresets() (string, error) {
	if os.Getuid() != os.Geteuid() {
		return "", errAuth
	}
	// Avoid environment overrides, particularly a caller's HOME under sudo.
	u, e := user.LookupId(strconv.Itoa(os.Geteuid()))
	if e != nil || u.Uid != strconv.Itoa(os.Geteuid()) {
		return "", errCore
	}
	return u.HomeDir, nil
}

// Work solely relative to a locked, owned directory descriptor. Reading
// paths and the periodic UI snapshot never creates directories or files.
func withPresetStore(ctx context.Context, home string, book *fullpath.Book, write bool, use func([]byte) ([]byte, error)) (err error) {
	if book == nil || !filepath.IsAbs(home) || home == "/" || home != filepath.Clean(home) || ctx.Err() != nil {
		return errCore
	}
	name := book.StorageID() + ".json"
	base, e := unix.Openat2(unix.AT_FDCWD, home, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_CLOEXEC | unix.O_DIRECTORY, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if e != nil {
		return errCore
	}
	defer func() { err = errors.Join(err, unix.Close(base)) }()
	var meta unix.Stat_t
	if unix.Fstat(base, &meta) != nil || int(meta.Uid) != os.Geteuid() || meta.Mode&0022 != 0 {
		return errCore
	}
	if write {
		if e := unix.Mkdirat(base, pathDirectory, 0700); e != nil && !errors.Is(e, unix.EEXIST) {
			return errCore
		}
	}
	dir, e := unix.Openat(base, pathDirectory, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_DIRECTORY, 0)
	if !write && errors.Is(e, unix.ENOENT) {
		_, e = use(nil)
		return e
	}
	if e != nil {
		return errCore
	}
	defer func() { err = errors.Join(err, unix.Close(dir)) }()
	lock := unix.LOCK_SH
	if write {
		lock = unix.LOCK_EX
	}
	if unix.Fstat(dir, &meta) != nil || int(meta.Uid) != os.Geteuid() || meta.Mode&07777 != 0700 || unix.Flock(dir, lock|unix.LOCK_NB) != nil {
		return errCore
	}
	before, e := readPresetFile(dir, name)
	if e != nil || ctx.Err() != nil {
		return errCore
	}
	next, e := use(before)
	if e != nil {
		return e
	}
	if !write {
		return nil
	}
	if ctx.Err() != nil || len(next) == 0 || len(next) > fullpath.PresetLimit {
		return errCore
	}
	tmp := ".part-" + rand.Text()
	fd, e := unix.Openat(dir, tmp, unix.O_WRONLY|unix.O_CLOEXEC|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return errCore
	}
	defer func() {
		if tmp != "" {
			err = errors.Join(err, unix.Unlinkat(dir, tmp, 0))
		}
	}()
	out := os.NewFile(uintptr(fd), tmp)
	n, w := out.Write(next)
	syncErr := out.Sync()
	if out.Close() != nil || w != nil || n != len(next) || syncErr != nil {
		return errCore
	}
	actual, e := readPresetFile(dir, name)
	if e != nil || !bytes.Equal(before, actual) || ctx.Err() != nil || unix.Renameat(dir, tmp, dir, name) != nil {
		return errCore
	}
	tmp = ""
	check, e := readPresetFile(dir, name)
	if e != nil || !bytes.Equal(check, next) || unix.Fsync(dir) != nil {
		return errCore
	}
	return nil
}

func readPresetFile(dir int, name string) ([]byte, error) {
	var before, after unix.Stat_t
	err := unix.Fstatat(dir, name, &before, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	safe := func(s unix.Stat_t) bool {
		return s.Mode&unix.S_IFMT == unix.S_IFREG && s.Mode&07777 == 0600 && int(s.Uid) == os.Geteuid() && s.Nlink == 1 && s.Size > 0 && s.Size <= fullpath.PresetLimit
	}
	if err != nil || !safe(before) {
		return nil, errCore
	}
	fd, e := unix.Openat(dir, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if e != nil {
		return nil, errCore
	}
	f := os.NewFile(uintptr(fd), name)
	if unix.Fstat(fd, &after) != nil || !safe(after) || after.Ino != before.Ino || after.Dev != before.Dev {
		return nil, errors.Join(errCore, f.Close())
	}
	buf, e := io.ReadAll(io.LimitReader(f, fullpath.PresetLimit+1))
	if f.Close() != nil || e != nil || int64(len(buf)) != before.Size {
		return nil, errCore
	}
	return buf, nil
}

func listPresets(ctx context.Context, st *ipnstate.Status, stamp string) *fullpath.Presets {
	b, refs := linuxBook(st, stamp, time.Now())
	if b == nil {
		return nil
	}
	home, e := homeForPresets()
	if e != nil {
		return nil
	}
	var out *fullpath.Presets
	if withPresetStore(ctx, home, b, false, func(raw []byte) ([]byte, error) {
		v, err := b.List(raw, refs, time.Now())
		out = v
		return nil, err
	}) != nil {
		return nil
	}
	return out
}

func editPreset(ctx context.Context, lc *local.Client, st *ipnstate.Status, a action) error {
	home, e := homeForPresets()
	if e != nil || st == nil || st.Self == nil {
		return errCore
	}
	s, e := fullpath.Read(ctx, lc.DoLocalRequest, string(st.Self.ID))
	if e != nil {
		return errCore
	}
	current, e := lc.Status(ctx)
	if e != nil || !same(st, current) {
		return errCore
	}
	now := time.Now()
	_, first := pathMap(st, now)
	_, last := pathMap(current, now)
	if first == "" || first != last {
		return errCore
	}
	book, peer, err := presetCommand(a, current, s, now)
	if err != nil {
		return err
	}
	return withPresetStore(ctx, home, book, true, func(raw []byte) ([]byte, error) {
		if peer == "" {
			return book.Empty()
		}
		return book.Save(raw, s, peer, time.Now())
	})
}
