package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func testInstanceName() string {
	return fmt.Sprintf("ObserverTest-%d-%d", os.Getpid(), time.Now().UnixNano())
}

func TestDesktopWakeHelper(t *testing.T) {
	id := os.Getenv("OBSERVER_TEST_WAKE_TARGET")
	if id == "" {
		return
	}
	if !strings.HasPrefix(id, "ObserverTest-") {
		t.Fatal("unexpected wake test namespace")
	}
	if h, err := claimDesktop(id); h != 0 || err != nil {
		if h != 0 {
			if e := windows.CloseHandle(h); e != nil {
				t.Error(e)
			}
		}
		t.Fatal("second instance became a primary or could not signal", err)
	}
}

func TestDesktopWakeDoesNotWaitForUI(t *testing.T) {
	id := testInstanceName()
	h, err := claimDesktop(id)
	if h == 0 || err != nil {
		t.Fatal("first launch", err)
	}
	defer func() {
		if h != 0 {
			if e := windows.CloseHandle(h); e != nil {
				t.Error(e)
			}
		}
	}()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// No receiver yet. Both children must exit even if the primary has
	// stopped pumping window messages, as can happen during an old update.
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	finished := make(chan error, 2)
	for range 2 {
		go func() {
			child := exec.CommandContext(ctx, self, "-test.run=^TestDesktopWakeHelper$")
			child.Env = append(os.Environ(), "OBSERVER_TEST_WAKE_TARGET="+id)
			finished <- child.Run()
		}()
	}
	if e := errors.Join(<-finished, <-finished); e != nil {
		t.Fatal("secondaries must return before UI resumes", e)
	}
	// Two notifications before the first wait coalesce, then an ordinary
	// later launch can signal again.
	if s, e := windows.WaitForSingleObject(h, 0); e != nil || s != windows.WAIT_OBJECT_0 {
		t.Fatal("lost wakeup", e)
	}
	if s, e := windows.WaitForSingleObject(h, 0); e != nil || s != uint32(windows.WAIT_TIMEOUT) {
		t.Fatal("event did not reset", e)
	}
	if other, e := claimDesktop(id); e != nil || other != 0 {
		t.Fatal("unexpected second launch", e)
	}
	raise := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() { done <- receiveShows(ctx, h, raise) }()
	select {
	case <-ctx.Done():
		t.Fatal("no later show request", <-done)
	case <-raise:
	}
	cancel()
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	select {
	case <-raise:
		t.Fatal("shutdown must not reveal the window")
	default:
	}
	if err := windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	h, err = claimDesktop(id)
	if err != nil || h == 0 {
		t.Fatal("failed to restart after shutdown", err)
	}
}

func TestDesktopWakeConcurrentStart(t *testing.T) {
	id := testInstanceName()
	const count = 16
	var start sync.WaitGroup
	start.Add(1)
	handles := make(chan windows.Handle, count)
	for range count {
		go func() {
			start.Wait()
			h, e := claimDesktop(id)
			if e != nil {
				t.Error("startup collision", e)
			}
			handles <- h
		}()
	}
	start.Done()
	var primary int
	for range count {
		if h := <-handles; h != 0 {
			primary++
			defer func() {
				if err := windows.CloseHandle(h); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	if primary != 1 {
		t.Fatal("concurrent primary count", primary)
	}
	// A slow UI may already have a request waiting. Posting another must
	// never block the receiver.
	raise := make(chan struct{}, 1)
	requestShow(raise)
	requestShow(raise)
	if len(raise) != 1 {
		t.Fatal("requests must coalesce")
	}
}

func TestDesktopWakeLegacyAndObjectCollision(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		id := testInstanceName()
		name := "Local\\TailnetObserver.Show." + id
		if legacy {
			name = "wails-app-" + id + "sim"
		}
		n, e := windows.UTF16PtrFromString(name)
		if e != nil {
			t.Fatal(e)
		}
		m, e := windows.CreateMutex(nil, false, n)
		if e != nil {
			t.Fatal(e)
		}
		h, err := claimDesktop(id)
		if e := windows.CloseHandle(m); e != nil {
			t.Fatal(e)
		}
		if h != 0 || err == nil || errors.Is(err, errOlderInstance) != legacy {
			t.Fatal("must refuse legacy or unexpected named object", legacy, err)
		}
		// The failed start must not hold any event after the older app ends.
		h, err = claimDesktop(id)
		if err != nil || h == 0 {
			t.Fatal("stale instance gate", err)
		}
		if err := windows.CloseHandle(h); err != nil {
			t.Fatal(err)
		}
	}
}
