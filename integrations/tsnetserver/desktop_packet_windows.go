//go:build windows && observer_windows_full

package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

var peekGrant = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekNamedPipe")

// There is a single reader, no overlapping reads. Peek instead of waiting
// forever for an EOF or trusting the parent to signal a second time.
func availableGrant(input *os.File) (int, bool) {
	if input == nil || peekGrant.Find() != nil {
		return 0, false
	}
	var n uint32
	result, _, _ := peekGrant.Call(input.Fd(), 0, 0, 0, uintptr(unsafe.Pointer(&n)), 0)
	return int(n), result != 0
}

func desktopPacketGrant(ctx context.Context, input *os.File) (windowsfull.PacketGrant, bool) {
	return readDesktopGrant(ctx, input, windowsfull.PacketGrantSize, windowsfull.ReadPacketGrant)
}

func readDesktopGrant[T any](ctx context.Context, input *os.File, size int, read func(io.Reader) (T, error)) (T, bool) {
	var none T
	wait, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for wait.Err() == nil {
		n, ok := availableGrant(input)
		if !ok || n > size {
			return none, false
		}
		if n == size {
			g, err := read(input)
			left, alive := availableGrant(input)
			if err != nil || !alive || left != 0 || wait.Err() != nil {
				return none, false
			}
			return g, true
		}
		select {
		case <-tick.C:
		case <-wait.Done():
			return none, false
		}
	}
	return none, false
}

func desktopPermit(call context.Context) bool {
	n, ok := availableGrant(os.Stdin)
	return ok && n == 0 && call.Err() == nil && packetChecksAllowed()
}

func desktopPacket(parent context.Context) error {
	if checkEnvironment() != nil {
		return errProfile
	}
	ctx, cancel := context.WithTimeout(parent, 14*time.Second)
	defer cancel()
	instance, root, ok := windowsfull.DesktopMonitor(ctx)
	if !ok {
		return errProfile
	}
	g, ok := desktopPacketGrant(ctx, os.Stdin)
	if !ok {
		return errProfile
	}
	report := desktopPacketRun(ctx, instance, desktopProfiles(root), g, desktopPermit)
	if !report.Valid(g.SystemDNS) || json.NewEncoder(os.Stdout).Encode(report) != nil {
		return errProfile
	}
	return nil
}

// A one-shot reader must not acquire the ongoing writer lock, select a
// different enrollment or create a profile. Recheck the same protected
// selection and writer through completion. No token crosses an IPC boundary.
func packetProfile(ctx context.Context, store desktopStore) (desktopChoice, liteCredential, bool) {
	if checkLiteDir(store.base, false) != nil {
		return desktopChoice{}, liteCredential{}, false
	}
	choice, e := store.current(ctx)
	if e != nil {
		return desktopChoice{}, liteCredential{}, false
	}
	c, e := monitorProfile(ctx, choice.root)
	c.Token = ""
	if e != nil || choice.key != "" && choice.key != credentialKey(c) || ctx.Err() != nil {
		return desktopChoice{}, liteCredential{}, false
	}
	return choice, c, true
}

func desktopPacketRun(parent context.Context, instance windowsfull.Installation, store desktopStore, g windowsfull.PacketGrant, permit func(context.Context) bool) linkcheck.Report {
	if permit == nil || !permit(parent) {
		return linkcheck.Refused(linkcheck.Disabled)
	}
	ctx, cancel := watchLocalGrant(parent, permit)
	defer cancel()
	rejected := linkcheck.Refused(linkcheck.Unavailable)
	initial, c, ok := packetProfile(ctx, store)
	if !ok {
		return rejected
	}
	hello, ok := instance.MonitorBinding(c.Namespace.LocalNodeID)
	if !ok || hello != g.Binding || g.Witness == [32]byte{} {
		return rejected
	}
	q := packetRequest{node: g.Peer, ip: g.Address, witness: g.Witness, dns: g.SystemDNS}
	return runPacketCheck(ctx, initial.root, desktopLocalReader(instance), c, q, sameLocalSelection(store, initial, c, permit))
}

func sameLocalSelection(store desktopStore, initial desktopChoice, c liteCredential, permit func(context.Context) bool) func(context.Context) bool {
	return func(call context.Context) bool {
		if !permit(call) {
			return false
		}
		choice, now, ok := packetProfile(call, store)
		return ok && choice == initial && now.AgentID == c.AgentID && now.Namespace == c.Namespace && now.ServerIP == c.ServerIP && now.LocalIP == c.LocalIP && permit(call)
	}
}
