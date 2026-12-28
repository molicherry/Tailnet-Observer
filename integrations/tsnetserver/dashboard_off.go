//go:build !linux || !observer_web

package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

func serviceHandler(_ context.Context, _ string, cfg *listenerConfig, db *storage.Store) (http.Handler, *dashboardResources, error) {
	h, err := server.NewPrivateHandler(db, cfg.grant)
	return h, nil, err
}

func approveBrowser(context.Context, string, string) error {
	return errors.New("web-approve requires the Linux private dashboard build")
}

func runOrigins(context.Context, string, *listenerConfig, *storage.Store) (func() error, error) {
	return nil, server.ErrOrigin
}
func initOriginWeb(context.Context, string, string, string) error { return server.ErrOrigin }
