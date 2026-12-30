//go:build !windows || !observer_windows_full

package main

import "context"

func backgroundCommand(context.Context, []string) error { return errProfile }
