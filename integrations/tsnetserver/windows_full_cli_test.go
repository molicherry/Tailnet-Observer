//go:build windows

package main

import (
	"bytes"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

func TestWindowsFullCLI(t *testing.T) {
	ctx := t.Context()
	for _, args := range [][]string{nil, {"full-run", "--desktop-survey"}, {"full-run", "--desktop-survey", "100.64.1.1"}, {"full-run", "--desktop-check"}, {"full-run", "--desktop-check", "100.64.1.1"}, {"full-inspect"}, {"full-run", "relative"}, {"server-init", t.TempDir()}, {"lite-join", t.TempDir()}, {"lite-core-run", t.TempDir()}, {"embedded-issue", t.TempDir(), "device"}, {"full-check", t.TempDir(), "synthetic-private-content"}} {
		if err := windowsFullCLI(ctx, args); err == nil || strings.Contains(err.Error(), "synthetic-private-content") {
			t.Fatal("unsafe action or diagnostic")
		}
	}
	dir := filepath.Join(testutil.TempDir(t), "windows-full")
	if err := checkLiteDir(dir, true); err != nil {
		t.Fatal(err)
	}
	if windowsFullCLI(ctx, []string{"full-check", dir}) == nil {
		t.Fatal("missing profile accepted")
	}
	target, err := parseJoin([]string{"100.64.0.1", "srv", "tn"})
	if err != nil {
		t.Fatal(err)
	}
	target.full = true
	c, err := newWriter(target, liveNode{id: "device", tailnet: "tn", ip: netip.MustParseAddr("100.64.0.2")})
	if err != nil || !ingest.FullCollector(c.AgentID) {
		t.Fatal("full writer")
	}
	if err := saveWriter(ctx, dir, c); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, writerFile))
	defer clear(raw)
	if err != nil || len(raw) == 0 || bytes.Contains(raw, []byte(c.Token)) || bytes.Contains(raw, []byte(c.AgentID)) {
		t.Fatal("unencrypted Windows writer")
	}
	if _, err := protectWriter(raw, dir+"-other", false); err == nil {
		t.Fatal("credential moved to unrelated root")
	}
	if done, err := additionalLite(ctx, dir, "lite-check", false); !done || err == nil {
		t.Fatal("Full opened as Lite")
	}
	err = windowsFullCLI(ctx, []string{"full-check", dir})
	if windowsFullBuild != (err == nil) {
		t.Fatal("wrong build capability", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pending.sqlite")); !os.IsNotExist(err) {
		t.Fatal("offline check changed queue")
	}
	if _, err := os.Stat(filepath.Join(dir, "profile.dpapi")); !os.IsNotExist(err) {
		t.Fatal("reader role created")
	}
}
