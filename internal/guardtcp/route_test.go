package guardtcp

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func privateRoute() route {
	return route{netip.MustParseAddr("100.64.0.20"), netip.MustParseAddrPort("100.64.0.23:8080")}
}

func TestPinnedPair(t *testing.T) {
	for _, r := range []route{privateRoute(), {netip.MustParseAddr("fd7a:115c:a1e0::11"), netip.MustParseAddrPort("[fd7a:115c:a1e0::20]:8080")}} {
		pin, err := Pin(r.src, r.dst.Addr())
		if err != nil || len(pin) != 64 || strings.Contains(pin, r.src.String()) {
			t.Fatal("invalid pin")
		}
		b := r.request()
		if got, err := accept(b[:], pin); err != nil || got != r {
			t.Fatal("approved route was rejected")
		}
		for i := range b {
			v := b
			v[i] ^= 1
			if _, err = accept(v[:], pin); err == nil {
				t.Fatalf("request byte %d not covered", i)
			}
		}
		for _, bad := range [][]byte{nil, b[:len(b)-1], append(slices.Clone(b[:]), 0)} {
			if _, err = accept(bad, pin); err == nil {
				t.Fatal("wrong request size accepted")
			}
		}
		if _, err = accept(b[:], ""); err == nil {
			t.Fatal("unbound destination")
		}
	}
}
func TestOnlyPrivateCollector(t *testing.T) {
	r := privateRoute()
	for _, src := range []string{"127.0.0.1", "192.0.2.1", "100.128.0.1", "192.168.1.1", "::ffff:100.64.0.21", "fd7a:115c:a1e0::1", "100.64.0.23"} {
		if _, err := Pin(netip.MustParseAddr(src), r.dst.Addr()); err == nil {
			t.Fatal("forbidden endpoint")
		}
	}
	for _, dst := range []string{"127.0.0.1:8080", "100.64.0.22:443", "100.64.0.22:0", "[::ffff:100.64.0.22]:8080", "[fd7a:115c:a1e0::2%lo]:8080", "100.64.0.20:8080"} {
		if (route{r.src, netip.MustParseAddrPort(dst)}).valid() {
			t.Fatal("arbitrary target or port accepted")
		}
	}
}
