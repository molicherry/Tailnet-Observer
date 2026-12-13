package main

import (
	"net/netip"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPinnedWindowsInterfaceOption(t *testing.T) {
	for _, tc := range []struct {
		src          string
		level, value int
	}{
		{"100.64.0.1", windows.IPPROTO_IP, 0x03020100},
		{"fd7a:115c:a1e0::1", windows.IPPROTO_IPV6, 0x00010203},
	} {
		level, value := pinnedSocketOption(netip.MustParseAddr(tc.src), 0x00010203)
		if level != tc.level || value != tc.value {
			t.Errorf("wrong Winsock level or interface byte order for %s", tc.src)
		}
	}
}
