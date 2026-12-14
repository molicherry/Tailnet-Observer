//go:build !linux

package main

import (
	"context"
	"errors"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

func collectorStore(context.Context, string, *listenerConfig, bool) (*storage.CollectorAccess, error) {
	return nil, nil
}
func manageCollectors(context.Context, []string) error {
	return errors.New("collector administration requires the Linux service account")
}
