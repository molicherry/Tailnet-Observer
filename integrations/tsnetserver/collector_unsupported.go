//go:build !windows && !linux

package main

import (
	"context"
	"errors"
)

func joinLite(context.Context, string, []string) error {
	return errors.New("lite-join requires Windows or Linux")
}
func additionalLiteWithFallback(context.Context, string, string, bool, string) (bool, error) {
	return false, nil
}

func receiverCommand(context.Context, string, []string, bool) error { return errProfile }
func clientRoot(context.Context, string, bool) (string, func() error, error) {
	return "", nil, errProfile
}
