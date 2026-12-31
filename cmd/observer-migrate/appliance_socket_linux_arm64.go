package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// A killed Unix listener can leave its pathname behind. Remember the
// actual socket only while the pinned daemon is answering at that address.
func bbSocketStamp(path, run, inv string) ([]byte, error) {
	if !runID.MatchString(run) || !runID.MatchString(inv) || safeDir(filepath.Dir(path), false) != nil {
		return nil, errConflict
	}
	var st unix.Stat_t
	if unix.Lstat(path, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != 0 || st.Gid != 0 || st.Nlink != 1 {
		return nil, errConflict
	}
	return []byte(fmt.Sprintf("%s %s %d %d %d %d\n", run, inv, st.Dev, st.Ino, st.Ctim.Sec, st.Ctim.Nsec)), nil
}

func bbPinSocket(ctx context.Context, t transaction, p bbProcess) error {
	const mark = bbRuntime + "/socket"
	b, e := bbSocketStamp(socketPath, t.ID, p.instance)
	if e != nil || p.verify() != nil {
		return errConflict
	}
	if !bbMissing(mark) {
		prior, err := readFile(mark, true, 256)
		if err != nil {
			return errConflict
		}
		if bytes.Equal(prior, b) {
			return nil
		}
	}
	conn, e := daemonSocket(ctx, p.pid)
	if e != nil {
		return errLocal
	}
	if conn.Close() != nil {
		return errLocal
	}
	again, e := bbSocketStamp(socketPath, t.ID, p.instance)
	if e != nil || !bytes.Equal(b, again) || p.verify() != nil {
		return errConflict
	}
	return bbAtomicWrite(mark, b)
}

// Do not remove an unknown file or a live listener. A verified stale socket
// moves into private /run storage without replacing any other entry.
func bbQuarantine(ctx context.Context, path, runtimeDir, run, inv string) error {
	if safeDir(runtimeDir, true) != nil {
		return errConflict
	}
	known, e := readFile(filepath.Join(runtimeDir, "socket"), true, 256)
	if e != nil {
		return errConflict
	}
	match := func() bool {
		got, err := bbSocketStamp(path, run, inv)
		return err == nil && bytes.Equal(got, known)
	}
	if !match() {
		return errConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err == nil {
		return errors.Join(errConflict, c.Close())
	}
	if !errors.Is(err, unix.ECONNREFUSED) || !match() || ctx.Err() != nil {
		return errConflict
	}
	dst := filepath.Join(runtimeDir, "stale-"+inv)
	if unix.Renameat2(unix.AT_FDCWD, path, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE) != nil || !bbMissing(path) {
		return errConflict
	}
	return nil
}

func bbReleaseFor(ctx context.Context, t transaction, inv string) error {
	if !bbMissing(socketPath) {
		p, e := bbFind(ctx, bbOriginalSpec(), bbCoreSpec(t))
		if e != nil || p.pid != 0 || !bbMissing("/sys/class/net/tailscale0") {
			return errConflict
		}
		if e = bbQuarantine(ctx, socketPath, bbRuntime, t.ID, inv); e != nil {
			return e
		}
	}
	return bbReleased(ctx)
}
