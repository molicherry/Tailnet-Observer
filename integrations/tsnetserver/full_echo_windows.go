package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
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

// A deny file has no configuration or contents to trust. An error other
// than absence also disables both focus and one-shot checks.
func packetChecksAllowed() bool {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil || !filepath.IsAbs(dir) {
		return false
	}
	_, err = os.Lstat(filepath.Join(dir, "Tailnet Observer", "no-probes"))
	return errors.Is(err, os.ErrNotExist)
}

// IP_OPTION_INFORMATION32 is used by IcmpSendEcho2Ex on Windows x64. No
// record route options or pointers. Zero padding also covers 64-bit layout.
type echoOptions struct {
	ttl, tos, flags, length byte
	reserved                [3]uint32
}

func echoPolicy(df bool) *echoOptions {
	if !df {
		return nil
	}
	return &echoOptions{ttl: 64, flags: 2} // IP_FLAG_DF
}

// Source-bound synchronous IPv4 echo. The OS owns the handle only within
// this worker. The call has a hard 1.8 second bound and never blocks sampling.
func sendSizeEcho(ctx context.Context, p echoPair, size int, df bool) (rtt time.Duration, err error) {
	if !allowedSize(size, df) || !p.src.Is4() || !p.dst.Is4() || !packetChecksAllowed() {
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
	data := make([]byte, size-28)
	rand.Read(data)
	opts := echoPolicy(df)
	var reply [192]uint64
	if !packetChecksAllowed() {
		return 0, errPinnedRoute
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	start := time.Now()
	n, _, callErr := sendEcho.Call(h, 0, 0, 0, echoIPv4(p.src.As4()), echoIPv4(p.dst.As4()),
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(opts)), uintptr(unsafe.Pointer(&reply[0])), unsafe.Sizeof(reply), uintptr(echoWait/time.Millisecond))
	elapsed := time.Since(start)
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if after, e := pinnedIndex(p.src, p.dst); e != nil || index != after {
		return 0, errPinnedRoute
	}
	// Only the Windows IP_REQ_TIMED_OUT status is loss. Local setup errors,
	// unreachable returns, permission errors and canceled calls are excluded.
	return classifyReply(p.dst.As4(), n, callErr, &reply, data, df, elapsed)
}

func classifyReply(dst [4]byte, n uintptr, callErr error, reply *[192]uint64, data []byte, df bool, elapsed time.Duration) (time.Duration, error) {
	if df && (n == 0 && errors.Is(callErr, windows.Errno(11009)) || n == 1 && reply[0]>>32 == 11009) {
		return 0, errInnerSize
	}
	if n == 0 && errors.Is(callErr, windows.Errno(11010)) {
		return 0, lite.ErrEchoTimeout
	}
	// First eight bytes of ICMP_ECHO_REPLY are Address and Status.
	if n != 1 || reply[0]>>32 != 0 || uintptr(uint32(reply[0])) != echoIPv4(dst) || uint16(reply[1]>>32) != uint16(len(data)) {
		return 0, errPinnedRoute
	}
	// Never follow an OS-returned pointer. Look only inside our own
	// fixed reply buffer for the complete random echo challenge.
	if df && (!allowedSize(len(data)+28, df) || !bytes.Contains(unsafe.Slice((*byte)(unsafe.Pointer(&reply[0])), int(unsafe.Sizeof(*reply)))[16:], data)) {
		return 0, errPinnedRoute
	}
	return elapsed, nil
}
