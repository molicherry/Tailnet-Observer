// Command observer-cli checks local Lite readiness without reading credentials.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, lite.Doctor)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out io.Writer, check func(context.Context) lite.LocalReport) int {
	if len(args) < 1 || len(args) > 2 || (args[0] != "doctor" && args[0] != "status") || (len(args) == 2 && args[1] != "--json") {
		if _, err := fmt.Fprintln(out, "usage: observer-cli doctor|status [--json]"); err != nil {
			return 1
		}
		if len(args) == 1 && args[0] == "--help" {
			return 0
		}
		return 2
	}
	r := check(ctx)
	if len(args) == 2 {
		if err := json.NewEncoder(out).Encode(r); err != nil {
			return 1
		}
	} else {
		if _, err := fmt.Fprintf(out, "Local Tailscale: %s. %s\n", r.State, r.Advice); err != nil {
			return 1
		}
		if r.Visible != nil && r.Active != nil && r.Observed != nil && r.Expired != nil {
			magic := "unknown"
			if r.MagicDNS != nil {
				magic = fmt.Sprint(*r.MagicDNS)
			}
			if _, err := fmt.Fprintf(out, "IPv4 %t, IPv6 %t, MagicDNS %s. Visible peers %d, expired keys %d, active links %d, observed paths %d.\n", r.IPv4, r.IPv6, magic, *r.Visible, *r.Expired, *r.Active, *r.Observed); err != nil {
				return 1
			}
		}
	}
	if r.State != "ready" {
		return 1
	}
	return 0
}
