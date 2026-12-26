//go:build windows || linux

package main

import (
	"fmt"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func consoleReceipt(root string, full bool, notify func(string)) func(string) {
	mode := "Lite"
	if full {
		mode = "Full"
	}
	last := ""
	warned := false
	return func(version string) {
		if !protocol.ValidObserverVersion(version) {
			version = ""
		}
		if version != last {
			if version != "" {
				fmt.Println("Observer server", version)
			} else {
				fmt.Println("Observer server version unconfirmed")
			}
			last = version
		}
		if full && publishReceipt(root, version) != nil && !warned {
			fmt.Println("Local receiver version display unavailable")
			warned = true
		}
		notify(mode + " snapshot acknowledged")
	}
}
