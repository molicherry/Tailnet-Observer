package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/server"
)

// The original configuration retains a writer digest for compatibility.
// Keep a non-secret startup marker outside the ledger so a missing database
// cannot turn a revoked credential back into a first-time import.
const collectorBindingFile = "collectors.bound"

func collectorLedgerRequired(ctx context.Context, root string, cfg server.PrivateConfig) (bool, error) {
	path := filepath.Join(root, collectorBindingFile)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, errProfile
	}
	scope, err := readPrivate(ctx, path)
	if err != nil || cfg.ServerIP == "" || string(scope) != server.WebScope(cfg) {
		return false, errors.New("cannot verify collector store binding, restore the matching service backup")
	}
	return true, nil
}

func bindCollectorLedger(ctx context.Context, root string, cfg server.PrivateConfig) error {
	path := filepath.Join(root, collectorBindingFile)
	return publishPrivate(ctx, path, []byte(server.WebScope(cfg)))
}
