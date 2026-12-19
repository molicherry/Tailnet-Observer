package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestEmbeddedIssueLocal(t *testing.T) {
	_, s := fixture()
	cfg := server.PrivateConfig{Namespace: s.Namespace, AgentID: s.AgentID, ReaderNodeID: s.ReaderNodeID, ServerIP: "100.64.0.1"}
	ctx := t.Context()
	access, err := storage.OpenCollectorAccess(ctx, filepath.Join(t.TempDir(), "access.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := access.Close(); err != nil {
			t.Error(err)
		}
	}()
	dir := t.TempDir()
	if issueEmbedded(ctx, access, cfg, filepath.Join(dir, "missing"), "phone") == nil {
		t.Fatal("issued without a file")
	}
	if rows, err := access.List(ctx, time.Now(), true); err != nil || len(rows) != 0 {
		t.Fatal("visible grant on failed write")
	}
	if err := issueEmbedded(ctx, access, cfg, dir, "phone"); err != nil {
		t.Fatal(err)
	}
	if issueEmbedded(ctx, access, cfg, dir, "phone") == nil {
		t.Fatal("second pending grant for one node")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal("extra private file")
	}
	file := files[0]
	info, err := file.Info()
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("private file permissions")
	}
	path := filepath.Join(dir, file.Name())
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("missing fragment")
	}
	defer clear(raw)
	var doc struct {
		Observer struct {
			Enabled                        bool
			Mode, Transport, Token, Server string
			ID                             string `json:"server_node_id"`
			Addr                           string `json:"server_tailnet_ip"`
		}
	}
	if json.Unmarshal(raw, &doc) != nil || !doc.Observer.Enabled || doc.Observer.Mode != "passive" || doc.Observer.Transport != "tailnet" || doc.Observer.Addr != cfg.ServerIP || doc.Observer.ID != s.Namespace.ServerNodeID {
		t.Fatal("wrong private profile")
	}
	opt := doc.Observer
	token := protocol.NewSecretString(opt.Token)
	defer token.Clear()
	g, err := ingest.BindEmbedded(token, opt.Server, opt.ID, opt.Addr, "phone")
	if err != nil || file.Name() != "private-"+g.Agent+".json" {
		t.Fatal("grant mismatch")
	}
	defer g.Bearer.Clear()
	digest := sha256.Sum256([]byte(g.Bearer.Value()))
	check := func() error { return access.Check(ctx, g.Agent, g.Namespace.InstanceID, "phone", digest) }
	if check() == nil || access.Decide(ctx, g.Agent, "approve", time.Now()) != nil || check() != nil {
		t.Fatal("independent approval")
	}
	if writeEmbedded(ctx, path, token, g) == nil {
		t.Fatal("existing file replaced")
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if writeEmbedded(stopped, filepath.Join(dir, "canceled"), token, g) == nil {
		t.Fatal("wrote after cancellation")
	}
	after, err := os.ReadFile(path)
	defer clear(after)
	if err != nil || !bytes.Equal(after, raw) {
		t.Fatal("private file changed")
	}
	if access.Decide(ctx, g.Agent, "revoke", time.Now()) != nil || check() == nil {
		t.Fatal("revocation")
	}
}

func TestEmbeddedInvitationFile(t *testing.T) {
	_, s := fixture()
	cfg := server.PrivateConfig{Namespace: s.Namespace, AgentID: s.AgentID, ReaderNodeID: s.ReaderNodeID, ServerIP: "100.64.0.1"}
	ctx := t.Context()
	access, err := storage.OpenCollectorAccess(ctx, filepath.Join(t.TempDir(), "access.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := access.Close(); err != nil {
			t.Error(err)
		}
	}()
	dir := t.TempDir()
	if issueInvitation(ctx, access, cfg, filepath.Join(dir, "missing"), "phone") == nil {
		t.Fatal("issued before durable private file")
	}
	if err := issueInvitation(ctx, access, cfg, dir, "phone"); err != nil {
		t.Fatal(err)
	}
	if issueInvitation(ctx, access, cfg, dir, "phone") == nil {
		t.Fatal("second outstanding invitation")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal("extra file after rollback", err)
	}
	info, err := files[0].Info()
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("unexpected private file mode")
	}
	raw, err := os.ReadFile(filepath.Join(dir, info.Name()))
	if err != nil {
		t.Fatal(err)
	}
	defer clear(raw)
	var doc struct {
		Observer struct {
			Bootstrap string `json:"bootstrap_token"`
			Token     string
			Ref       string `json:"token_ref"`
		}
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Observer.Token != "" || doc.Observer.Ref != "" {
		t.Fatal("mixed credentials")
	}
	token := protocol.NewSecretString(doc.Observer.Bootstrap)
	defer token.Clear()
	g, err := ingest.BindInvitation(token, cfg.Namespace.ServerURL, cfg.Namespace.ServerNodeID, cfg.ServerIP, "phone")
	if err != nil {
		t.Fatal(err)
	}
	defer g.Bearer.Clear()
	id := ingest.InvitationID(cfg.Namespace, "phone", sha256.Sum256([]byte(g.Bearer.Value())))
	if info.Name() != "private-"+id+".json" {
		t.Fatal("unrelated fragment")
	}
	if rows, err := access.List(ctx, time.Now(), true); err != nil || len(rows) != 0 {
		t.Fatal("unredeemed proof created a writer")
	}
	if err := access.CancelInvitation(ctx, id, time.Now()); err != nil {
		t.Fatal(err)
	}
}
