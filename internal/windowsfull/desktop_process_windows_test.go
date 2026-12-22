package windowsfull

import (
	"context"
	"os"
	"sync"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestServiceProcessEvidence(t *testing.T) {
	const row = int(unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{}))
	table := func() ([]byte, *windows.SYSTEM_PROCESS_INFORMATION, *windows.SYSTEM_PROCESS_INFORMATION) {
		entries := new([2]windows.SYSTEM_PROCESS_INFORMATION)
		a, c := &entries[0], &entries[1]
		b := unsafe.Slice((*byte)(unsafe.Pointer(entries)), row*2)
		a.UniqueProcessID, a.InheritedFromUniqueProcessID, a.CreateTime = 25, 6, 130000000000000000
		a.NextEntryOffset, a.NumberOfThreads, a.HandleCount = uint32(row), 2, 5
		c.UniqueProcessID, c.InheritedFromUniqueProcessID, c.CreateTime = 27, 25, a.CreateTime+55000
		c.NumberOfThreads, c.HandleCount = 1, 3
		return b, a, c
	}
	b, _, _ := table()
	p, ok := processPair(b, 25, 27)
	if !ok || p.peer.parent != 25 || p.owner.parent != 6 || p.owner.started.Nanoseconds() >= p.peer.started.Nanoseconds() {
		t.Fatal("invalid system process pair")
	}
	if s, ok := processPair(b, 25, 25); !ok || s.owner != p.owner || s.peer != s.owner {
		t.Fatal("SCM process rejected")
	}
	for _, ids := range [][2]uint32{{27, 25}, {0, 25}, {25, 0}, {25, 21}, {21, 27}, {26, 26}} {
		if _, ok := processPair(b, ids[0], ids[1]); ok {
			t.Fatal("wrong instance accepted")
		}
	}
	for end := 0; end < len(b); end++ {
		if _, ok := processPair(b[:end], 25, 27); ok {
			t.Fatal("truncated table accepted")
		}
	}
	for _, which := range []string{"session", "stopped", "closed", "uninitialized", "orphan", "old", "missing", "misaligned", "oversize", "short", "duplicate"} {
		b, a, c := table()
		switch which {
		case "session":
			c.SessionID = 1
		case "stopped":
			a.NumberOfThreads = 0
		case "closed":
			c.HandleCount = 0
		case "uninitialized":
			a.CreateTime = 0
		case "orphan":
			c.InheritedFromUniqueProcessID++
		case "old":
			c.CreateTime = a.CreateTime - 1
		case "missing":
			a.NextEntryOffset = 0
		case "misaligned":
			a.NextEntryOffset++
			b = append(b, 0)
		case "oversize":
			a.NextEntryOffset = ^uint32(0)
		case "short":
			a.NextEntryOffset = 4
		case "duplicate":
			c.UniqueProcessID = a.UniqueProcessID
		}
		if _, ok := processPair(b, 25, 27); ok {
			t.Fatal("invalid process identity accepted", which)
		}
	}
}

func TestDesktopSystemImageEvidence(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pid := windows.GetCurrentProcessId()
	if _, ok := serviceImagePair(ctx, exe, pid, pid); ok {
		t.Fatal("canceled observation")
	}
	if _, ok := serviceImagePair(t.Context(), exe, 0, pid); ok {
		t.Fatal("empty supervisor")
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(pid, &session); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if systemImage(pid, exe) {
				t.Error("DOS path treated as native identity")
			}
			if pair, ok := serviceImagePair(t.Context(), exe, pid, pid); ok && (session != 0 || pair.owner != pair.peer) {
				t.Error("non-service accepted")
			}
		})
	}
	wg.Wait()
}
