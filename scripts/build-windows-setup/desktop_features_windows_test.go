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
	if hasDesktopFeatures(js) {
		t.Fatal("single scrolling document accepted")
	}
	js = append(js, []byte(" data-page help-topics device-summary traffic-summary")...)
	if hasDesktopFeatures(js) {
		t.Fatal("UI missing the local machine label accepted")
	}
	js = append(js, []byte(" localName")...)
	if hasDesktopFeatures(js) {
		t.Fatal("UI without overview and per-peer quality readings accepted")
	}
	js = append(js, []byte(" quality-reading quality-line quality-detail")...)
	if hasDesktopFeatures(js) {
		t.Fatal("UI without the path timeline and first-direct classification accepted")
	}
	js = append(js, []byte(" switch-count minute-info path.first path.direct")...)
	if hasDesktopFeatures(js) {
		t.Fatal("UI predating receiver discovery accepted")
	}
	js = append(js, []byte(" monitor-start receiver-check")...)
	if hasDesktopFeatures(js) {
		t.Fatal("UI predating background collector accepted")
	}
	js = append(js, []byte(" background-enable background-compare background-pause background-resume background-remove")...)
	if hasDesktopFeatures(js) {
		t.Fatal("UI without the signed update flow accepted")
	}
	js = append(js, []byte(" update-check update-download update-open update-on update-off update-cancel")...)
	if hasDesktopFeatures(js) {
		t.Fatal("UI missing service verification states accepted")
	}
	js = append(js, []byte(" checking-core checking-feed checking-receiver")...)
	if !hasDesktopFeatures(js) {
		t.Fatal("current actions missing")
	}
	for _, feature := range bytes.Fields(js) {
		if hasDesktopFeatures(bytes.ReplaceAll(js, feature, nil)) {
			t.Fatal("missing desktop feature", string(feature))
		}
	}
}
