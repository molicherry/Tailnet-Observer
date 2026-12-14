//go:build !linux

package main

import (
	"context"
	"errors"
	"os"
)

// The systemd service and its directory lock are Linux-only.
func lockService(string) (*os.File, error) { return nil, nil }

func fieldHost(context.Context, bool) error {
	return errors.New("field-host requires a Linux server with an interactive terminal")
}

func initServer(context.Context, string, fieldOptions) error {
	return errors.New("server-init requires Linux")
}
