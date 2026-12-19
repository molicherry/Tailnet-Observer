package statuspath

import (
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestSelected(t *testing.T) {
	for _, tc := range []struct {
		name, direct, via string
		want              protocol.PathType
	}{
		{"IPv4", "192.0.2.1:1234", "", protocol.PathTypeDirectIPv4},
		{"mapped", "[::ffff:192.0.2.2]:4010", "", protocol.PathTypeDirectIPv4},
		{"IPv6", "[2001:db8::1]:42", "", protocol.PathTypeDirectIPv6},
		{"peer", "", "192.0.2.1:21:vni:143", protocol.PathTypePeerRelay},
		{"peer-v6", "", "[2001:db8::1]:17:vni:16777215", protocol.PathTypePeerRelay},
		{"overrun", "", "[2001:db8::1]:17:vni:16777216", protocol.PathTypeUnknown},
		{"ambiguous", "192.0.2.2:41", "192.0.2.3:41:vni:8", protocol.PathTypeUnknown},
		{"none", "", "", protocol.PathTypeUnknown},
		{"bad port", "192.0.2.1:0", "", protocol.PathTypeUnknown},
		{"no VNI", "", "192.0.2.1:42", protocol.PathTypeUnknown},
		{"missing VNI", "", "192.0.2.1:42:vni:", protocol.PathTypeUnknown},
		{"name", "example.invalid:44", "", protocol.PathTypeUnknown},
		{"local", "", "127.0.0.1:42:vni:16", protocol.PathTypeUnknown},
		{"fake", "198.18.0.1:500", "", protocol.PathTypeUnknown},
		{"link local", "[fe80::1]:1234", "", protocol.PathTypeUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Selected(tc.direct, tc.via); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}
