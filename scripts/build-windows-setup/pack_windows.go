//go:build windows && amd64

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

// The publisher keeps the detached release for independent audits. The
// customer gets one executable, with no verifier or companion directory.
func (o options) pack(ctx context.Context, stage string) (err error) {
	if !o.valid() || o.signed == "" {
		return release.ErrInvalid
	}
	source, err := filepath.Abs(o.signed)
	if err != nil {
		return release.ErrInvalid
	}
	key, err := hex.DecodeString(o.keys.Setup)
	if err != nil {
		return release.ErrInvalid
	}
	var pins windowsfull.TrialLock
	defer func() { err = errors.Join(err, pins.Close()) }()
	if err := pins.VerifySetup(ctx, source, key); err != nil {
		return err
	}
	if err := checkLauncher(filepath.Join(source, windowsfull.SetupName), "asInvoker"); err != nil {
		return err
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		return err
	}
	dst := filepath.Join(stage, windowsfull.SetupName)
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(release.PackSetup(ctx, source, key, f), f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := pins.VerifySetupFile(ctx, dst, key); err != nil {
		return err
	}
	if err := checkLauncher(dst, "asInvoker"); err != nil {
		return err
	}
	return ctx.Err()
}
