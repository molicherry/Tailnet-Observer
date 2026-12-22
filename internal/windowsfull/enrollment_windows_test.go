package windowsfull

import (
	"bytes"
	"net/netip"
	"strings"
	"testing"
)

func TestMonitorTargetPrivateAddresses(t *testing.T) {
	for _, address := range []string{"100.64.0.1", " 100.64.0.1:8080 ", "http://100.64.0.1/", "http://100.64.0.1:8080/"} {
		got, ok := ParseMonitorTarget(address, "")
		if !ok || got != (MonitorTarget{IP: netip.MustParseAddr("100.64.0.1")}) {
			t.Fatal("private IPv4 origin rejected")
		}
	}
	for _, pin := range []string{"100.64.0.1", "fd7a:115c:a1e0::1"} {
		got, ok := ParseMonitorTarget("https://demo.example:8080/", pin)
		if !ok || got.Domain != "demo.example" || got.IP.String() != pin {
			t.Fatal("HTTPS origin and pin lost")
		}
	}
	for _, input := range [][2]string{
		{"", ""}, {"100.64.0.1:80", ""}, {"http://100.64.0.1:8080@100.64.0.2", ""},
		{"http://100.64.0.1/?next=1", ""}, {"http://100.64.0.1/#code", ""},
		{"http://100.64.0.1/api", ""}, {"http://100.64.0.1:8080//", ""}, {"http://100.64.0.1:8080\n", ""},
		{"http://100.64.0.1:8080:8080", ""}, {"http://name.example", ""}, {"fd7a:115c:a1e0::1", ""},
		{"localhost", ""}, {"127.0.0.1", ""}, {"10.0.0.1", ""}, {"198.18.1.2", ""}, {"192.0.2.4", ""},
		{"100.64.0.1", "100.64.0.2"}, {"https://demo.example", ""}, {"https://100.64.0.1", "100.64.0.2"},
		{"https://demo.example:443", "100.64.0.1"}, {"https://demo.example", "192.0.2.1"},
		{"https://demo.example", "::ffff:100.64.0.1"}, {"https://demo.example", "fd7a:115c:a1e0::1%1"},
		{"https://demo.ts.net", "100.64.0.1"}, {"https://account@demo.example", "100.64.0.1"},
		{"https://", "100.64.0.1"}, {"https://" + strings.Repeat("a", 255) + ".example", "100.64.0.1"},
	} {
		if _, ok := ParseMonitorTarget(input[0], input[1]); ok {
			t.Errorf("accepted unexpected address %q", input[0])
		}
	}
}

func TestMonitorRequestFrames(t *testing.T) {
	hello := MonitorHello{'T', 'O', 'F', '1', 5, 2, 1}
	for _, target := range []MonitorTarget{
		{}, {IP: netip.MustParseAddr("100.64.0.5")},
		{IP: netip.MustParseAddr("fd7a:115c:a1e0::2"), Domain: "demo.example", Renew: true},
	} {
		b, err := MonitorRequest(hello, target)
		if err != nil || (target.IP.IsValid() == (len(b) == len(hello))) {
			t.Fatal("incorrect frame")
		}
		h, got, err := ReadMonitorRequest(bytes.NewReader(b))
		if err != nil || got != target || h != hello {
			t.Fatal("frame lost selection or binding")
		}
		for pos := range b {
			if _, _, err := ReadMonitorRequest(bytes.NewReader(b[:pos])); err == nil {
				t.Fatalf("accepted truncated request at %d", pos)
			}
		}
	}
	b, err := MonitorRequest(hello, MonitorTarget{IP: netip.MustParseAddr("100.64.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	for _, off := range []int{0, 3, 36, 37, 38, 39, 45, len(b) - 1} {
		bad := bytes.Clone(b)
		bad[off] = 255
		if _, _, err := ReadMonitorRequest(bytes.NewReader(bad)); err == nil {
			t.Fatalf("accepted corrupt request at %d", off)
		}
	}
	if _, err := MonitorRequest(hello, MonitorTarget{Renew: true}); err == nil {
		t.Fatal("renew without target")
	}
}
