//go:build !linux

package main

import (
	"context"
	"errors"
	"os"
)

func activeAdminDir(root string, _ bool) (string, error) { return root, nil }
func historyBackupCommand(context.Context, string, []string) error {
	return errors.New("history-backup requires Linux")
}

func serverModeCommand(context.Context, string, []string) error {
	return errors.New("server-mode requires Linux")
}
func runSelectedServer(ctx context.Context, root string, origins bool) error {
	cfg, err := loadConfig(root)
	if err != nil {
		return err
	}
	return runServerProfile(ctx, root, cfg, origins, func() error { return nil })
}
func openHostEndpoint(context.Context, *listenerConfig) (privateEndpoint, error) {
	return privateEndpoint{}, errHost
}

// The systemd service and its directory lock are Linux-only.
func lockService(string) (*os.File, error) { return nil, nil }

func fieldHost(context.Context, bool) error {
	return errors.New("field-host requires a Linux server with an interactive terminal")
}

func initServer(context.Context, string, serverMode, fieldOptions) error {
	return errors.New("server-init requires Linux")
}
