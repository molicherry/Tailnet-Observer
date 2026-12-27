// Command observer-derp-manager mediates local Server draft requests and
// authenticated runner reports. The operator has a distinct private socket.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/manager"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if !run(ctx, os.Args[1:]) {
		fmt.Fprintln(os.Stderr, "DERP manager refused the request. Use status, approve|reject|commit ID DIGEST or serve SERVER_UID RUNNER_UID NODE.")
		os.Exit(1)
	}
}
func run(ctx context.Context, args []string) bool {
	if (len(args) == 4 || len(args) == 5) && args[0] == "serve" {
		server, e := manager.UID(args[1])
		if e != nil {
			return false
		}
		runner, e := manager.UID(args[2])
		if e != nil {
			return false
		}
		var bridge uint32
		if len(args) == 5 {
			bridge, e = manager.UID(args[4])
			if e != nil {
				return false
			}
		}
		m, e := manager.Open("/var/lib/observer-manager/control.json")
		return e == nil && manager.Serve(ctx, m, server, runner, args[3], bridge) == nil
	}
	call, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	v, e := manager.Command(call, args)
	if e != nil {
		return false
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v) == nil
}
