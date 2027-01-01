package guardtcp

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Client serializes only the descriptor exchange, not HTTP requests.
type Client struct {
	ch   *net.UnixConn
	gate chan struct{}
}

func Inherited() (*Client, error) {
	if os.Getuid() == 0 || os.Getuid() != os.Geteuid() || os.Getgid() == 0 || os.Getgid() != os.Getegid() {
		return nil, ErrRefused
	}
	peer, err := unix.GetsockoptUcred(3, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || peer.Uid != 0 || peer.Pid <= 1 || int(peer.Pid) != os.Getppid() {
		return nil, ErrRefused
	}
	unix.CloseOnExec(3)
	ch, err := packet(os.NewFile(3, "writer"))
	if err != nil {
		return nil, err
	}
	return &Client{ch, make(chan struct{}, 1)}, nil
}

func (c *Client) Close() error { return c.ch.Close() }

func receive(ch *net.UnixConn) (*net.TCPConn, error) {
	var data [1]byte
	oob := make([]byte, unix.CmsgSpace(4))
	n, m, flags, _, err := ch.ReadMsgUnix(data[:], oob)
	if err != nil {
		return nil, ErrRefused
	}
	cred, fds, err := ancillary(oob[:m])
	if err != nil || n != 1 || cred != nil || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
		return nil, discard(fds)
	}
	if data[0] == unreachable && len(fds) == 0 {
		return nil, ErrUnreachable
	}
	if data[0] != connected || len(fds) != 1 {
		return nil, discard(fds)
	}
	f := os.NewFile(uintptr(fds[0]), "private-tcp")
	raw, err := net.FileConn(f)
	err = errors.Join(err, f.Close())
	tcp, ok := raw.(*net.TCPConn)
	if err != nil || !ok {
		if raw != nil {
			return nil, errors.Join(ErrRefused, raw.Close())
		}
		return nil, ErrRefused
	}
	return tcp, nil
}

func (c *Client) exchange(ctx context.Context, r route) (*net.TCPConn, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case c.gate <- struct{}{}:
	}
	defer func() { <-c.gate }()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	op, cancel := context.WithTimeout(ctx, 13*time.Second)
	defer cancel()
	deadline, ok := op.Deadline()
	if !ok || c.ch.SetDeadline(deadline) != nil {
		return nil, ErrRefused
	}
	// After an interrupted exchange a late reply must not be consumed by
	// the next request. Discard the channel and let the supervisor restart.
	stop := context.AfterFunc(op, func() {
		if c.Close() != nil {
			return
		}
	})
	defer stop()
	data := r.request()
	n, err := c.ch.Write(data[:])
	if err != nil || n != len(data) {
		return nil, ErrRefused
	}
	tcp, err := receive(c.ch)
	if err != nil && !errors.Is(err, ErrUnreachable) {
		return nil, errors.Join(ErrRefused, c.Close())
	}
	if op.Err() != nil && tcp != nil {
		return nil, errors.Join(op.Err(), tcp.Close())
	}
	return tcp, err
}

func (c *Client) Open(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
	r := route{src, dst}
	if !r.valid() || ctx.Err() != nil {
		return nil, ErrRefused
	}
	before, err := deviceIndex(src)
	if err != nil {
		return nil, ErrRefused
	}
	tcp, err := c.exchange(ctx, r)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil || r.check(tcp, before) != nil {
		return nil, errors.Join(ErrRefused, tcp.Close())
	}
	return tcp, nil
}
