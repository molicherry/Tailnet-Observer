//go:build !windows && (!linux || !amd64)

package main

import (
	"context"
	"errors"
	"io"
)

func runLocal(context.Context, command, io.Writer) error {
	return errors.New("this platform is unsupported, no changes made")
}
