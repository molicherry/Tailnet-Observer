package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pairedService(t *testing.T, domain string) fieldPair {
	t.Helper()
	src := liveNode{"sender", "tn", netip.MustParseAddr("100.64.0.3")}
	dst := liveNode{"srv", "tn", netip.MustParseAddr("100.64.0.1")}
	req, finish, err := servicePairing.start(src, domain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateFieldRequest(req); err == nil {
		t.Fatal("accepted service request in ephemeral flow")
	}
	if _, err := servicePairing.validate(req); err != nil {
		t.Fatal(err)
	}
	transient, _, err := startFieldPair(src, domain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := servicePairing.validate(transient); err == nil {
		t.Fatal("accepted test request for persistent enrollment")
	}
	response, p, err := servicePairing.accept(req, dst)
	if err != nil {
		t.Fatal(err)
	}
	line := response + " " + serviceProof(p, "server")
	for _, bad := range []string{response, line + " ", response + " " + serviceProof(p, "client"), "TO1L." + strings.TrimPrefix(line, "TOP1L.")} {
		if _, err := finishServicePair(bad, finish); err == nil {
			t.Fatal("invalid or reflected server proof accepted")
		}
	}
	got, err := finishServicePair(line, finish)
	if err != nil || got != p || p.reader == p.writer {
		t.Fatal("failed to establish distinct paired credentials")
	}
	return got
}

func TestServiceProofAndBinding(t *testing.T) {
	p := pairedService(t, "")
	other := pairedService(t, "")
	for _, wrong := range []string{"", serviceProof(p, "client"), "TOP1OK." + serviceProof(p, "server"), "TOP1OK." + serviceProof(other, "client")} {
		if _, err := serverGrant(p, wrong); err == nil {
			t.Fatal("profile accepted without this session's save receipt")
		}
	}
	settings, err := serverGrant(p, "TOP1OK."+serviceProof(p, "client"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(settings)
	if err != nil || bytes.Contains(data, []byte(p.writer)) || bytes.Contains(data, []byte(p.reader)) {
		t.Fatal("unsafe server configuration")
	}
	cfg, err := loadConfig(writeConfig(t, settings, ""))
	if err != nil {
		t.Fatal(err)
	}
	network, addr := cfg.listenAddress()
	if network != "tcp4" || addr != "100.64.0.1:8080" || cfg.grant.ReaderNodeID != p.src.id ||
		cfg.grant.AgentDigest != sha256.Sum256([]byte(p.writer)) || cfg.grant.ReaderDigest != sha256.Sum256([]byte(p.reader)) {
		t.Fatal("wrong pinned listener or role grants")
	}
	for _, bad := range []string{"100.64.0.2", "::ffff:100.64.0.1", "127.0.0.1", "192.0.2.1"} {
		settings.ServerIP = bad
		if _, err := loadConfig(writeConfig(t, settings, "")); err == nil {
			t.Fatal("invalid service address accepted")
		}
	}
	p = pairedService(t, "server.example.test")
	for _, role := range []string{"reader", "writer"} {
		c := p.credential(role)
		if !c.valid(role) || !c.matches(p.src) || c.matches(p.dst) || c.valid("other") {
			t.Fatal("inconsistent credential binding")
		}
		n := p.src
		n.tailnet = "different"
		if c.matches(n) {
			t.Fatal("changed Tailnet accepted")
		}
		c.Namespace.ServerURL = "http://100.64.0.1:8080"
		if c.valid(role) {
			t.Fatal("downgraded credential accepted")
		}
	}
}

func TestPublishPrivateOnce(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "profile")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := publishPrivate(ctx, path, []byte("aborted")); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled write not rejected")
	}
	if err := publishPrivate(t.Context(), path, []byte("original")); err != nil {
		t.Fatal(err)
	}
	if err := publishPrivate(t.Context(), path, []byte("replacement")); !errors.Is(err, errWriteProfile) {
		t.Fatal("profile overwrite not rejected")
	}
	contents, err := readPrivate(t.Context(), path)
	if err != nil || string(contents) != "original" {
		t.Fatal("profile was changed")
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 1 {
		t.Fatal("staging files left behind")
	}
	for _, action := range []string{"server-init", "lite-init", "lite-check", "lite-run", "lite-status"} {
		if err := run(t.Context(), []string{action, "relative"}); err == nil {
			t.Fatal("relative directory accepted")
		}
	}
}
