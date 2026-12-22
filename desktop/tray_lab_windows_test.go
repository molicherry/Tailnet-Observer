//go:build integration && desktoplab

package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Exercise a real hidden Win32 window and message queue. The notification
// area attachment is replaced by a test callback so no user icon, Wails
// window, tray menu or service change is produced by the test.
func TestTrayWindowLifecycle(t *testing.T) {
	for _, mode := range []string{"detach", "restore", "restore_fails", "startup_fails", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			var attached, detached, shown int
			err := runTray(ctx, func(a trayAction) {
				if a == trayShow {
					shown++
				} else {
					t.Errorf("unexpected action %v", a)
				}
			}, func(n *notifyData) bool {
				attached++
				if n.Hwnd == 0 || n.Icon == 0 || n.ID != 1 || n.Message != notifyMessage {
					t.Error("incomplete notification")
					return false
				}
				if mode == "startup_fails" || mode == "restore_fails" && attached == 2 {
					return false
				}
				if mode == "cancel" {
					cancel()
					return true
				}
				if attached == 1 && (mode == "restore" || mode == "restore_fails") {
					post.Call(n.Hwnd, uintptr(taskbarCreated.Load()), 0, 0)
					return true
				}
				post.Call(n.Hwnd, notifyMessage, 0, 1<<16|ninKeySelect)
				post.Call(n.Hwnd, wmClose, 0, 0)
				return true
			}, func(n *notifyData) { detached++ })
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatal("notification loop did not stop")
			}
			expectA, expectD, expectS := 1, 1, 1
			if mode == "restore" || mode == "restore_fails" {
				expectA = 2
			}
			if mode == "startup_fails" {
				expectD = 0
			}
			if mode == "cancel" || mode == "startup_fails" || mode == "restore_fails" {
				expectS = 0
			}
			if attached != expectA || detached != expectD || shown != expectS {
				t.Fatalf("attach/detach/show: %d/%d/%d", attached, detached, shown)
			}
			if (mode == "startup_fails" || mode == "restore_fails") != errors.Is(err, errTray) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
