package main

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/relayprobe"
	"github.com/molicherry/Tailnet-Observer/internal/linkcheck"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestPacketRequiresSeparateApprovalAndCurrentAddress(t *testing.T) {
	for _, s := range []string{"diagnose", "diagnose " + exampleIP, "diagnose-dns --confirm " + exampleIP, "diagnose --confirm", "diagnose --confirm --system-dns", "diagnose --confirm example.invalid", "diagnose --confirm --system-dns example.invalid", "diagnose --system-dns --confirm " + exampleIP, "diagnose --confirm " + exampleIP + " --system-dns", "diagnose --confirm 127.0.0.1", "diagnose --confirm 100.100.100.100", "diagnose --confirm 100.115.92.3", "diagnose --confirm fd7a:115c:a1e0::1", "diagnose --confirm 198.18.0.1", "diagnose --confirm " + exampleIP + " " + exampleIP, "diagnose --confirm --pair=11111111111111111111111111111111 " + exampleIP} {
		if _, err := parse(strings.Fields(s)); err == nil {
			t.Fatal("accepted", s)
		}
	}
	for _, dns := range []bool{false, true} {
		args := []string{"diagnose", "--confirm"}
		if dns {
			args = append(args, "--system-dns")
		}
		a, err := parse(append(args, exampleIP))
		if err != nil || a.readonly() {
			t.Fatal(a, err)
		}
		before, _ := fixture()
		after, peer := fixture()
		p, e := surveyPlan(a, before, after, time.Now())
		if e != nil || p.Valid() || !p.ValidCheck() || p.SystemDNS != dns || p.Sites[0].Node != string(peer.ID) {
			t.Fatal(p, e)
		}
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		found, ok := relayprobe.ParsePlan(b)
		if !ok || found.Valid() || !found.ValidCheck() || found.SystemDNS != dns {
			t.Fatal("method confusion")
		}
		p.Sites = append(p.Sites, relayprobe.Candidate{Node: "two", IPv4: netip.MustParseAddr("100.64.30.18")})
		if p.Valid() || p.ValidCheck() {
			t.Fatal("two-site packet check")
		}
		p.Check = false
		if dns && p.Valid() {
			t.Fatal("relay survey with DNS")
		}
		peer.ID = "different"
		if _, e := surveyPlan(a, before, after, time.Now()); e == nil {
			t.Fatal("reassigned")
		}
	}
}

func TestPacketCluesAndClosedOutput(t *testing.T) {
	r := linkcheck.Report{Method: linkcheck.Version, Status: linkcheck.Complete, Started: 10, Ended: 2100, Path: protocol.PathTypeDirectIPv4,
		Echoes: []linkcheck.Echo{{Bytes: 44, Outcome: linkcheck.Reply, RTTUS: 800}, {Bytes: 1228, Outcome: linkcheck.Timeout}, {Bytes: 44, Outcome: linkcheck.Reply, RTTUS: 710}},
		DNS:    linkcheck.DNS{Status: linkcheck.Resolved, IPv4: linkcheck.Fake, IPv6: linkcheck.Missing}}
	var b bytes.Buffer
	if err := showPacket(&b, r); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"UTC", "1228", "等待回显超时", "800µs", "DF", "R13", "R14", "低置信度", "系统解析器", "未测物理 MTU"} {
		if !strings.Contains(b.String(), s) {
			t.Fatal(s, b.String())
		}
	}
	b.Reset()
	r.Path = protocol.PathTypeUnknown
	r.DNS = linkcheck.DNS{Status: linkcheck.NotChecked}
	r.Echoes[1].Outcome = linkcheck.PacketTooBig
	if e := showPacket(&b, r); e != nil || strings.Contains(b.String(), "R13") || strings.Contains(b.String(), "R14") || !strings.Contains(b.String(), "系统报告包过大") {
		t.Fatal(e, b.String())
	}
	b.Reset()
	r.DNS.Status = "private.invalid"
	if err := showPacket(&b, r); err == nil || b.Len() != 0 {
		t.Fatal("unsafe output")
	}
	for _, s := range []string{linkcheck.Budget, linkcheck.Unavailable, linkcheck.Disabled, linkcheck.Expired, linkcheck.Canceled} {
		b.Reset()
		if e := showPacket(&b, linkcheck.Refused(s)); e != nil || b.Len() == 0 || strings.Contains(b.String(), "UTC") {
			t.Fatal(s, e, b.String())
		}
	}
}
