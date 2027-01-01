package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/guardtcp"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"golang.org/x/sys/unix"
)

func init() { busyBoxWriter = supervisedWriter }

func supervisedWriter(parent context.Context, args []string) (result error) {
	if len(args) < 2 {
		return errProfile
	}
	dir := "/var/lib/observer-busybox-writers/"
	run, ok := strings.CutPrefix(args[1], dir)
	if !ok || len(run) != 32 || strings.Trim(run, "0123456789abcdef") != "" {
		return errProfile
	}
	command := ""
	expected := "/opt/observer-busybox/observer-agent-full"
	switch {
	case args[0] == "busybox-proof" && (len(args) == 5 || len(args) == 7):
		expected = "/opt/.observer-busybox.monitor/observer-agent-full"
		command = "proof"
	case args[0] == "busybox-join" && (len(args) == 5 || len(args) == 7):
		command = "full-join"
	case args[0] == "busybox-run" && len(args) == 2:
		command = "full-run"
	default:
		return errProfile
	}
	path, err := os.Executable()
	nnp, e := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil || path != expected || e != nil || nnp != 1 {
		return errProfile
	}
	client, err := guardtcp.Inherited()
	if err != nil {
		return errPinnedRoute
	}
	defer func() {
		if err := client.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			result = errors.Join(result, errPinnedRoute)
		}
	}()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	open := applianceDial(func(ctx context.Context, src netip.Addr, dst netip.AddrPort) (net.Conn, error) {
		c, err := client.Open(ctx, src, dst)
		if errors.Is(err, guardtcp.ErrUnreachable) {
			return nil, sdk.ErrTailnetUnreachable
		}
		if err != nil {
			// A broken channel may contain a late descriptor. Leave the durable
			// queue to the next supervised instance. Never try a system dial.
			cancel()
			return nil, errPinnedRoute
		}
		return c, nil
	})
	ctx = context.WithValue(ctx, applianceOpener{}, open)
	if command == "proof" {
		return proveAppliance(ctx, args[1], args[2:])
	}
	return fullCommand(ctx, append([]string{command}, args[1:]...))
}

// Run the same anonymous challenge as a first join, before replacing a
// running guard. Never create a profile, enqueue a frame or call /request.
// The only information returned to the parent is a fixed stage name.
func proveAppliance(parent context.Context, root string, args []string) (result error) {
	stage := "profile"
	defer func() {
		_, err := fmt.Fprintln(os.Stdout, stage)
		result = errors.Join(result, err)
	}()
	if !serviceAccount() || !publicClientRoot(root) || checkEnvironment() != nil {
		return errProfile
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		if err != nil || checkLiteDir(root, false) != nil {
			return errProfile
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			return errProfile
		}
	}
	stage = "target"
	target, err := parseJoin(args)
	if err != nil {
		return errProfile
	}
	target.full = true
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
	defer cancel()
	lc := installedCollector(true)
	stage = "node"
	src, err := boundInstalledNode(ctx, lc, target.ip.Is6(), proofTailnet(target.ns.TailnetID))
	if err != nil {
		return errIdentity
	}
	stage = "core"
	if _, err := readFullCore(ctx, lc, src.id); err != nil {
		return errIdentity
	}
	stage = "policy"
	c, err := newWriter(target, src)
	if err != nil {
		return errIdentity
	}
	policy, err := collectorPolicy(ctx, lc, c)
	if err != nil {
		return errIdentity
	}
	stage = "receiver"
	if err := policy.VerifyTailnetPeer(ctx, c.ServerIP, c.Namespace.ServerNodeID); err != nil {
		return errIdentity
	}
	stage = "verified"
	return nil
}
