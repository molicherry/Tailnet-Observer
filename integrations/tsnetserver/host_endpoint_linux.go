package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/molicherry/Tailnet-Observer/internal/server"
)

func configuredHost(ctx context.Context, cfg *listenerConfig) (*hostGuard, error) {
	if !serviceAccount() || cfg.host == nil || cfg.port != "8080" || !cfg.grant.HostServer {
		return nil, errHost
	}
	sys := linuxHost()
	now, err := sys.snapshot(ctx, cfg.identity.serverIP.Is6())
	if err != nil {
		return nil, err
	}
	g, err := sys.guard(cfg.grant.Namespace, cfg.identity.serverIP, cfg.host, now.index)
	if err != nil {
		return nil, err
	}
	if err := g.check(ctx, false); err != nil {
		return nil, err
	}
	return g, nil
}

func openHostEndpoint(ctx context.Context, cfg *listenerConfig) (privateEndpoint, error) {
	g, err := configuredHost(ctx, cfg)
	if err != nil {
		return privateEndpoint{}, err
	}
	ln, err := listenHost(ctx, g.v.serverIP, g.index)
	if err != nil {
		return privateEndpoint{}, err
	}
	cfg.grant.WhoIs = g.whoIs
	cfg.grant.HostCollector = server.NewHostCollector(g.captureHost(hostClient(allowedHostSample)))
	return privateEndpoint{listener: ln, close: func() error { return nil },
		check: func(ctx context.Context) error { return g.check(ctx, false) }}, nil
}

// No connection is accepted or served by this preflight.
func checkHostStatus(ctx context.Context, ipv6 bool) error {
	sys := linuxHost()
	first, err := sys.snapshot(ctx, ipv6)
	if err != nil {
		return err
	}
	ln, err := listenHost(ctx, first.ip, first.index)
	if err != nil {
		return err
	}
	next, err := sys.snapshot(ctx, ipv6)
	closeErr := ln.Close()
	if err != nil || first.ip != next.ip || first.index != next.index ||
		first.status.Self.ID != next.status.Self.ID ||
		first.status.CurrentTailnet.StableID != next.status.CurrentTailnet.StableID || closeErr != nil {
		return errors.Join(errHost, closeErr)
	}
	network := "local"
	if next.status.CurrentTailnet.StableID == "" {
		network = "requires-paired-reader"
	}
	fmt.Printf("host=available interface=verified tcp8080=available network=%s pairing=not-tested\n", network)
	return nil
}
