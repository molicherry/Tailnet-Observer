//go:build linux && !android

// Command observer-derp implements the private relay data plane. It has
// neither an HTTP listener nor an arbitrary forwarding destination.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
	"tailscale.com/feature/buildfeatures"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/derpservice"
	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/authinput"
	"github.com/molicherry/Tailnet-Observer/internal/derpipc"
	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

const dir = "/var/lib/observer-derp"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "observer-derp: operation unavailable. Use help for private enrollment and service commands.")
		os.Exit(1)
	}
}
func run(ctx context.Context, args []string) (err error) {
	if len(args) == 1 && args[0] == "help" {
		fmt.Println(`observer-derp login NODE  (hidden Auth Key; dedicated node only)
observer-derp login-web NODE  (private terminal; dedicated node only)
observer-derp serve host|private NODE RUNNER_UID [MANAGER_PIN]
observer-derp probe TAILNET_IP:33433
observer-derp identity host|private NODE
observer-derp identity shared NODE MANAGER_PIN
observer-derp bridge host|private NODE RUNNER_PIN...
observer-derp pull host|private|shared NODE MANAGER_PIN`)
		return nil
	}
	if os.Geteuid() == 0 || buildfeatures.HasLogTail {
		return derpipc.ErrDenied
	}
	for _, key := range []string{"TS_AUTHKEY", "TS_AUTH_KEY", "TS_CONTROL_URL", "TS_CLIENT_ID", "TS_CLIENT_SECRET", "TS_ID_TOKEN", "TS_AUDIENCE", "TSNET_FORCE_LOGIN"} {
		if os.Getenv(key) != "" {
			return derpipc.ErrDenied
		}
	}
	if len(args) == 2 && args[0] == "probe" {
		target, e := netip.ParseAddrPort(args[1])
		if e != nil || target.Port() != derpservice.DefaultPort {
			return derpipc.ErrDenied
		}
		ep := derpservice.Host()
		defer ep.Close()
		result, e := ep.Probe(ctx, target)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	if len(args) == 2 && (args[0] == "login" || args[0] == "login-web") && d.Name(args[1]) {
		f, e := os.Open(dir)
		if e != nil {
			return e
		}
		defer f.Close()
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			return derpipc.ErrDenied
		}
		if _, e := os.Lstat(filepath.Join(dir, "vpn")); !errors.Is(e, os.ErrNotExist) {
			return derpipc.ErrDenied
		}
		if args[0] == "login-web" {
			e = browserLogin(ctx, args[1])
		} else {
			input, readErr := authinput.Read(ctx)
			if readErr != nil {
				return readErr
			}
			defer clear(input)
			e = derpservice.Join(ctx, dir, args[1], input)
		}
		if e != nil {
			return e
		}
		fmt.Println("Private node registered.")
		return nil
	}
	if len(args) < 3 || len(args) > 3+d.MaxNodes || !d.Name(args[2]) {
		return derpipc.ErrDenied
	}
	if args[1] == "shared" {
		if len(args) != 4 || (args[0] != "identity" && args[0] != "pull") {
			return derpipc.ErrDenied
		}
		hub, e := derpservice.ParsePin(args[3])
		if e != nil {
			return derpipc.ErrDenied
		}
		pin, e := derpservice.SharedLink(ctx, dir, args[0], args[2], hub)
		if e == nil && args[0] == "identity" {
			_, e = fmt.Println(pin.String())
		}
		return e
	}
	var runner uint64
	var pins []derpservice.Pin
	var e error
	switch {
	case args[0] == "serve" && (len(args) == 4 || len(args) == 5):
		runner, e = strconv.ParseUint(args[3], 10, 31)
		if e != nil || runner == 0 || runner == uint64(os.Geteuid()) {
			return derpipc.ErrDenied
		}
		if len(args) == 5 {
			hub, parse := derpservice.ParsePin(args[4])
			if parse != nil || hub.Name == args[2] {
				return derpipc.ErrDenied
			}
			pins = append(pins, hub)
		}
	case args[0] == "identity" && len(args) == 3:
	case args[0] == "bridge" && len(args) > 3 || args[0] == "pull" && len(args) == 4:
		for _, s := range args[3:] {
			pin, parse := derpservice.ParsePin(s)
			if parse != nil {
				return derpipc.ErrDenied
			}
			pins = append(pins, pin)
		}
	default:
		return derpipc.ErrDenied
	}
	var ep *derpservice.Endpoint
	switch args[1] {
	case "host":
		ep = derpservice.Host()
	case "private":
		for {
			_, e := os.Lstat(filepath.Join(dir, "vpn", "joined.json"))
			if e == nil {
				break
			}
			if !errors.Is(e, os.ErrNotExist) || args[0] == "identity" {
				return derpipc.ErrDenied
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(3 * time.Second):
			}
		}
		ep, e = derpservice.Joined(ctx, dir, args[2])
		if e != nil {
			return e
		}
	default:
		return derpipc.ErrDenied
	}
	defer func() { err = errors.Join(err, ep.Close()) }()
	if args[0] != "serve" {
		pin, e := ep.Link(ctx, dir, args[0], args[2], pins)
		if e == nil && args[0] == "identity" {
			_, e = fmt.Println(pin.String())
		}
		return e
	}
	service, e := derpservice.New(ctx, ep, args[2], dir, derpservice.DefaultPort)
	if e != nil {
		return e
	}
	if len(pins) == 1 {
		return service.ServeShared(ctx, uint32(runner), pins[0])
	}
	return service.Serve(ctx, uint32(runner))
}

func browserLogin(ctx context.Context, name string) (err error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return derpipc.ErrDenied
	}
	fd, e := unix.Open("/dev/tty", unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if e != nil {
		return derpipc.ErrDenied
	}
	defer func() { err = errors.Join(err, unix.Close(fd)) }()
	return derpservice.JoinBrowser(ctx, dir, name, func(page string) error {
		msg := []byte("Observer DERP approval " + page + "\n")
		defer clear(msg)
		n, e := unix.Write(fd, msg)
		if e != nil || n != len(msg) {
			return derpipc.ErrDenied
		}
		return nil
	})
}
