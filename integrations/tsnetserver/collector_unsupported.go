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
