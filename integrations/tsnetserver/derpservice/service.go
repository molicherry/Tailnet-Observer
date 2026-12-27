package derpservice

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	"github.com/molicherry/Tailnet-Observer/internal/runner"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

type Service struct {
	mu       sync.Mutex
	lifetime context.Context
	private  *Endpoint
	name     string
	dir      string
	port     uint16
	pin      string
	guard    *runner.Guard
	active   *plane
	terminal error
}
type enrollment struct {
	Scope string `json:"scope"`
}

func New(ctx context.Context, e *Endpoint, name, dir string, port uint16) (*Service, error) {
	if e == nil || e.api == nil || e.listen == nil || port == 0 || !d.Name(name) || !filepath.IsAbs(dir) {
		return nil, errNotMember
	}
	var pin enrollment
	err := derpipc.Load(filepath.Join(dir, "binding.json"), &pin)
	if err != nil && !errors.Is(err, os.ErrNotExist) || err == nil && !d.Digest(pin.Scope) {
		return nil, errNotMember
	}
	guard, err := runner.OpenGuard(filepath.Join(dir, "trial.json"), true)
	if err != nil {
		return nil, err
	}
	return &Service{lifetime: ctx, private: e, name: name, dir: dir, port: port, pin: pin.Scope, guard: guard}, nil
}
func (s *Service) close() error {
	if s.active == nil {
		return nil
	}
	prev := s.active
	s.active = nil
	return prev.close()
}
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.close()
}
func (s *Service) status(me identity, state string) d.Report {
	r := d.Report{Node: s.name, Version: d.Version, State: state, Checked: time.Now().Unix()}
	if me.address.IsValid() {
		r.Endpoint = netip.AddrPortFrom(me.address, s.port).String()
	}
	r.Revision = d.Hash([]string{d.Version, s.name, r.Endpoint, s.pin})
	if state == "running" && s.active != nil {
		r.Since = s.active.since
		r.Counters = s.active.counters()
	}
	return r
}
func (s *Service) reconcile(ctx context.Context, task d.Task) (d.Poll, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return d.Poll{}, err
	}
	if s.lifetime.Err() != nil || s.terminal != nil {
		return d.Poll{}, derpipc.ErrDenied
	}
	me, err := s.private.self(ctx)
	if ctx.Err() != nil {
		return d.Poll{}, ctx.Err()
	}
	if err == nil && s.pin == "" {
		if err = derpipc.Save(ctx, filepath.Join(s.dir, "binding.json"), enrollment{me.scope}); err != nil {
			return d.Poll{}, err
		}
		s.pin = me.scope
	}
	if err != nil || s.pin != me.scope {
		if e := s.close(); e != nil {
			return d.Poll{}, e
		}
		state := "unverified"
		if errors.Is(err, errNeedsLogin) {
			state = "login"
		}
		r := s.status(identity{}, state)
		_, last, e := s.guard.Step(ctx, r.Checked, r, task)
		return d.Poll{Report: r, Last: last}, e
	}
	state := "stopped"
	if s.active != nil {
		select {
		case e := <-s.active.done:
			s.active = nil
			if e != nil {
				state = "conflict"
			}
		default:
			state = "running"
		}
	}
	r := s.status(me, state)
	desired, last, stepErr := s.guard.Step(ctx, r.Checked, r, task)
	if desired && s.active == nil {
		ln, e := s.private.open(ctx, me, s.port)
		if e != nil {
			r = s.status(me, "conflict")
			_, after, fail := s.guard.Step(ctx, r.Checked, r, d.Task{})
			return d.Poll{Report: r, Last: after}, errors.Join(stepErr, fail)
		}
		s.active = startPlane(s.lifetime, ln, func(ctx context.Context, addr string) (string, error) { return s.private.member(ctx, me, addr) }, recheck)
		r = s.status(me, "running")
	} else if !desired && s.active != nil {
		if e := s.close(); e != nil {
			return d.Poll{}, e
		}
		r = s.status(me, "stopped")
	}
	return d.Poll{Report: r, Last: last}, stepErr
}
func (s *Service) handle(ctx context.Context, b []byte) (any, error) {
	var t d.Task
	if derpipc.Decode(b, &t) != nil {
		return nil, derpipc.ErrDenied
	}
	return s.reconcile(ctx, t)
}
func (s *Service) Serve(ctx context.Context, runnerUID uint32) (err error) {
	if runnerUID == 0 || int(runnerUID) == os.Geteuid() || os.Geteuid() == 0 {
		return derpipc.ErrDenied
	}
	ln, handler, err := derpipc.Listen(derpipc.RelaySocket, runnerUID, s.handle)
	if err != nil {
		return err
	}
	live, cancel := context.WithCancel(ctx)
	exited := make(chan error, 1)
	go func() { exited <- derpipc.Serve(live, ln, handler); close(exited) }()
	defer func() {
		cancel()
		s.mu.Lock()
		s.terminal = derpipc.ErrDenied
		s.mu.Unlock()
		err = errors.Join(err, <-exited, s.Close())
	}()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		if _, e := s.reconcile(live, d.Task{}); e != nil && live.Err() == nil {
			return e
		}
		select {
		case <-ctx.Done():
			return nil
		case e := <-exited:
			return e
		case <-ticker.C:
		}
	}
}
