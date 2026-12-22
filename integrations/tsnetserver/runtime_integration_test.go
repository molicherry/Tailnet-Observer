package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
	"tailscale.com/net/memnet"
)

// The existing field host accepts only the IPv6 TLS fixture. Scheme A uses
// a pinned IPv4 address and the same in-memory dialer, never a system socket.
type serviceMemoryHost struct{ fieldMemoryHost }

func (h *serviceMemoryHost) Listen(network, addr string) (net.Listener, error) {
	if network != "tcp4" || addr != "100.64.0.1:8080" {
		return nil, errors.New("unexpected service listener")
	}
	h.listens++
	ln := memnet.Listen(addr)
	h.current.Store(ln)
	return ln, nil
}

func pairedServiceFixture(t *testing.T) (fieldPair, string) {
	t.Helper()
	src := liveNode{"reader", "tn", netip.MustParseAddrPort(remote).Addr()}
	dst := liveNode{"srv", "tn", netip.MustParseAddr("100.64.0.1")}
	request, finish, err := servicePairing.start(src, "")
	if err != nil {
		t.Fatal(err)
	}
	response, server, err := servicePairing.accept(request, dst)
	if err != nil {
		t.Fatal(err)
	}
	client, err := finishServicePair(response+" "+serviceProof(server, "server"), finish)
	if err != nil || client != server {
		t.Fatal("service pairing failed")
	}
	grant, err := serverGrant(server, "TOP1OK."+serviceProof(client, "client"))
	if err != nil {
		t.Fatal(err)
	}
	return client, writeConfig(t, grant, "")
}

func TestContinuousServiceRestartOffline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	p, root := pairedServiceFixture(t)
	host := new(serviceMemoryHost)
	start := func() *liveSession {
		t.Helper()
		cfg, err := loadConfig(root)
		if err != nil {
			t.Fatal(err)
		}
		cfg.identity.client, _ = fixture()
		// memnet has no Tailnet source address. Supply the fixture address
		// to the real identity verifier on every request.
		whoIs := cfg.grant.WhoIs
		cfg.grant.WhoIs = func(c context.Context, _ string) (string, error) { return whoIs(c, remote) }
		s := &liveSession{ts: host, path: filepath.Join(root, "private.sqlite"),
			ip: cfg.identity.serverIP, grant: cfg.grant, tls: cfg.tls}
		if err := s.start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := s.close(); err != nil {
				t.Error(err)
			}
		})
		return s
	}
	first := start()
	policy := sdk.DialPolicyConfig{
		ServerBaseURL: p.ns.ServerURL, ExpectedServerNodeID: p.dst.id, TransportMode: p.ns.Channel,
		AllowTailnetHTTP: true, ServerTailnetIP: p.dst.ip.String(), TailnetDialer: host,
		VerifyTailnetPeer: func(_ context.Context, ip netip.Addr, id string) error {
			if ip != p.dst.ip || id != p.dst.id {
				return sdk.ErrPeerVerificationFailed
			}
			return nil
		},
	}
	read := func() storage.Node {
		t.Helper()
		if _, ok := readCheckNodes(ctx, policy, p.writer, http.StatusUnauthorized); !ok {
			t.Fatal("writer credential was not rejected by the reader endpoint")
		}
		nodes, ok := readCheckNodes(ctx, policy, p.reader, http.StatusOK)
		if !ok || len(nodes) != 1 || nodes[0].AgentID != p.agentID || nodes[0].InstanceID != p.ns.InstanceID ||
			nodes[0].NodeID != p.src.id || nodes[0].Snapshot == nil || nodes[0].Snapshot.LatestDiagnostic == nil ||
			nodes[0].ReceivedAt == nil {
			t.Fatal("missing paired sample")
		}
		return nodes[0]
	}
	queue := filepath.Join(t.TempDir(), "pending.sqlite")
	run := func(token string, notify func(string) bool) {
		t.Helper()
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		err := lite.RunContinuous(runCtx, lite.ContinuousConfig{
			QueuePath: queue, Namespace: p.ns, AgentID: p.agentID, Token: protocol.NewSecretString(token), Policy: policy,
			Collect: func(context.Context) (protocol.NodeSnapshot, error) {
				return lite.ParseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"reader","TailscaleIPs":["100.64.0.3"]}}`), p.src.tailnet)
			},
			Notify: func(message string) {
				if notify(message) {
					stop()
				}
			},
		})
		if err != context.Canceled {
			t.Fatalf("unexpected continuous exit: %v", err)
		}
	}

	// A reader cannot register or upload. Its rejected sample stays queued
	// for the same paired agent to recover with the writer credential.
	before := time.Now().UTC()
	run(p.reader, func(message string) bool {
		if message != "Lite delivery paused: authorization rejected" {
			t.Error("expected authorization rejection")
		}
		return true
	})
	if nodes, ok := readCheckNodes(ctx, policy, p.reader, http.StatusOK); !ok || len(nodes) != 0 {
		t.Fatal("rejected delivery changed the server")
	}
	resumed := time.Now().UTC()
	var samples []storage.Node
	run(p.writer, func(message string) bool {
		if message != "Lite snapshot acknowledged" {
			t.Error("expected delivery acknowledgement")
			return true
		}
		samples = append(samples, read())
		return len(samples) == 2
	})
	if len(samples) != 2 {
		t.Fatal("expected a recovered sample and a new sample")
	}
	old, current := samples[0].Snapshot.LatestDiagnostic, samples[1].Snapshot.LatestDiagnostic
	if old.CapturedAt.Before(before) || old.CapturedAt.After(resumed) || samples[0].ReceivedAt.Before(resumed) ||
		current.CapturedAt.Before(resumed) || current.CapturedAt.After(*samples[1].ReceivedAt) ||
		old.SnapshotID == current.SnapshotID || old.BootID == current.BootID ||
		old.OfflineCacheStatus != protocol.OfflineCacheEmpty || current.OfflineCacheStatus != protocol.OfflineCacheBuffering ||
		current.NodeID != p.src.id || current.TransportMode != p.ns.Channel {
		t.Fatal("capture, receipt or queue metadata changed during recovery")
	}
	if err := first.close(); err != nil {
		t.Fatal(err)
	}
	start()
	// No writer has connected since reopening the database and reading the
	// grant from disk, so this cannot pass by repopulating an empty store.
	if host.listens != 2 || !reflect.DeepEqual(read(), samples[1]) {
		t.Fatal("restarted service did not retain the exact committed snapshot and receipt")
	}

	// Registration already rejected the reader. Exercise the separate batch
	// endpoint directly, against a registered agent with a valid snapshot.
	client, err := sdk.NewVerifiedHTTPClient(policy)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	up, err := sdk.NewHTTPUploader(sdk.HTTPUploaderConfig{
		Client: client, Credentials: protocol.CredentialInput{Token: protocol.NewSecretString(p.reader)},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer up.Scrub()
	_, err = up.SendBatch(ctx, protocol.TelemetryBatch{
		SchemaVersion: protocol.CurrentSchemaVersion, TargetNamespaceKey: p.ns.Key(),
		BatchID: current.SnapshotID, BootID: current.BootID, Node: *samples[1].Snapshot,
		IdempotencyKey: protocol.IdempotencyKey{AgentID: p.agentID, InstanceID: p.ns.InstanceID, SessionID: "reader", Sequence: 1},
	})
	var denied *sdk.UploadError
	if !errors.As(err, &denied) || denied.StatusCode != http.StatusUnauthorized || denied.Kind != sdk.FailureAuthRejected {
		t.Fatal("reader credential was not rejected by the batch endpoint")
	}
}
