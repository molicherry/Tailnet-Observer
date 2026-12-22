//go:build windows && amd64

package main

import (
	"bytes"
	"testing"
)

func TestRejectIncompatibleDesktopAssets(t *testing.T) {
	old := []byte("monitor-configure monitor-compare observer:tray monitor-probe monitor-passive")
	if hasDesktopFeatures(old) {
		t.Fatal("old UI accepted")
	}
	js := append(old, []byte(" connections handshake transfers rttMs canPassive account-switch file-send file-receive drive-list drive-share drive-start drive-stop drive-unshare")...)
	if !hasDesktopFeatures(js) {
		t.Fatal("current actions missing")
	}
	for _, feature := range bytes.Fields(js) {
		if hasDesktopFeatures(bytes.ReplaceAll(js, feature, nil)) {
			t.Fatal("missing desktop feature", string(feature))
		}
	}
}
