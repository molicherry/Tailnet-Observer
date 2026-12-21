//go:build windows && amd64

// The standalone preview has no installer payload, signing key or
// entry point capable of installing a service or switching the VPN.
package main

import (
	"context"
	"encoding/json"
	"os"

	"github.com/molicherry/Tailnet-Observer/internal/winsetup"
	"golang.org/x/sys/windows"
)

func main() {
	if windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32) != nil {
		os.Exit(2)
	}
	if len(os.Args) == 2 && os.Args[1] == "--check" {
		if json.NewEncoder(os.Stdout).Encode(winsetup.Preview(context.Background())) != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) != 1 {
		os.Exit(2)
	}
	if _, err := winsetup.Dialog(winsetup.Preview(context.Background()).Message(), windows.MB_ICONINFORMATION); err != nil {
		os.Exit(1)
	}
}
