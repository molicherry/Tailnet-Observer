//go:build windows && amd64

package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"os"
	"os/signal"

	"github.com/molicherry/Tailnet-Observer/internal/winsetup"
	"golang.org/x/sys/windows"
)

//go:embed payload
var embedded embed.FS

func main() {
	if windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32) != nil {
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	payload, err := fs.Sub(embedded, "payload")
	if err == nil {
		err = winsetup.Launch(ctx, payload, winsetup.Keys{Setup: "SETUP_KEY", Installer: "INSTALLER_KEY", Migration: "MIGRATION_KEY"})
	}
	stop()
	if errors.Is(err, winsetup.ErrClientOnly) {
		os.Exit(winsetup.ClientExit)
	}
	if errors.Is(err, winsetup.ErrOpenDesktop) {
		os.Exit(winsetup.DesktopExit)
	}
	if errors.Is(err, winsetup.ErrExplained) {
		os.Exit(4)
	}
	if err != nil {
		if _, showErr := winsetup.Dialog(winsetup.LaunchGuidance(err), windows.MB_ICONERROR); showErr != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
}
