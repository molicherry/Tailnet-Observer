package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	registerPath = "/api/v1/agents/register"
	ingestPath   = "/api/v1/telemetry/batch"
	nodesPath    = "/api/v1/nodes"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPrivateSnapshotAccess(t *testing.T) {
	db, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "observer.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	agent, reader := rand.Text(), rand.Text()
	ns := protocol.NamespaceBinding{ServerNodeID: "srv", TailnetID: "tn", LocalNodeID: "n1", InstanceID: "i1",
		ServerURL: "http://100.64.0.2:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	cfg := PrivateConfig{Namespace: ns, AgentID: "ag", ReaderNodeID: "admin", AgentDigest: sha256.Sum256([]byte(agent)), ReaderDigest: sha256.Sum256([]byte(reader))}
	if _, err := NewPrivateHandler(db, cfg); err == nil {
		t.Fatal("missing peer verifier accepted")
	}
	cfg.WhoIs = func(_ context.Context, addr string) (string, error) {
		switch addr {
		case "100.64.0.3:1234":
			return "n1", nil
		case "100.64.0.4:1234":
			return "admin", nil
		}
		return "", errors.New("unknown peer")
	}
	handler, err := NewPrivateHandler(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	send := func(path, token, address string, data []byte, encoding string, want int) []byte {
		t.Helper()
		method := http.MethodPost
		if path == nodesPath {
			method = http.MethodGet
		}
		req := httptest.NewRequest(method, ns.ServerURL+path, bytes.NewReader(data))
		req.RemoteAddr = address
		req.Header.Set("X-Forwarded-For", "100.64.0.3")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if encoding != "" {
			req.Header.Set("Content-Encoding", encoding)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: got %d, want %d", path, w.Code, want)
		}
		for _, secret := range []string{agent, reader, "tskey-", "secret.example.com"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("sensitive data in response")
			}
		}
		return w.Body.Bytes()
	}
	const src, admin = "100.64.0.3:1234", "100.64.0.4:1234"
	binding := protocol.TailnetBinding{NodeID: ns.LocalNodeID, TailnetID: ns.TailnetID, TailnetIPv4: "100.64.0.3", ControlURL: "https://controlplane.tailscale.com"}
	reg := protocol.Registration{SchemaVersion: 1, AgentID: cfg.AgentID, InstanceID: ns.InstanceID, TargetNamespaceKey: ns.Key(), Binding: binding}
	b := protocol.TelemetryBatch{SchemaVersion: 1, BatchID: "b1", SentAt: time.Now().UTC(), TargetNamespaceKey: ns.Key(),
		IdempotencyKey: protocol.IdempotencyKey{AgentID: "ag", InstanceID: "i1", SessionID: "s", Sequence: 1},
		Node: protocol.NodeSnapshot{Binding: binding, AgentMode: protocol.AgentModeLite, ProbeMode: protocol.ProbeModePassive,
			Capabilities: protocol.Capabilities{CanReadPathKind: true}, Lifecycle: protocol.LifecycleRunning, Reporting: protocol.ReportingUnknown}}
	send(ingestPath, agent, src, mustJSON(t, b), "", 403)
	send(registerPath, reader, src, mustJSON(t, reg), "", 401)
	send(registerPath, agent, admin, mustJSON(t, reg), "", 403)
	send(registerPath, agent, "127.0.0.1:1234", mustJSON(t, reg), "", 403)
	send(registerPath, agent, src, append(mustJSON(t, reg), []byte("{}")...), "", 400)
	forged := reg
	forged.InstanceID = "other"
	send(registerPath, agent, src, mustJSON(t, forged), "", 409)
	send(registerPath, agent, src, mustJSON(t, reg), "", 204)
	send(nodesPath, agent, src, nil, "", 401)
	send(nodesPath, reader, src, nil, "", 403)
	send(ingestPath, agent, src, []byte("broken gzip"), "gzip", 400)
	send(ingestPath, agent, src, []byte("{}"), "deflate", 415)
	send(ingestPath, agent, src, []byte(`{"schema_version":2}`), "", 400)
	send(ingestPath, agent, src, make([]byte, protocol.MaxCompressedBatchBytes+1), "", 413)
	var big bytes.Buffer
	gz := gzip.NewWriter(&big)
	if _, err := gz.Write(make([]byte, protocol.MaxUncompressedBatchBytes+1)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	send(ingestPath, agent, src, big.Bytes(), "gzip", 413)
	cases := []struct {
		code   int
		mutate func(*protocol.TelemetryBatch)
	}{
		{409, func(x *protocol.TelemetryBatch) { x.IdempotencyKey.AgentID = "fake" }},
		{409, func(x *protocol.TelemetryBatch) { x.Node.Binding.NodeID = "fake" }},
		{409, func(x *protocol.TelemetryBatch) { x.TargetNamespaceKey = "fake" }},
		{400, func(x *protocol.TelemetryBatch) { x.Node.Binding.NodeKey = "tskey-secret" }},
		{400, func(x *protocol.TelemetryBatch) { x.Node.Hostname = "tskey-secret" }},
		{400, func(x *protocol.TelemetryBatch) {
			x.Node.Peers = []protocol.PeerLinkSample{{PeerNodeID: "n2", PeerDNSName: "secret.example.com"}}
		}},
		{400, func(x *protocol.TelemetryBatch) { x.PayloadSHA256 = "forged" }},
	}
	for _, tc := range cases {
		altered := b
		tc.mutate(&altered)
		send(ingestPath, agent, src, mustJSON(t, altered), "", tc.code)
	}
	var nodes []storage.Node
	if err := json.Unmarshal(send(nodesPath, reader, admin, nil, "", 200), &nodes); err != nil || len(nodes) != 1 || nodes[0].Snapshot != nil {
		t.Fatal("rejected request published a snapshot")
	}
	for range 2 {
		var ack protocol.BatchAck
		if err := json.Unmarshal(send(ingestPath, agent, src, mustJSON(t, b), "", 200), &ack); err != nil || ack.IdempotencyKey != b.IdempotencyKey || ack.AckedThroughSeq != 1 {
			t.Fatal("invalid acknowledgement")
		}
	}
	b.Node.OS = "other"
	send(ingestPath, agent, src, mustJSON(t, b), "", 409)
	if err := json.Unmarshal(send(nodesPath, reader, admin, nil, "", 200), &nodes); err != nil || len(nodes) != 1 ||
		nodes[0].Snapshot == nil || nodes[0].Snapshot.OS != "" || nodes[0].ReceivedAt == nil {
		t.Fatal("conflicting replay replaced the original snapshot")
	}

	// The authenticated origin, not a body field, determines the channel.
	b.BatchID, b.BootID, b.IdempotencyKey.Sequence = "b2", "boot", 2
	b.SentAt = time.Now().UTC()
	d := &protocol.DiagnosticSnapshot{
		SnapshotID: b.BatchID, BootID: b.BootID, NodeID: ns.LocalNodeID, CapturedAt: b.SentAt,
		Reporting: b.Node.Reporting, Lifecycle: b.Node.Lifecycle, Capabilities: b.Node.Capabilities,
		TransportMode: protocol.TransportModeSchemeCPublicDomainHTTPS, OfflineCacheStatus: protocol.OfflineCacheBuffering,
	}
	b.Node.LatestDiagnostic = d
	send(ingestPath, agent, src, mustJSON(t, b), "", 400)
	d.TransportMode = ns.Channel
	d.Findings = []protocol.DiagnosticFinding{{Detail: "secret.example.com"}}
	send(ingestPath, agent, src, mustJSON(t, b), "", 400)
	d.Findings = nil
	send(ingestPath, agent, src, mustJSON(t, b), "", 200)
	if err := json.Unmarshal(send(nodesPath, reader, admin, nil, "", 200), &nodes); err != nil || len(nodes) != 1 ||
		nodes[0].Snapshot == nil || nodes[0].Snapshot.LatestDiagnostic == nil ||
		nodes[0].Snapshot.LatestDiagnostic.SnapshotID != b.BatchID || !nodes[0].Snapshot.LatestDiagnostic.CapturedAt.Equal(d.CapturedAt) {
		t.Fatal("missing capture metadata on authorized readback")
	}
}

func TestRateLimit(t *testing.T) {
	var api privateAPI
	now := time.Unix(1700000000, 0)
	for range protocol.MaxAgentEventsPerSec {
		if !api.allowAgentUpload("one", now) {
			t.Fatal("initial burst refused")
		}
	}
	if api.allowAgentUpload("one", now) || !api.allowAgentUpload("two", now) || !api.allowAgentUpload("one", now.Add(time.Second)) {
		t.Fatal("quota not enforced or replenished")
	}
}
