//go:build windows && observer_windows_full

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
	"tailscale.com/paths"
	"tailscale.com/safesocket"
)

// The parent supplies a service/node binding and, only after the native
// enrollment dialog, a private target. We return fixed events.
func desktopFull(parent context.Context) error {
	if err := checkEnvironment(); err != nil {
		return errProfile
	}
	instance, root, ok := windowsfull.DesktopMonitor(parent)
	if !ok {
		return errProfile
	}
	client := desktopLocalReader(instance)
	lookup := func(ctx context.Context, hello windowsfull.MonitorHello) (windowsfull.ReceiverResult, error) {
		return discoverDesktop(ctx, desktopProfiles(root), client, instance, hello)
	}
	run := func(ctx context.Context, hello windowsfull.MonitorHello, target windowsfull.MonitorTarget, report func(string), samples chan<- lite.EchoSample) error {
		return desktopWriter(ctx, desktopProfiles(root), client, instance, hello, target, report, samples)
	}
	if err := monitorSession(parent, os.Stdin, os.Stdout, lookup, run); err != nil {
		return errProfile
	}
	return nil
}

// No implicit profile creation, reader credentials, credentials supplied on
// the command line, public fallback, browser, or VPN control methods.
func monitorProfile(ctx context.Context, root string) (liteCredential, error) {
	if checkLiteDir(root, false) != nil || originalReceiver(ctx, root) != nil {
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
	case "unverified":
		return windowsfull.MonitorUnverified
	case "busy":
		return windowsfull.MonitorBusy
	case "timeout":
		return windowsfull.MonitorTimedOut
	case "unreachable":
		return windowsfull.MonitorOffline
	case "private-storage":
		return windowsfull.MonitorStorage
	case "pending":
		return windowsfull.MonitorPending
	case "approval-retry":
		return windowsfull.MonitorPollDelayed
	case "active":
		return windowsfull.MonitorApproved
	case "buffering":
		return windowsfull.MonitorBuffering
	case "probe-excluded":
		return windowsfull.MonitorProbeExcluded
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

type monitorWorker func(context.Context, windowsfull.MonitorHello, windowsfull.MonitorTarget, func(string), chan<- lite.EchoSample) error
type receiverLookup func(context.Context, windowsfull.MonitorHello) (windowsfull.ReceiverResult, error)

// Only fixed-width native approval, local preference and preview frames
// cross the pipe. Optional numeric previews use a lower priority queue.
func monitorFrame(message string) []byte {
	if data, ok := strings.CutPrefix(message, "startup/"); ok && len(data) == 65 &&
		(data[0] == windowsfull.StartupOn || data[0] == windowsfull.StartupOff || data[0] == windowsfull.StartupAsk) {
		if b, err := hex.DecodeString(data[1:]); err == nil {
			return append([]byte{data[0]}, b...)
		}
	}
	if id, ok := strings.CutPrefix(message, "application/"); ok && ingest.FullCollector(id) {
		b, err := hex.DecodeString(id[3:])
		if err == nil && len(b) == 16 {
			return append([]byte{windowsfull.MonitorApplication}, b...)
		}
	}
	return []byte{monitorEvent(message)}
}

// One writer owns the pending preview. When status and sample channels both
// become ready after the initial non-blocking read, select may return either.
// Keep at most one checked preview and check status again before dispatch.
type monitorOutput struct {
	queue   <-chan []byte
	samples <-chan lite.EchoSample
	paired  bool
	preview []byte
}

func (o *monitorOutput) next() ([]byte, bool) {
	for {
		select {
		case event, ok := <-o.queue:
			return event, ok
		default:
		}
		if o.preview != nil {
			frame := o.preview
			o.preview = nil
			return frame, true
		}
		select {
		case event, ok := <-o.queue:
			return event, ok
		case s, ok := <-o.samples:
			if !ok {
				event, more := <-o.queue
				return event, more
			}
			if s.Second && !o.paired {
				// Only a validated TOF6 request can opt in to a second
				// preview stream. Never relabel it as the first peer.
				continue
			}
			if frame, valid := (windowsfull.EchoResult{At: s.At, Outcome: s.Outcome, RTT: s.RTT}).Frame(); valid {
				if s.Second {
					frame[0] = windowsfull.MonitorSecondEcho
				}
				o.preview = frame
			}
		}
	}
}

// A closed or malformed input cancels the private writer. Unexpected messages
// are never forwarded. No blocking writes in the sampling loop.
func monitorSession(parent context.Context, input io.ReadCloser, output io.Writer, lookup receiverLookup, run monitorWorker) (err error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	type request struct {
		hello    windowsfull.MonitorHello
		target   windowsfull.MonitorTarget
		versions bool
	}
	first := make(chan request, 1)
	readDone := make(chan error, 1)
	go func() {
		defer cancel()
		hello, target, versions, readErr := windowsfull.ReadMonitorSession(input)
		if readErr != nil {
			readDone <- errProfile
			return
		}
		first <- request{hello, target, versions}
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
	var req request
	select {
	case <-ctx.Done():
		return errProfile
	case <-start.C:
		return errProfile
	case req = <-first:
	}
	if ctx.Err() != nil {
		return errProfile
	}
	// One fixed reply, separate from all monitor events and credentials.
	// Discovery must never reach the writer, even if the lookup fails.
	if req.target.Discover {
		if lookup == nil {
			return errProfile
		}
		result, err := lookup(ctx, req.hello)
		if err != nil || ctx.Err() != nil {
			return errProfile
		}
		frame, err := result.Frame()
		if err != nil {
			return errProfile
		}
		if n, err := output.Write(frame); err != nil || n != len(frame) {
			return errProfile
		}
		return ctx.Err()
	}
	queue := make(chan []byte, 16)
	var samples chan lite.EchoSample
	if req.target.EchoResults && req.target.Focus != "" {
		samples = make(chan lite.EchoSample, 4)
	}
	sent := make(chan error, 1)
	go func() {
		frames := monitorOutput{queue: queue, samples: samples, paired: req.target.SecondFocus != ""}
		for {
			event, ok := frames.next()
			if !ok {
				break
			}
			if n, err := output.Write(event); err != nil || n != len(event) {
				cancel()
				sent <- errProfile
				return
			}
		}
		sent <- nil
	}()
	var bad atomic.Bool
	notify := func(message string) {
		event := monitorFrame(message)
		if v, ok := strings.CutPrefix(message, "receipt/"); ok {
			if !req.versions {
				v = ""
			}
			event = windowsfull.ReceiptFrame(v)
		}
		select {
		case queue <- event:
		default:
			bad.Store(true)
		}
		if bad.Load() || event[0] == windowsfull.MonitorUnavailable {
			bad.Store(true)
			cancel()
		}
	}
	err = run(ctx, req.hello, req.target, notify, samples)
	if ctx.Err() == nil {
		switch {
		case errors.Is(err, errDenied):
			notify("denied")
		case errors.Is(err, errDesktopLock):
			notify("busy")
		case errors.Is(err, context.DeadlineExceeded):
			notify("timeout")
		case errors.Is(err, errJoin):
			notify("unreachable")
		case errors.Is(err, errIdentity), errors.Is(err, errTargetChanged):
			notify("unverified")
		case errors.Is(err, errDesktopStore), errors.Is(err, errWriteProfile):
			notify("private-storage")
		}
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
