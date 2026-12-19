//go:build windows && observer_windows_full

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
	"tailscale.com/paths"
	"tailscale.com/safesocket"
)

// The inherited handles have only two roles. The parent supplies one
// service/node binding and keeps the input open. We return fixed events.
func desktopFull(parent context.Context) error {
	if err := checkEnvironment(); err != nil {
		return errProfile
	}
	instance, root, ok := windowsfull.DesktopMonitor(parent)
	if !ok {
		return errProfile
	}
	client := desktopLocalReader(instance)
	run := func(ctx context.Context, hello windowsfull.MonitorHello, report func(string)) error {
		c, err := monitorProfile(ctx, root)
		if err != nil {
			report("no-profile")
			return errProfile
		}
		expected, ok := instance.MonitorBinding(c.Namespace.LocalNodeID)
		if !ok || expected != hello {
			return errIdentity
		}
		check, cancel := context.WithTimeout(ctx, 12*time.Second)
		identity, err := installedNode(check, client, c.LocalIP.Is6())
		if err == nil && c.matches(identity) {
			_, err = readFullCore(check, client, identity.id)
		} else {
			err = errIdentity
		}
		cancel()
		if err != nil || ctx.Err() != nil {
			return errIdentity
		}
		return runWriter(ctx, root, client, c, "", false, report)
	}
	if err := monitorSession(parent, os.Stdin, os.Stdout, run); err != nil {
		return errProfile
	}
	return nil
}

// No implicit profile creation, reader credentials, credentials supplied on
// the command line, public fallback, browser, or VPN control methods.
func monitorProfile(ctx context.Context, root string) (liteCredential, error) {
	if checkLiteDir(root, false) != nil {
		return liteCredential{}, errProfile
	}
	ok, err := writerDirectory(root)
	if err != nil || !ok {
		return liteCredential{}, errProfile
	}
	c, err := loadWriter(ctx, root)
	if err != nil || !ingest.FullCollector(c.AgentID) {
		return liteCredential{}, errProfile
	}
	return c, nil
}

func desktopLocalReader(instance windowsfull.Installation) *local.Client {
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		socket := paths.DefaultTailscaledSocket()
		if network != "tcp" || addr != "local-tailscaled.sock:80" || !paths.IsWindowsProtectedPipe(socket) {
			return nil, errIdentity
		}
		c, err := safesocket.ConnectContext(ctx, socket)
		if err != nil {
			return nil, errIdentity
		}
		handle, ok := c.(interface{ Fd() uintptr })
		if !ok || !instance.OwnsPipe(ctx, windows.Handle(handle.Fd())) {
			return nil, errors.Join(errIdentity, c.Close())
		}
		return c, nil
	}
	return &local.Client{Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}, UseSocketOnly: true, OmitAuth: true}
}

func monitorEvent(message string) byte {
	switch message {
	case "no-profile":
		return windowsfull.MonitorNoProfile
	case "pending":
		return windowsfull.MonitorPending
	case "active":
		return windowsfull.MonitorApproved
	case "buffering":
		return windowsfull.MonitorBuffering
	case "Full snapshot acknowledged":
		return windowsfull.MonitorAcknowledged
	case "Full delivery delayed: pending snapshots retained":
		return windowsfull.MonitorDelayed
	case "Full sampling gap: local status or identity unavailable", "Full sampling gap: missed, expired or evicted snapshots":
		return windowsfull.MonitorGap
	case "Full delivery paused: binding or idempotency conflict", "Full delivery paused: request rejected":
		return windowsfull.MonitorPaused
	case "denied", "Full delivery paused: authorization rejected":
		return windowsfull.MonitorDenied
	default:
		return windowsfull.MonitorUnavailable
	}
}

type monitorWorker func(context.Context, windowsfull.MonitorHello, func(string)) error

// A closed or malformed input cancels the private writer. Unexpected messages
// are never forwarded. No blocking writes in the sampling loop.
func monitorSession(parent context.Context, input io.ReadCloser, output io.Writer, run monitorWorker) (err error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	first := make(chan windowsfull.MonitorHello, 1)
	readDone := make(chan error, 1)
	go func() {
		defer cancel()
		var hello windowsfull.MonitorHello
		if _, readErr := io.ReadFull(input, hello[:]); readErr != nil || string(hello[:4]) != "TOF1" {
			readDone <- errProfile
			return
		}
		first <- hello
		var extra [1]byte
		n, readErr := input.Read(extra[:])
		if n != 0 || (!errors.Is(readErr, io.EOF) && ctx.Err() == nil) {
			readDone <- errProfile
			return
		}
		readDone <- nil
	}()
	defer func() {
		cancel()
		// The input belongs only to this worker. Closing it releases a
		// pending read when a local preflight fails before the parent stops.
		err = errors.Join(err, input.Close(), <-readDone)
	}()
	start := time.NewTimer(10 * time.Second)
	defer start.Stop()
	var hello windowsfull.MonitorHello
	select {
	case <-ctx.Done():
		return errProfile
	case <-start.C:
		return errProfile
	case hello = <-first:
	}
	if ctx.Err() != nil {
		return errProfile
	}
	queue := make(chan byte, 16)
	sent := make(chan error, 1)
	go func() {
		for event := range queue {
			if n, err := output.Write([]byte{event}); err != nil || n != 1 {
				cancel()
				sent <- errProfile
				return
			}
		}
		sent <- nil
	}()
	var bad atomic.Bool
	notify := func(message string) {
		event := monitorEvent(message)
		select {
		case queue <- event:
		default:
			bad.Store(true)
		}
		if bad.Load() || event == windowsfull.MonitorUnavailable {
			bad.Store(true)
			cancel()
		}
	}
	err = run(ctx, hello, notify)
	if errors.Is(err, errDenied) {
		notify("denied")
	}
	close(queue)
	if writeErr := <-sent; writeErr != nil || bad.Load() {
		return errProfile
	}
	if err == context.Canceled && ctx.Err() != nil {
		return nil
	}
	return err
}
