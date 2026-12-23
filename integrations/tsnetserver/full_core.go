//go:build linux || windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
)

// A fixed read-only LocalAPI on the installed core. No arbitrary URL,
// control writes, external HTTP fallback or local daemon response in errors.
func readLocalCore(ctx context.Context, lc *local.Client, kind string) ([]byte, error) {
	if ctx.Err() != nil || lc == nil || kind != "status" && kind != "observer/full" {
		return nil, full.ErrCore
	}
	addr := "http://local-tailscaled.sock/localapi/v0/" + kind
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, full.ErrCore
	}
	res, err := lc.DoLocalRequest(req)
	if err != nil {
		return nil, full.ErrCore
	}
	data, readErr := io.ReadAll(io.LimitReader(res.Body, protocol.MaxUncompressedBatchBytes+1))
	if res.Body.Close() != nil || readErr != nil || res.StatusCode != http.StatusOK || res.Request == nil || res.Request.URL == nil ||
		res.Request.URL.String() != addr || len(data) > protocol.MaxUncompressedBatchBytes || ctx.Err() != nil {
		clear(data)
		return nil, full.ErrCore
	}
	return data, nil
}

func readFullCore(ctx context.Context, lc *local.Client, node string) (full.Frame, error) {
	data, err := readLocalCore(ctx, lc, "observer/full")
	if err != nil {
		return full.Frame{}, err
	}
	defer clear(data)
	var f full.Frame
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	platform := "linux"
	if windowsFullBuild {
		platform = "windows"
	}
	if dec.Decode(&f) != nil || dec.Decode(new(json.RawMessage)) != io.EOF || !f.ValidOn(node, platform) {
		return full.Frame{}, full.ErrCore
	}
	return f, nil
}

// The systemd service and the container mount the same socket. Do not
// depend on the distribution mapping /var/run to /run.
func installedCollector(full bool) *local.Client {
	lc := new(local.Client)
	if full && runtime.GOOS == "linux" {
		lc.Socket = "/run/tailscale/tailscaled.sock"
		lc.UseSocketOnly = true
	}
	return lc
}

func fullCommand(ctx context.Context, args []string) (result error) {
	if len(args) < 2 || (runtime.GOOS != "linux" && !windowsFullBuild) {
		return errProfile
	}
	if args[0] == "full-inspect" {
		if len(args) != 3 || !ingest.ValidID(args[1]) || !ingest.ValidID(args[2]) ||
			(runtime.GOOS == "linux" && (os.Geteuid() == 0 || os.Geteuid() == 65534 || os.Geteuid() != os.Getuid())) {
			return errProfile
		}
		if err := checkEnvironment(); err != nil {
			return err
		}
		return inspectFull(ctx, args[1], args[2])
	}
	if !localRoot(args[1]) {
		return errProfile
	}
	if args[0] == "full-join" {
		return joinWriter(ctx, args[1], args[2:], true)
	}
	if runtime.GOOS == "linux" && len(args) >= 3 && args[2] == "--session-echo" {
		if err := checkEnvironment(); err != nil {
			return err
		}
		return systemEcho(ctx, args)
	}
	var focus string
	if len(args) == 4 && args[0] == "full-run" && args[2] == "--probe-peer" && ingest.ValidID(args[3]) {
		focus = args[3]
		args = args[:2]
	}
	if len(args) != 2 || (args[0] != "full-run" && args[0] != "full-check" && (args[0] != "lite-core-run" || windowsFullBuild)) {
		return errProfile
	}
	if err := checkEnvironment(); err != nil {
		return err
	}
	root, release, err := clientRoot(ctx, args[1], args[0] != "full-check")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, release()) }()
	if focus != "" && root != args[1] {
		return errors.New("a probe argument cannot be inherited after rebinding. Use passive monitoring")
	}
	handled, err := startAdditional(ctx, root, args[0], false, "", focus)
	if !handled {
		return errProfile
	}
	return err
}

// Compare to the operator's pre-migration identifiers without creating a
// profile, consuming any server credential or changing the VPN state.
func inspectFull(parent context.Context, node, network string) error {
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	lc := installedCollector(true)
	lc.UseSocketOnly = true
	for _, ipv6 := range []bool{false, true} {
		before, err := installedNode(ctx, lc, ipv6)
		if err != nil {
			continue
		}
		if before.id != node || before.tailnet != network {
			return errIdentity
		}
		f, err := readFullCore(ctx, lc, node)
		if err != nil {
			return err
		}
		after, err := installedNode(ctx, lc, ipv6)
		if err != nil || after != before {
			return errIdentity
		}
		_, err = fmt.Printf("Full local identity, Tailnet, kernel interface and core verified. Found %d peers with counters. Server reachability untested.\n", len(f.Peers))
		return err
	}
	return errIdentity
}
