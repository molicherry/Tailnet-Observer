//go:build !linux

package main

import (
	"context"
	"errors"
)

func fieldHost(context.Context) error {
	return errors.New("field-host requires a Linux server with an interactive terminal")
}
