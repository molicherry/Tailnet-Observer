//go:build integration && resourcelab && linux

package phase3_test

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	nativeTimeout = syscall.ETIMEDOUT
	timeoutLabel  = "os_timeout"
)

// Query only this test process. The second statm field is resident
// pages at the checkpoint. Do not substitute the peak from getrusage.
func measure(t *testing.T) reading {
	t.Helper()
	data, err := os.ReadFile("/proc/self/statm")
	fields := strings.Fields(string(data))
	if err != nil || len(fields) < 2 {
		t.Fatal("working set unavailable")
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil || pages == 0 {
		t.Fatal("working set unavailable")
	}
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal("process times unavailable")
	}
	return reading{
		at:  time.Now(),
		cpu: time.Duration(usage.Utime.Nano()) + time.Duration(usage.Stime.Nano()),
		rss: pages * uint64(os.Getpagesize()),
	}
}
