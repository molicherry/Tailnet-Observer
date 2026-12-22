// Command observer-agent-full exposes the G04 Windows service host prototype.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

const usage = "usage: observer-agent-full <doctor|service>"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	if len(args) == 1 {
		switch args[0] {
		case "--help", "-h":
			fmt.Fprintln(out, usage)
			return 0
		case "doctor":
			report, err := windowsfull.Inspect(ctx)
			if err != nil {
				fmt.Fprintln(errOut, err)
				return 1
			}
			if err := json.NewEncoder(out).Encode(report); err != nil {
				fmt.Fprintln(errOut, "cannot write self-check report")
				return 1
			}
			if !report.Ready {
				return 3
			}
			return 0
		case "service":
			if err := windowsfull.RunService(ctx); err != nil {
				fmt.Fprintln(errOut, err)
				return 1
			}
			return 0
		}
	}
	fmt.Fprintln(errOut, usage)
	return 2
}
