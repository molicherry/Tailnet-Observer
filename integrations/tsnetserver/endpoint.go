package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"time"
)

type privateEndpoint struct {
	listener net.Listener
	close    func() error
	check    func(context.Context) error
}

func openPrivateEndpoint(ctx context.Context, root string, cfg *listenerConfig) (out privateEndpoint, err error) {
	if cfg.host != nil {
		return openHostEndpoint(ctx, cfg)
	}
	s, err := existingServer(filepath.Join(root, "tsnet"), cfg.grant.Namespace.ServerNodeID)
	if err != nil {
		return out, err
	}
	lc, err := s.LocalClient()
	if err != nil {
		return out, errors.New("cannot start private tsnet instance")
	}
	stop := func() error {
		if s.Close() != nil {
			return errors.New("tsnet close failed")
		}
		return nil
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, stop())
		}
	}()
	cfg.identity.client = lc
	startup, cancel := context.WithTimeout(ctx, 45*time.Second)
	st, err := s.Up(startup)
	cancel()
	if err != nil || !cfg.identity.validSelf(st) {
		return out, errors.New("cannot confirm server identity and tailnet")
	}
	ln, err := s.Listen(cfg.listenAddress())
	if err != nil {
		return out, errors.New("cannot listen on tsnet")
	}
	return privateEndpoint{listener: ln, close: stop}, nil
}

// Revalidation is mandatory for every request. The periodic check also
// tears down an idle listener when its interface disappears or is replaced.
func (e privateEndpoint) serve(ctx context.Context, ln net.Listener, h http.Handler) error {
	if e.check == nil {
		return serve(ctx, ln, h)
	}
	live, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-live.Done():
				done <- nil
				return
			case <-ticker.C:
				if err := e.check(live); err != nil {
					if live.Err() != nil {
						done <- nil
						return
					}
					cancel()
					done <- err
					return
				}
			}
		}
	}()
	err := serve(live, ln, h)
	cancel()
	return errors.Join(err, <-done)
}
