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
}

func (h *dashboardResources) Close() error {
	if h.usage != nil {
		return errors.Join(h.usage.Close(), h.accounts.Close())
	}
	return h.accounts.Close()
}
