package main

import (
	"crypto/ecdh"
	"net/netip"
	"strings"
	"testing"
)

func TestFieldPairRejectsCrossedRunsAndIdentities(t *testing.T) {
	src := liveNode{id: "client", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.2")}
	dst := liveNode{id: "server", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.3")}
	req, finish, err := startFieldPair(src, "")
	if _, checkErr := validateFieldRequest(req); err != nil || checkErr != nil {
		t.Fatal("fresh request rejected")
	}
	resp, host, err := acceptFieldPair(req, dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(host.writer) != 64 || len(host.reader) != 64 || host.writer == host.reader || len(host.restartCode) != 8 || len(host.fingerprint) != 8 {
		t.Fatal("incorrect role separation or confirmation length")
	}
	second, finishSecond, err := startFieldPair(src, "")
	if err != nil || second == req {
		t.Fatal("missing fresh initiator key")
	}
	if _, err := finishSecond(resp); err == nil {
		t.Fatal("accepted reply to another request")
	}
	_, other, err := acceptFieldPair(req, dst)
	if err != nil || other.writer == host.writer || other.reader == host.reader || other.ns.Key() == host.ns.Key() {
		t.Fatal("server reused previous session material")
	}
	for _, bad := range []liveNode{
		src,
		{id: dst.id, tailnet: "other", ip: dst.ip},
		{id: src.id, tailnet: src.tailnet, ip: dst.ip},
		{id: dst.id, tailnet: src.tailnet, ip: src.ip},
		{id: dst.id, tailnet: src.tailnet, ip: netip.MustParseAddr("192.0.2.1")},
		{id: "bad|field", tailnet: src.tailnet, ip: dst.ip},
	} {
		if _, _, err := acceptFieldPair(req, bad); err == nil {
			t.Fatal("accepted invalid peer binding")
		}
	}
	zero, err := ecdh.X25519().NewPublicKey(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", resp, req + "=", req + "\n", req[:len(req)-1], strings.Repeat("a", 1025), publicLine(windowsPrefix, src, zero, "", "")} {
		if _, err := validateFieldRequest(bad); err == nil {
			t.Fatal("accepted invalid request before authorization")
		}
	}
	for _, bad := range []string{"", req, resp + "=", resp[:len(resp)-1], publicLine(linuxPrefix, dst, zero, req, "")} {
		if _, err := finish(bad); err == nil {
			t.Fatal("accepted invalid response")
		}
	}
}
