//go:build integration && resourcelab && windows

package phase3_test

import (
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	nativeTimeout = windows.WSAETIMEDOUT
	timeoutLabel  = "wsa_timeout"
)

var memoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

// PROCESS_MEMORY_COUNTERS includes the peak and the current working set.
// Only report the current value. Query the caller's own process exclusively.
func measure(t *testing.T) reading {
	t.Helper()
	var m struct {
		size, faults     uint32
		peak, working    uintptr
		quotaAndPagefile [6]uintptr
	}
	m.size = uint32(unsafe.Sizeof(m))
	self := windows.CurrentProcess()
	ok, _, err := memoryInfo.Call(uintptr(self), uintptr(unsafe.Pointer(&m)), uintptr(m.size))
	if ok == 0 || m.working == 0 {
		t.Fatal("working set unavailable", err)
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(self, &created, &exited, &kernel, &user); err != nil {
		t.Fatal("process times", err)
	}
	ticks := func(f windows.Filetime) time.Duration {
		return time.Duration(uint64(f.HighDateTime)<<32|uint64(f.LowDateTime)) * 100 * time.Nanosecond
	}
	return reading{time.Now(), ticks(kernel) + ticks(user), uint64(m.working)}
}
