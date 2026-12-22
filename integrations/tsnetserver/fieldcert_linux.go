package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// The terminal request can choose a DNS name, never a file path. Open each
// component relative to its verified parent and retain the file descriptors
// through preflight. A shared account must not have access to the TLS key.
func fieldCertificate(ctx context.Context, domain string) (cfg *tls.Config, err error) {
	return checkedFieldCertificate(ctx, domain, false)
}

func checkedFieldCertificate(ctx context.Context, domain string, transient bool) (cfg *tls.Config, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid := os.Geteuid()
	_, certFile := os.LookupEnv("SSL_CERT_FILE")
	_, certDir := os.LookupEnv("SSL_CERT_DIR")
	if uid != os.Getuid() || uid == 0 || uid == 65534 || certFile || certDir || !validFieldDomain(domain) {
		return nil, errFieldCertificate
	}
	dirs := []string{"/etc", "tailnet-observer", "field-c"}
	if transient {
		if !transientIdentity(uid, os.Getegid()) || os.Getegid() != os.Getgid() {
			return nil, errFieldCertificate
		}
		dirs = []string{"/run", "observer-field"}
	}
	parent := unix.AT_FDCWD
	for i, name := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fd, e := unix.Openat(parent, name, unix.O_PATH|unix.O_CLOEXEC|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
		if e != nil {
			return nil, errFieldCertificate
		}
		defer func() {
			if unix.Close(fd) != nil {
				cfg, err = nil, errors.Join(err, errFieldCertificate)
			}
		}()
		var st unix.Stat_t
		last := i == len(dirs)-1
		if unix.Fstat(fd, &st) != nil || !validCertDirectory(&st, uint32(uid), last) || transient && last && st.Gid != uint32(os.Getegid()) {
			return nil, errFieldCertificate
		}
		parent = fd
	}
	chain, err := readFieldPEM(ctx, parent, "fullchain.pem", uint32(uid), 256<<10)
	if err != nil {
		return nil, err
	}
	key, err := readFieldPEM(ctx, parent, "privkey.pem", uint32(uid), 64<<10)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	cfg, err = fieldTLS(domain, chain, key, nil)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return cfg, err
}

func transientIdentity(uid, gid int) bool {
	return uid >= 61184 && uid <= 65519 && gid == uid
}

func validCertDirectory(st *unix.Stat_t, uid uint32, private bool) bool {
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return false
	}
	if private {
		return st.Uid == uid && st.Mode&07777 == 0700
	}
	return st.Uid == 0 && st.Mode&0022 == 0
}

func readFieldPEM(ctx context.Context, parent int, name string, uid uint32, limit int64) (data []byte, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	const flags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_NOCTTY
	fd, err := unix.Openat(parent, name, flags, 0)
	if err != nil {
		return nil, errFieldCertificate
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() {
		if f.Close() != nil {
			clear(data)
			data, err = nil, errors.Join(err, errFieldCertificate)
		}
	}()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != uid || st.Nlink != 1 || st.Size <= 0 || st.Size > limit ||
		(st.Mode&07777 != 0400 && st.Mode&07777 != 0600) {
		return nil, errFieldCertificate
	}
	// One extra byte detects growth without an unbounded read or extra key copies.
	buf := make([]byte, st.Size+1)
	n, readErr := io.ReadFull(f, buf)
	if ctx.Err() != nil {
		clear(buf)
		return nil, ctx.Err()
	}
	if readErr != io.ErrUnexpectedEOF || int64(n) != st.Size {
		clear(buf)
		return nil, errFieldCertificate
	}
	return buf[:n], nil
}
