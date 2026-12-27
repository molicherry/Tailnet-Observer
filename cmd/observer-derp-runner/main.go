// Command observer-derp-runner polls the co-located independent Manager.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/molicherry/Tailnet-Observer/internal/runner"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ok := true
	report := func(alive bool) {
		if ok == alive {
			return
		}
		ok = alive
		if ok {
			fmt.Fprintln(os.Stderr, "relay management restored")
		} else {
			fmt.Fprintln(os.Stderr, "relay management unavailable; retrying")
		}
	}
	if len(os.Args) != 3 || os.Args[1] != "serve" || runner.Run(ctx, os.Args[2], runner.LocalPull, report) != nil {
		fmt.Fprintln(os.Stderr, "usage: observer-derp-runner serve NODE")
		os.Exit(1)
	}
}
