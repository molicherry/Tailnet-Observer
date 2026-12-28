package manager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

const stateDir = "/var/lib/observer-manager"

type localHistory struct {
	dir *os.File
	uid uint32
}

// ControlBackup has no path, socket, remote target or activation option.
func ControlBackup(ctx context.Context, args []string) (HistoryReceipt, error) {
	uid := unix.Geteuid()
	if uid == 0 || unix.Getuid() != uid {
		return HistoryReceipt{}, denied
	}
	return useHistory(ctx, stateDir, uint32(uid), args)
}

func useHistory(ctx context.Context, path string, uid uint32, args []string) (r HistoryReceipt, err error) {
	if err = ctx.Err(); err != nil {
		return r, err
	}
	dir, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return r, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	var st unix.Stat_t
	if unix.Fstat(int(dir.Fd()), &st) != nil || st.Uid != uid || st.Mode != unix.S_IFDIR|0700 {
		return r, denied
	}
	return runHistory(ctx, localHistory{dir, uid}, args)
}

func (h localHistory) check(fd int, st *unix.Stat_t) bool {
	return unix.Fstat(fd, st) == nil && st.Mode == unix.S_IFREG|0600 && st.Uid == h.uid &&
		st.Nlink == 1 && st.Size > 0 && st.Size <= d.MaxWire
}

func (h localHistory) read(ctx context.Context, name string) (b []byte, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	fd, err := unix.Openat(int(h.dir.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() { err = errors.Join(err, f.Close()) }()
	var before, after unix.Stat_t
	if !h.check(fd, &before) {
		return nil, denied
	}
	b, err = io.ReadAll(io.LimitReader(f, d.MaxWire+1))
	if err != nil || int64(len(b)) != before.Size || !h.check(fd, &after) ||
		before.Size != after.Size || before.Mtim != after.Mtim || before.Ctim != after.Ctim {
		clear(b)
		return nil, denied
	}
	return b, ctx.Err()
}

func (h localHistory) publish(ctx context.Context, name string, data []byte) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	if len(data) == 0 || len(data) > d.MaxWire {
		return denied
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := ".new-control-" + hex.EncodeToString(nonce[:])
	base := int(h.dir.Fd())
	fd, err := unix.Openat(base, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			err = errors.Join(err, unix.Unlinkat(base, tmp, 0))
		}
	}()
	f := os.NewFile(uintptr(fd), tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	var st unix.Stat_t
	if err == nil && (!h.check(fd, &st) || st.Size != int64(len(data))) {
		err = denied
	}
	if err = errors.Join(err, f.Close(), ctx.Err()); err != nil {
		return err
	}
	// Never fall back to replacing a name, even if the filesystem lacks
	// RENAME_NOREPLACE. No reader can see an unfinished archive.
	if err = unix.Renameat2(base, tmp, base, name, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	published = true
	return h.dir.Sync()
}
