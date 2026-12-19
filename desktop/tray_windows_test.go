package main

import (
	"context"
	"errors"
	"testing"
	"unsafe"
)

func TestTrayEvents(t *testing.T) {
	for v, want := range map[uintptr]trayAction{
		1<<16 | ninSelect: trayShow, 1<<16 | ninKeySelect: trayShow, 1<<16 | wmContextMenu: trayMenu,
		2<<16 | ninSelect: trayNone, ninSelect: trayNone, 1<<16 | wmClose: trayNone, 1<<16 | 0x202: trayNone,
	} {
		if selection(v) != want {
			t.Errorf("event %x", v)
		}
	}
	mask, pixels := logo()
	if mask[0]&0x80 == 0 || pixels[3] != 0 || pixels[(16*32+16)*4+3] != 255 {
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
