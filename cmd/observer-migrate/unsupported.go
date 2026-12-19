//go:build !linux || !amd64

package main

import (
	"context"
	"errors"
	"io"
)

func runLocal(context.Context, command, io.Writer) error {
	return errors.New("only Linux amd64 with systemd is supported, no changes made")
}
