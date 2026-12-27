package derpipc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func peer(c net.Conn, uid uint32) bool {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return false
	}
	r, err := u.SyscallConn()
	if err != nil {
		return false
	}
	var cred *syscall.Ucred
	var sockErr error
	err = r.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	// An external Docker PID namespace can supply a valid UID with PID zero.
	return err == nil && sockErr == nil && cred != nil && cred.Uid == uid
}
func owned(path string, mode os.FileMode, uid uint32) bool {
	f, e := os.Lstat(path)
	if e != nil || f.Mode().Type() != mode {
		return false
	}
	s, ok := f.Sys().(*syscall.Stat_t)
	return ok && s.Uid == uid && (mode != os.ModeDir || f.Mode().Perm()&0022 == 0)
}
func Call(ctx context.Context, path string, in, out any) error {
	c, err := dial(ctx, path)
	if err != nil {
		return err
	}
	defer c.Close()
	return Exchange(ctx, c, in, out)
}

func dial(ctx context.Context, path string) (net.Conn, error) {
	dir := filepath.Dir(path)
	f, err := os.Lstat(dir)
	if err != nil {
		return nil, ErrDenied
	}
	s, ok := f.Sys().(*syscall.Stat_t)
	if !ok || !owned(dir, os.ModeDir, s.Uid) || !owned(path, os.ModeSocket, s.Uid) {
		return nil, ErrDenied
	}
	c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, ErrDenied
	}
	if !peer(c, s.Uid) {
		return nil, errors.Join(ErrDenied, c.Close())
	}
	return c, nil
}

// The directory belongs only to the serving UID. The socket must accept
// connections across UIDs; each accepted stream is gated by SO_PEERCRED.
func Listen(path string, uid uint32, fn Handler) (net.Listener, func(context.Context, net.Conn) error, error) {
	return listen(path, uid, func(ctx context.Context, c net.Conn) error { return Handle(ctx, c, fn) })
}

func listen(path string, uid uint32, fn func(context.Context, net.Conn) error) (net.Listener, func(context.Context, net.Conn) error, error) {
	self := uint32(os.Geteuid())
	if !filepath.IsAbs(path) || !owned(filepath.Dir(path), os.ModeDir, self) {
		return nil, nil, ErrDenied
	}
	if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		if !owned(path, os.ModeSocket, self) {
			return nil, nil, ErrDenied
		}
		c, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			c.Close()
			return nil, nil, ErrDenied
		}
		if !errors.Is(err, syscall.ECONNREFUSED) || os.Remove(path) != nil {
			return nil, nil, ErrDenied
		}
	}
	l, e := net.Listen("unix", path)
	if e != nil {
		return nil, nil, e
	}
	if e = os.Chmod(path, 0666); e != nil {
		l.Close()
		return nil, nil, e
	}
	return l, func(ctx context.Context, c net.Conn) error {
		if !peer(c, uid) {
			return ErrDenied
		}
		return fn(ctx, c)
	}, nil
}
