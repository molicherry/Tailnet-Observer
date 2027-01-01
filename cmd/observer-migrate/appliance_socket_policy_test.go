package main

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/guardtcp"
)

func TestBusyBoxWriterSocketPin(t *testing.T) {
	v4, v6 := netip.MustParseAddr("100.64.0.9"), netip.MustParseAddr("fd7a:115c:a1e0::2")
	addrs := []netip.Addr{v4, v6}
	baseline, err := addressSet(addrs)
	if err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"100.64.0.91", "fd7a:115c:a1e0::4"} {
		dst := netip.MustParseAddr(ip)
		src := v4
		if dst.Is6() {
			src = v6
		}
		want, e := guardtcp.Pin(src, dst)
		pin, err := bbSocketPin(append(addrs, netip.MustParseAddr("fe80::2")), baseline, ip)
		if e != nil || err != nil || pin != want {
			t.Fatal("unexpected address pair")
		}
		if p, e := bbSocketPin(addrs, "", ip); e != nil || p != want {
			t.Fatal("failed fresh-login pin")
		}
		b := bbBinding{Run: demoRun, Target: hash([]byte("test")), UID: 123, GID: 125, Collector: "fc-" + demoRun, Enabled: true, SocketPin: pin}
		raw, e := json.Marshal(b)
		got, err := bbDecodeBinding(raw, demoRun)
		if e != nil || err != nil || got != b || bytes.Contains(raw, []byte(ip)) {
			t.Fatal("binding did not round trip privately")
		}
		for _, malformed := range []string{ip, strings.Repeat("A", 64), pin[:63]} {
			b.SocketPin = malformed
			if b.valid(demoRun) {
				t.Fatal("invalid pin accepted")
			}
		}
		b.SocketPin = ""
		old, e := json.Marshal(b)
		prior, err := bbDecodeBinding(old, demoRun)
		if e != nil || err != nil || prior != b || bytes.Contains(old, []byte("SocketPin")) {
			t.Fatal("legacy record changed")
		}
	}
	for _, a := range [][]netip.Addr{nil, {v4}, {v6}, {v4, v4, v6}, {v4, v6, netip.MustParseAddr("100.64.0.10")}} {
		if _, err := bbSocketPin(a, baseline, "100.64.0.91"); err == nil {
			t.Fatal("missing or changed address set allowed")
		}
	}
	for _, dst := range []string{"100.64.0.9", "127.0.0.1", "::ffff:100.64.0.91", "100.64.0.91:80", "localhost", ""} {
		if _, err := bbSocketPin(addrs, baseline, dst); err == nil {
			t.Fatal("invalid endpoint")
		}
	}
}
