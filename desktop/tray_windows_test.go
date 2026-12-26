package main

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"testing"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/branding"
)

func TestWithoutTrayKeepsSecondLaunchReachable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	raise := make(chan struct{}, 1)
	calls := 0
	withoutTray(ctx, raise, func() {
		calls++
		if calls < 3 {
			raise <- struct{}{}
		} else {
			cancel()
		}
	})
	if calls != 3 || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("window must remain reachable after icon loss", calls)
	}
	withoutTray(ctx, raise, func() { t.Fatal("show after shutdown") })
}

func TestTrayEvents(t *testing.T) {
	for v, want := range map[uintptr]trayAction{
		1<<16 | ninSelect: trayShow, 1<<16 | ninKeySelect: trayShow, 1<<16 | wmContextMenu: trayMenu,
		2<<16 | ninSelect: trayNone, ninSelect: trayNone, 1<<16 | wmClose: trayNone, 1<<16 | 0x202: trayNone,
	} {
		if selection(v) != want {
			t.Errorf("event %x", v)
		}
	}
	img, err := png.Decode(bytes.NewReader(branding.PNG(32)))
	if err != nil || img.Bounds().Dx() != 32 || img.Bounds().Dy() != 32 {
		t.Fatal("tray icon size")
	}
	_, _, _, edge := img.At(0, 0).RGBA()
	_, _, _, center := img.At(16, 16).RGBA()
	if edge != 0 || center != 65535 {
		t.Fatal("tray image mask")
	}
	if unsafe.Sizeof(uintptr(0)) == 8 && (unsafe.Sizeof(notifyData{}) != 976 || unsafe.Sizeof(windowMessage{}) != 48 || unsafe.Sizeof(windowClass{}) != 80) {
		t.Fatalf("unexpected 64-bit layout %d/%d/%d", unsafe.Sizeof(notifyData{}), unsafe.Sizeof(windowMessage{}), unsafe.Sizeof(windowClass{}))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runTray(ctx, nil, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("started canceled tray")
	}
}
