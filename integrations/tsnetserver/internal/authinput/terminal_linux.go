package authinput

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/joinkey"
	"golang.org/x/sys/unix"
)

// Read consumes a single canonical line without echo from the controlling
// terminal. Poll instead of blocking inside a password read after SIGTERM.
func Read(parent context.Context) (input []byte, err error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	fd, e := unix.Open("/dev/tty", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, joinkey.ErrUnavailable
	}
	defer func() {
		if unix.Close(fd) != nil {
			clear(input)
			input = nil
			err = joinkey.ErrUnavailable
		}
	}()
	prev, e := unix.IoctlGetTermios(fd, unix.TCGETS)
	if e != nil || prev.Lflag&unix.ICANON == 0 || ctx.Err() != nil {
		return nil, joinkey.ErrUnavailable
	}
	term := *prev
	term.Lflag &^= unix.ECHO | unix.ECHONL
	if unix.IoctlSetTermios(fd, unix.TCSETSF, &term) != nil {
		return nil, joinkey.ErrUnavailable
	}
	defer func() {
		if unix.IoctlSetTermios(fd, unix.TCSETSF, prev) != nil {
			clear(input)
			input = nil
			err = joinkey.ErrUnavailable
		}
		if _, e := unix.Write(fd, []byte("\n")); e != nil {
			clear(input)
			input = nil
			err = joinkey.ErrUnavailable
		}
	}()
	msg := []byte("Tailscale Auth Key (hidden): ")
	if n, e := unix.Write(fd, msg); e != nil || n != len(msg) {
		return nil, joinkey.ErrUnavailable
	}
	return readOnce(ctx, fd, true)
}

// Window accepts one bounded, anonymous pipe from the pkexec caller.
// Regular files, inherited terminals and command-line values are rejected.
func Window(ctx context.Context) ([]byte, error) {
	uid, e := strconv.ParseUint(os.Getenv("PKEXEC_UID"), 10, 32)
	var st unix.Stat_t
	if e != nil || uid == 0 || os.Geteuid() != 0 || unix.Fstat(0, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFIFO || uint64(st.Uid) != uid {
		return nil, joinkey.ErrUnavailable
	}
	name, e := os.Readlink("/proc/self/fd/0")
	if e != nil || name != fmt.Sprintf("pipe:[%d]", st.Ino) {
		return nil, joinkey.ErrUnavailable
	}
	return readOnce(ctx, 0, false)
}

func readOnce(ctx context.Context, fd int, terminal bool) ([]byte, error) {
	var buf [joinkey.Limit + 2]byte
	defer clear(buf[:])
	events := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	total := 0
	for ctx.Err() == nil && total < len(buf) {
		n, e := unix.Poll(events, 150)
		if errors.Is(e, unix.EINTR) || e == nil && n == 0 {
			continue
		}
		if e != nil || events[0].Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
			break
		}
		count, e := unix.Read(fd, buf[total:])
		if errors.Is(e, unix.EINTR) || errors.Is(e, unix.EAGAIN) {
			continue
		}
		if e != nil || ctx.Err() != nil {
			break
		}
		total += count
		if terminal {
			if total == 0 || buf[total-1] != '\n' {
				break
			}
			total--
		} else if count != 0 {
			continue
		}
		if !joinkey.Valid(buf[:total]) {
			return nil, joinkey.ErrInvalid
		}
		return append([]byte(nil), buf[:total]...), nil
	}
	return nil, joinkey.ErrUnavailable
}
