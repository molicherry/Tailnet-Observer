//go:build integration && observer_derp_field && ts_omit_logtail

package main

import (
	"context"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/derpservice"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"tailscale.com/client/local"
)

func TestPrivateRelayWindows(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	if checkEnvironment() != nil {
		t.Fatal("unexpected environment")
	}
	host, id, ok := strings.Cut(os.Getenv("OBSERVER_DERP_FIELD_TARGET"), "|")
	dst, err := netip.ParseAddr(host)
	if !ok || err != nil || !dst.Is4() || !validFieldIP(dst) || !ingest.ValidID(id) {
		t.Fatal("private relay not specified")
	}
	lc := &local.Client{UseSocketOnly: true}
	src, err := installedNode(ctx, lc, false)
	if err != nil || src.id == id || src.ip == dst {
		t.Fatal("local Tailscale identity or interface unavailable")
	}
	ap := netip.AddrPortFrom(dst, derpservice.DefaultPort)
	self := verifier{client: lc, ns: protocol.NamespaceBinding{ServerNodeID: src.id, TailnetID: src.tailnet, Channel: protocol.TransportModeSchemeATailnetHTTP}, serverIP: src.ip}
	dial := func(ctx context.Context) (net.Conn, error) {
		before, e := self.whoIs(ctx, ap.String())
		if e != nil || before != id {
			return nil, errIdentity
		}
		c, e := openPinned(ctx, src.ip, ap)
		if e != nil {
			return nil, e
		}
		after, e := self.whoIs(ctx, ap.String())
		if e != nil || after != id {
			c.Close()
			return nil, errIdentity
		}
		return c, nil
	}
	probe, e := derpservice.ProbePair(ctx, dial)
	if e != nil || probe.Sessions != 2 || probe.Bytes != 2048 || probe.Packets != 2 {
		t.Fatalf("private relay failed after %d admissions, %d verified packets; identity check failed=%t", probe.Sessions, probe.Packets, e == errIdentity)
	}
	t.Logf("one verified Tailnet source, %d independent DERP sessions, %d packets, %d verified bytes, round trip including two forwards %v", probe.Sessions, probe.Packets, probe.Bytes, probe.RoundTrip)
}
