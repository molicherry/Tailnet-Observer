package derpservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	"github.com/molicherry/Tailnet-Observer/internal/joinkey"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
	"tailscale.com/tsnet"
)

type registered struct {
	Name  string `json:"name"`
	Scope string `json:"scope"`
}

// The clock may reach a deadline before the context timer delivers cancellation.
// Check both at enrollment boundaries, including just before publishing state.
func enrollmentActive(ctx context.Context) bool {
	end, limited := ctx.Deadline()
	return ctx.Err() == nil && (!limited || time.Now().Before(end))
}

// Join initializes a dedicated userspace identity. The caller holds the
// enrollment lock. Never open the serving node's state during login.
func Join(ctx context.Context, dir, name string, input []byte) error {
	defer clear(input)
	if !d.Name(name) || !filepath.IsAbs(dir) || !enrollmentActive(ctx) {
		return joinkey.ErrUnavailable
	}
	return joinkey.Consume(input, func(auth string) error {
		return stageNode(ctx, dir, name, func(live context.Context, path string) (me identity, err error) {
			quiet := func(string, ...any) {}
			node := &tsnet.Server{Dir: path, Hostname: name, AuthKey: auth, Logf: quiet, UserLogf: quiet}
			defer func() {
				err = errors.Join(err, node.Close())
				node.AuthKey = ""
			}()
			if _, e := node.Up(live); e != nil {
				return identity{}, e
			}
			lc, e := node.LocalClient()
			if e != nil {
				return identity{}, e
			}
			return (&Endpoint{api: lc}).self(live)
		})
	})
}

// Publish the state and its verified receipt in one rename, only after
// tsnet has shut down. Rejected keys cannot leave credentials for a retry.
func stageNode(ctx context.Context, dir, name string, login func(context.Context, string) (identity, error)) (err error) {
	return stageWithin(ctx, dir, name, 90*time.Second, login)
}

func stageWithin(ctx context.Context, dir, name string, timeout time.Duration, login func(context.Context, string) (identity, error)) (err error) {
	if !d.Name(name) || !filepath.IsAbs(dir) || timeout <= 0 || login == nil {
		return errNotMember
	}
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || !enrollmentActive(ctx) {
		return errNotMember
	}
	target := filepath.Join(dir, "vpn")
	if _, e := os.Lstat(target); !errors.Is(e, os.ErrNotExist) {
		return errNotMember
	}
	tmp, e := os.MkdirTemp(dir, ".enroll-")
	if e != nil {
		return e
	}
	defer func() {
		if tmp != "" {
			err = errors.Join(err, os.RemoveAll(tmp))
		}
	}()
	live, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if !enrollmentActive(live) {
		return errNotMember
	}
	me, e := login(live, tmp)
	if e != nil || !enrollmentActive(live) || !d.Digest(me.scope) || !storedNode(tmp) {
		return errNotMember
	}
	if e := derpipc.Save(live, filepath.Join(tmp, "joined.json"), registered{name, me.scope}); e != nil {
		return e
	}
	if _, e := os.Lstat(target); !errors.Is(e, os.ErrNotExist) || !enrollmentActive(live) {
		return errNotMember
	}
	if e := os.Rename(tmp, target); e != nil {
		return e
	}
	tmp = ""
	parent, e := os.Open(dir)
	if e != nil {
		return e
	}
	return errors.Join(parent.Sync(), parent.Close())
}

func storedNode(dir string) bool {
	f, err := os.Lstat(filepath.Join(dir, "tailscaled.state"))
	return err == nil && f.Mode().IsRegular() && f.Size() > 0 && f.Mode().Perm()&0077 == 0
}

func Joined(ctx context.Context, dir, name string) (*Endpoint, error) {
	var pin registered
	if e := derpipc.Load(filepath.Join(dir, "vpn", "joined.json"), &pin); e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return nil, errNeedsLogin
		}
		return nil, e
	}
	if pin.Name != name || !d.Digest(pin.Scope) {
		return nil, errNotMember
	}
	if !storedNode(filepath.Join(dir, "vpn")) {
		return nil, errNotMember
	}
	e, err := Embedded(filepath.Join(dir, "vpn"), name)
	if err != nil {
		return nil, err
	}
	startup, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for {
		me, err := e.self(startup)
		if err == nil {
			if me.scope == pin.Scope {
				return e, nil
			}
			return nil, errors.Join(errNotMember, e.Close())
		}
		select {
		case <-startup.Done():
			return nil, errors.Join(errNotMember, e.Close())
		case <-time.After(500 * time.Millisecond):
		}
	}
}
