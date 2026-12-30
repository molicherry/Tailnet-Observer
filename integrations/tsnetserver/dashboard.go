package main

import (
	"errors"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

// Owned by the private listener. All workers drain before stores are closed.
// Host telemetry receives only the accounts store, never the Manager socket.
type dashboardResources struct {
	accounts *storage.WebAuth
	usage    *storage.RelayUsage
	source   server.DERPConsole
	alerts   *storage.AlertLog
	center   *server.AlertCenter
}

func (h *dashboardResources) Close() error {
	err := h.accounts.Close()
	if h.alerts != nil {
		err = errors.Join(err, h.alerts.Close())
	}
	if h.usage != nil {
		err = errors.Join(err, h.usage.Close())
	}
	return err
}
