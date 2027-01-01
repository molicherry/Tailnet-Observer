package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

func TestCollectorLedgerSurvivesWriterRemoval(t *testing.T) {
	ctx := t.Context()
	_, settings := fixture()
	settings.ServerIP = "100.64.0.1"
	root := writeConfig(t, settings, "")
	cfg, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	g := cfg.grant
	if required, err := collectorLedgerRequired(ctx, root, g); required || err != nil {
		t.Fatal("first startup should allow initialization", err)
	}
	path, scope := filepath.Join(root, "collectors.sqlite"), server.WebScope(g)
	access, err := storage.OpenCollectorAccess(ctx, path, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := access.ImportPairedLite(ctx, scope, g.Namespace, g.AgentID, g.AgentDigest); err != nil {
		t.Fatal(err)
	}
	if err := bindCollectorLedger(ctx, root, g); err != nil {
		t.Fatal(err)
	}
	if err := access.Decide(ctx, g.AgentID, "revoke", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := access.Close(); err != nil {
		t.Fatal(err)
	}
	if required, err := collectorLedgerRequired(ctx, root, g); !required || err != nil {
		t.Fatal("lost startup binding", err)
	}
	for _, change := range []func(*server.PrivateConfig){
		func(c *server.PrivateConfig) { c.ServerIP = "" },
		func(c *server.PrivateConfig) { c.ReaderNodeID = "other" },
	} {
		other := g
		change(&other)
		if _, err := collectorLedgerRequired(ctx, root, other); err == nil {
			t.Fatal("binding accepted a different profile")
		}
	}
	access, err = storage.OpenExistingCollectorAccess(ctx, path, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := access.ImportPairedLite(ctx, scope, g.Namespace, g.AgentID, g.AgentDigest); err != nil {
		t.Fatal(err)
	}
	if err := access.Check(ctx, g.AgentID, g.Namespace.InstanceID, g.Namespace.LocalNodeID, g.AgentDigest); !errors.Is(err, storage.ErrCollectorDenied) {
		t.Fatal("restart restored revoked writer", err)
	}
	if err := access.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".offline"); err != nil {
		t.Fatal(err)
	}
	if required, err := collectorLedgerRequired(ctx, root, g); !required || err != nil {
		t.Fatal("missing file permitted a new ledger", err)
	}
	if a, err := storage.OpenExistingCollectorAccess(ctx, path, scope); a != nil || err == nil {
		t.Fatal("missing ledger recreated")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("restart touched missing ledger", err)
	}
}
