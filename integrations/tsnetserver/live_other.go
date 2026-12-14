//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
)

// Link is exclusive. The caller removes the old name after publication.
func publishExclusive(temp, path string) (bool, error) { return false, os.Link(temp, path) }

var errLiveUnsupported = errors.New("live-check requires the installed Windows Tailscale client")

func liveDir() (string, error)  { return "", errLiveUnsupported }
func openApproval(string) error { return errLiveUnsupported }
func initLite(context.Context, string, fieldOptions) error {
	return errors.New("lite-init requires Windows")
}
func initLiteAuto(context.Context, string, string, []string) error {
	return errors.New("lite-auto requires Windows")
}
func runLite(context.Context, string, string, string, string, historyFilter) error {
	return errors.New("reader operations require the paired Windows Lite profile")
}
func checkLite(context.Context, string) error {
	return errors.New("persistent Lite requires Windows")
}
func showWebAddress(context.Context, string) error {
	return errors.New("lite-web requires Windows")
}
