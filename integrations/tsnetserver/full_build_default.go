//go:build !windows || !observer_windows_full

package main

import (
	"context"
	"errors"
)

const windowsFullBuild = false

func desktopFull(context.Context) error { return errors.New("desktop collection unavailable") }
