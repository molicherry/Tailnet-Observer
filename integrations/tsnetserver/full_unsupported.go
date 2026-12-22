//go:build !linux && !windows

package main

import (
	"context"
	"errors"
)

func fullCommand(context.Context, []string) error {
	return errors.New("Full collection requires Linux")
}
