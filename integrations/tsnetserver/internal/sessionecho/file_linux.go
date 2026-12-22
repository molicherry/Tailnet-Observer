package sessionecho

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const Path = "/run/tailnet-observer-echo-v1"

var ErrRecord = errors.New("cannot validate local echo choice")

func Boot(ctx context.Context) string {
	if ctx.Err() != nil {
		return ""
	}
	b, e := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if e != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func Read(ctx context.Context) (string, error) {
	return read(ctx, Path)
}

func read(ctx context.Context, path string) (record string, err error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	f, e := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(e, os.ErrNotExist) {
		return "", nil
	}
	if e != nil {
		return "", ErrRecord
	}
	defer func() {
		if f.Close() != nil {
			record, err = "", ErrRecord
		}
	}()
	info, e := f.Stat()
	if e != nil || info.Mode() != 0644 || info.Size() != Size {
		return "", ErrRecord
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 || stat.Nlink != 1 {
		return "", ErrRecord
	}
	b, e := io.ReadAll(io.LimitReader(f, Size+1))
	if e != nil || !Valid(string(b)) || ctx.Err() != nil {
		return "", ErrRecord
	}
	return string(b), nil
}
