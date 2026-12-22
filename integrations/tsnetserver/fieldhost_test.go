package main

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestFieldCommands(t *testing.T) {
	const code = "1234abcd"
	for _, tc := range []struct {
		name              string
		lines             []string
		restartErr        error
		wantCode, wantErr bool
	}{
		{"quit", []string{"unexpected-data", "quit"}, nil, false, false},
		{"EOF", nil, nil, false, true},
		{"no data", []string{"restart", "quit"}, errFieldNoSnapshot, false, false},
		{"failed", []string{"restart"}, errors.New("restart failed"), false, true},
		{"success", []string{"restart", "quit"}, nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			term := senderConsole(&out, tc.lines...)
			err := fieldCommands(t.Context(), term, code, func() error { return tc.restartErr })
			if (err != nil) != tc.wantErr || strings.Contains(out.String(), code) != tc.wantCode ||
				strings.Contains(out.String(), "unexpected-data") {
				t.Fatal("unexpected restart verdict or private output")
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := fieldCommands(ctx, fieldConsole{}, code, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled host waited for terminal input")
	}
}

func TestFieldReceiptRequiresCommittedSnapshot(t *testing.T) {
	ctx := t.Context()
	_, cfg := fixture()
	ns := cfg.Namespace
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "sample.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	s := &liveSession{db: db}
	s.grant.AgentID, s.grant.Namespace = cfg.AgentID, ns
	binding := protocol.TailnetBinding{ControlURL: "https://controlplane.tailscale.com", TailnetID: ns.TailnetID, NodeID: ns.LocalNodeID}
	if err := db.Register(ctx, cfg.AgentID, ns.InstanceID, binding); err != nil {
		t.Fatal(err)
	}
	if err := restartFieldHost(ctx, s); !errors.Is(err, errFieldNoSnapshot) {
		t.Fatal("registration alone allowed a restart")
	}
	batch := protocol.TelemetryBatch{
		SchemaVersion: protocol.CurrentSchemaVersion, BatchID: "batch", SentAt: time.Now().UTC(),
		IdempotencyKey: protocol.IdempotencyKey{AgentID: cfg.AgentID, InstanceID: ns.InstanceID, SessionID: "session", Sequence: 1},
		Node:           protocol.NodeSnapshot{Binding: binding, AgentMode: protocol.AgentModeLite},
	}
	if _, err := db.Ingest(ctx, &batch); err != nil {
		t.Fatal(err)
	}
	if _, err := fieldReceipt(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.grant.AgentID = "wrong-agent"
	if _, err := fieldReceipt(ctx, s); !errors.Is(err, errFieldNoSnapshot) {
		t.Fatal("receipt from unrelated agent accepted")
	}
}
