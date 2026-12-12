//go:build !windows

package main

import "errors"

var errLiveUnsupported = errors.New("live-check requires the installed Windows Tailscale client")

func liveDir() (string, error)  { return "", errLiveUnsupported }
func openApproval(string) error { return errLiveUnsupported }
