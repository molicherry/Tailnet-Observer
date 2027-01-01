package guardtcp

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const (
	refused byte = iota
	unreachable
	connected
)

// Pair creates an anonymous packet channel. The child receives exactly
// one end on exec. It cannot reconnect by name after the writer exits.
func Pair() (*net.UnixConn, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, ErrRefused
	}
	parent := os.NewFile(uintptr(fds[0]), "guard")
	child := os.NewFile(uintptr(fds[1]), "writer")
	if unix.SetsockoptInt(fds[0], unix.SOL_SOCKET, unix.SO_PASSCRED, 1) != nil {
		return nil, nil, errors.Join(ErrRefused, parent.Close(), child.Close())
	}
	c, err := packet(parent)
	if err != nil {
		return nil, nil, errors.Join(err, child.Close())
	}
	return c, child, nil
}

func packet(f *os.File) (*net.UnixConn, error) {
	c, err := net.FileConn(f)
	err = errors.Join(err, f.Close())
	u, ok := c.(*net.UnixConn)
	if err != nil || !ok || u.LocalAddr().Network() != "unixpacket" {
		if c != nil {
			return nil, errors.Join(ErrRefused, c.Close())
		}
		return nil, ErrRefused
	}
	return u, nil
}

// Parse all control records even on failure. On Linux surplus rights can
// have been installed before MSG_CTRUNC was set.
func ancillary(data []byte) (*unix.Ucred, []int, error) {
	records, e := unix.ParseSocketControlMessage(data)
	var cred *unix.Ucred
	var fds []int
	for _, record := range records {
		switch {
		case record.Header.Level != unix.SOL_SOCKET:
			e = ErrRefused
		case record.Header.Type == unix.SCM_CREDENTIALS && cred == nil && len(record.Data) == unix.SizeofUcred:
			v, x := unix.ParseUnixCredentials(&record)
			if x != nil {
				e = ErrRefused
			} else {
				cred = v
			}
		case record.Header.Type == unix.SCM_RIGHTS:
			got, x := unix.ParseUnixRights(&record)
			if x != nil {
				e = ErrRefused
			}
			fds = append(fds, got...)
		default:
			e = ErrRefused
		}
	}
	return cred, fds, e
}

func discard(fds []int) error {
	var err error
	for _, fd := range fds {
		err = errors.Join(err, unix.Close(fd))
	}
	return errors.Join(ErrRefused, err)
}

func request(ch *net.UnixConn, sender unix.Ucred, pin string) (route, error) {
	var b [requestLen]byte
	oob := make([]byte, unix.CmsgSpace(unix.SizeofUcred))
	n, m, flags, _, err := ch.ReadMsgUnix(b[:], oob)
	if err != nil {
		return route{}, err
	}
	if n == 0 && m == 0 && flags&unix.MSG_CTRUNC == 0 {
		return route{}, io.EOF
	}
	cred, fds, e := ancillary(oob[:m])
	if e != nil || cred == nil || *cred != sender || len(fds) > 0 || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
		return route{}, discard(fds)
	}
	return accept(b[:n], pin)
}

func send(ch *net.UnixConn, c *net.TCPConn, status byte) error {
	if ch.SetWriteDeadline(time.Now().Add(2*time.Second)) != nil {
		return ErrRefused
	}
	if c == nil {
		n, err := ch.Write([]byte{status})
		if n != 1 || err != nil {
			return ErrRefused
		}
		return nil
	}
	raw, e := c.SyscallConn()
	if e != nil {
		return ErrRefused
	}
	ok := false
	e = raw.Control(func(fd uintptr) {
		rights := unix.UnixRights(int(fd))
		n, m, err := ch.WriteMsgUnix([]byte{connected}, rights, nil)
		ok = n == 1 && m == len(rights) && err == nil
	})
	if e != nil || !ok {
		return ErrRefused
	}
	return nil
}

// Serve runs outside the watchdog tick. The expected credentials are
// taken from the launched process, never from an untrusted request.
func Serve(ctx context.Context, ch *net.UnixConn, pid int, uid, gid uint32, pin string) error {
	if ch == nil || pid <= 1 || uid == 0 || gid == 0 || uid >= 65534 || gid >= 65534 || len(pin) != 64 {
		return ErrRefused
	}
	return serve(ctx, ch, unix.Ucred{Pid: int32(pid), Uid: uid, Gid: gid}, pin, dial)
}

func serve(ctx context.Context, ch *net.UnixConn, sender unix.Ucred, pin string, open func(context.Context, route) (*net.TCPConn, error)) error {
	stop := context.AfterFunc(ctx, func() {
		if ch.SetReadDeadline(time.Now()) != nil {
			return
		}
	})
	defer stop()
	var next time.Time
	for ctx.Err() == nil {
		r, err := request(ch, sender, pin)
		if errors.Is(err, io.EOF) || ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return ErrRefused
		}
		// One outstanding dial. Bound retries, including those by a faulty child.
		if d := time.Until(next); d > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
			}
		}
		next = time.Now().Add(100 * time.Millisecond)
		tcp, err := open(ctx, r)
		if err != nil {
			status := refused
			if errors.Is(err, ErrUnreachable) {
				status = unreachable
			}
			if send(ch, nil, status) != nil {
				return ErrRefused
			}
			continue
		}
		if ctx.Err() != nil {
			return errors.Join(ctx.Err(), tcp.Close())
		}
		if e := errors.Join(send(ch, tcp, connected), tcp.Close()); e != nil {
			return ErrRefused
		}
	}
	return ctx.Err()
}
