package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"golang.org/x/sys/windows"
)

var (
	echoAPI    = windows.NewLazySystemDLL("iphlpapi.dll")
	createEcho = echoAPI.NewProc("IcmpCreateFile")
	closeEcho  = echoAPI.NewProc("IcmpCloseHandle")
	sendEcho   = echoAPI.NewProc("IcmpSendEcho2Ex")
)

func echoIPv4(addr [4]byte) uintptr { return uintptr(binary.LittleEndian.Uint32(addr[:])) }

// Source-bound synchronous IPv4 echo. The OS owns the handle only within
// this worker. The call has a hard 1.8 second bound and never blocks sampling.
func sendPinnedEcho(ctx context.Context, p echoPair) (rtt time.Duration, err error) {
	if !p.src.Is4() || !p.dst.Is4() {
		return 0, errPinnedRoute
	}
	index, err := pinnedIndex(p.src, p.dst)
	if err != nil || createEcho.Find() != nil || closeEcho.Find() != nil || sendEcho.Find() != nil {
		return 0, errPinnedRoute
	}
	h, _, _ := createEcho.Call()
	if h == uintptr(windows.InvalidHandle) || h == 0 {
		return 0, errPinnedRoute
	}
	defer func() {
		if ok, _, _ := closeEcho.Call(h); ok == 0 {
			rtt, err = 0, errPinnedRoute
		}
	}()
	var data [16]byte
	rand.Read(data[:])
	var reply [64]uint64
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	start := time.Now()
	n, _, callErr := sendEcho.Call(h, 0, 0, 0, echoIPv4(p.src.As4()), echoIPv4(p.dst.As4()),
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0, uintptr(unsafe.Pointer(&reply[0])), unsafe.Sizeof(reply), uintptr(echoWait/time.Millisecond))
	elapsed := time.Since(start)
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if after, e := pinnedIndex(p.src, p.dst); e != nil || index != after {
		return 0, errPinnedRoute
	}
	// Only the Windows IP_REQ_TIMED_OUT status is loss. Local setup errors,
	// unreachable returns, permission errors and canceled calls are excluded.
	if n == 0 && errors.Is(callErr, windows.Errno(11010)) {
		return 0, lite.ErrEchoTimeout
	}
	// First eight bytes of ICMP_ECHO_REPLY are Address and Status.
	if n != 1 || reply[0]>>32 != 0 || uintptr(uint32(reply[0])) != echoIPv4(p.dst.As4()) || uint16(reply[1]>>32) != uint16(len(data)) {
		return 0, errPinnedRoute
	}
	return elapsed, nil
}
