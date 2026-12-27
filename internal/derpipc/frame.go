// Package derpipc implements bounded, single-exchange local RPC for DERP roles.
package derpipc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

var rejections atomic.Uint64

func Rejections() uint64 { return rejections.Load() }

var ErrDenied = errors.New("private relay operation unavailable")

const (
	ManagerDir   = "/run/observer-manager"
	RelayDir     = "/run/observer-relay"
	ServerSocket = ManagerDir + "/server.sock"
	RunnerSocket = ManagerDir + "/runner.sock"
	RemoteSocket = ManagerDir + "/remote.sock"
	AdminSocket  = ManagerDir + "/admin.sock"
	RelaySocket  = RelayDir + "/control.sock"
	linkSocket   = RelayDir + "/link.sock"
)

type Handler func(context.Context, []byte) (any, error)

// DialLink and ListenLink have exactly one local destination. This exchange
// needs a fresh challenge and a signed reply on the same authenticated stream.
func DialLink(ctx context.Context) (net.Conn, error) {
	return dial(ctx, linkSocket)
}

func ListenLink(uid uint32, fn func(context.Context, net.Conn) error) (net.Listener, func(context.Context, net.Conn) error, error) {
	if uid == 0 || fn == nil {
		return nil, nil, ErrDenied
	}
	return listen(linkSocket, uid, func(ctx context.Context, c net.Conn) error {
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		stop, err := Bound(ctx, c)
		if err != nil {
			return err
		}
		defer stop()
		return fn(ctx, c)
	})
}

func Decode(b []byte, v any) error {
	if len(b) == 0 || len(b) > d.MaxWire || b[0] != '{' {
		return ErrDenied
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		return ErrDenied
	}
	// Require the typed wire form. Also rejects duplicate/case-aliased fields.
	canonical, e := json.Marshal(v)
	if e != nil || !bytes.Equal(canonical, b) {
		return ErrDenied
	}
	return nil
}
func Write(w io.Writer, obj any) error {
	data, err := json.Marshal(obj)
	if err != nil || len(data) > d.MaxWire {
		return ErrDenied
	}
	var head [4]byte
	binary.BigEndian.PutUint32(head[:], uint32(len(data)))
	if _, err = io.Copy(w, bytes.NewReader(head[:])); err != nil {
		return err
	}
	_, err = io.Copy(w, bytes.NewReader(data))
	return err
}
func Read(r io.Reader) ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n == 0 || n > d.MaxWire {
		return nil, ErrDenied
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}
func Bound(ctx context.Context, c net.Conn) (func() bool, error) {
	max := time.Now().Add(8 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(max) {
		max = end
	}
	if err := c.SetDeadline(max); err != nil {
		return nil, err
	}
	return context.AfterFunc(ctx, func() {
		if err := c.SetDeadline(time.Now()); err != nil {
			c.Close()
		}
	}), nil
}
func Exchange(ctx context.Context, c net.Conn, in, out any) error {
	stop, e := Bound(ctx, c)
	if e != nil {
		return e
	}
	defer stop()
	if e = Write(c, in); e != nil {
		return e
	}
	b, e := Read(c)
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	return Decode(b, out)
}
func Handle(ctx context.Context, c net.Conn, fn Handler) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	stop, e := Bound(ctx, c)
	if e != nil {
		return e
	}
	defer stop()
	b, e := Read(c)
	if e != nil {
		return e
	}
	reply, e := fn(ctx, b)
	if e != nil {
		return ErrDenied
	}
	return Write(c, reply)
}

// Serve limits in-flight calls. A failed request cannot stop another role.
func Serve(ctx context.Context, l net.Listener, handle func(context.Context, net.Conn) error) error {
	live, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	stop := context.AfterFunc(live, func() { l.Close() })
	defer func() {
		cancel()
		if stop() {
			l.Close()
		}
		// Callers may discard their application identity after we return.
		workers.Wait()
	}()
	slots := make(chan struct{}, 16)
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer func() { <-slots }()
				if err := handle(live, c); err != nil {
					rejections.Add(1)
				}
				if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
					rejections.Add(1)
				}
			}()
		default:
			c.Close()
			rejections.Add(1)
		}
	}
}
