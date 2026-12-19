//go:build !windows

package windowsfull

import (
	"context"
	"errors"
)

var errUnsupported = errors.New("this Agent Full prototype requires Windows")

// Inspect is currently available only on Windows.
func Inspect(context.Context) (Report, error) { return Report{}, errUnsupported }

// RunService never starts a replacement VPN on other operating systems.
func RunService(context.Context) error { return errUnsupported }
