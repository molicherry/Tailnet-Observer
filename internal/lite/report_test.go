package lite_test

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

// Only the test server's loopback listener is reachable through this dialer.
type loopbackDialer string

func (d loopbackDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if addr != "100.64.0.20:8080" {
		return nil, errors.New("unexpected test destination")
	}
	return (&net.Dialer{}).DialContext(ctx, network, string(d))
}

func reportFixture(t *testing.T) (server.PrivateConfig, protocol.TelemetryBatch, protocol.SecretString) {
	t.Helper()
	ns := protocol.NamespaceBinding{
		ServerNodeID: "server", LocalNodeID: "client", InstanceID: "lite", TailnetID: "tn",
		ServerURL: "http://100.64.0.20:8080", Channel: protocol.TransportModeSchemeATailnetHTTP,
	}
	token := protocol.NewSecretString("obs_tok_synthetic_agent")
	cfg := server.PrivateConfig{
		Namespace: ns, AgentID: "agent", ReaderNodeID: "reader",
		AgentDigest: sha256.Sum256([]byte(token.Value())), ReaderDigest: sha256.Sum256([]byte("synthetic-reader")),
		WhoIs: func(context.Context, string) (string, error) { return ns.LocalNodeID, nil },
	}
	node, err := lite.ParseStatus([]byte(`{
		"BackendState":"Running","Self":{"ID":"client","TailscaleIPs":["100.64.0.1"]},
		"Peer":{"key":{"ID":"peer","Active":true,"CurAddr":"192.0.2.1:1234"}}
	}`), ns.TailnetID)
	if err != nil {
		t.Fatal(err)
	}
	batch := protocol.TelemetryBatch{
		SchemaVersion: protocol.CurrentSchemaVersion, TargetNamespaceKey: ns.Key(), Node: node,
		BatchID: "sample", BootID: "boot",
		IdempotencyKey: protocol.IdempotencyKey{AgentID: cfg.AgentID, InstanceID: ns.InstanceID, SessionID: "session", Sequence: 1},
	}
	return cfg, batch, token
}

func serve(t *testing.T, ns protocol.NamespaceBinding, h http.Handler) sdk.DialPolicyConfig {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return sdk.DialPolicyConfig{
		ServerBaseURL: ns.ServerURL, ExpectedServerNodeID: ns.ServerNodeID,
		TransportMode: ns.Channel, AllowTailnetHTTP: true,
		TailnetDialer: loopbackDialer(ts.Listener.Addr().String()),
		VerifyTailnetPeer: func(_ context.Context, addr netip.Addr, expected string) error {
			if addr.String() != "100.64.0.20" || expected != "server" {
				return errors.New("unexpected peer")
			}
			return nil
		},
	}
}

func TestReportPersistsAndRejectsConflictingReplay(t *testing.T) {
	cfg, batch, token := reportFixture(t)
	path := filepath.Join(t.TempDir(), "server.sqlite")
	var received time.Time
	for _, phase := range []string{"initial", "after restart"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			db, err := storage.Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			h, err := server.NewPrivateHandler(db, cfg)
			if err != nil {
				t.Fatal(err)
			}
			var registrations, uploads atomic.Int32
			policy := serve(t, cfg.Namespace, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/agents/register":
					if r.Header.Get(protocol.ClientVersionHeader) != "" {
						t.Error("registration must not advertise a running client version")
					}
					registrations.Add(1)
				case "/api/v1/telemetry/batch":
					if r.Header.Get(protocol.ClientVersionHeader) != buildversion.Current {
						t.Error("missing observer version in private upload")
					}
					if r.Header.Get("Content-Encoding") != "gzip" || registrations.Load() != uploads.Add(1) {
						t.Error("expected registration followed by one gzip batch")
					}
				}
				h.ServeHTTP(w, r)
			}))
			ack, err := lite.Report(ctx, policy, token, batch)
			if err != nil || ack.ServerVersion != buildversion.Current || ack.RelaysV1 || ack.BatchID != batch.BatchID || ack.IdempotencyKey != batch.IdempotencyKey ||
				ack.AckedThroughSeq != 1 || ack.ClockExchange == nil || registrations.Load() != 1 || uploads.Load() != 1 {
				t.Fatalf("missing or invalid persistence ACK (registrations=%d uploads=%d failed=%t errno=%d)", registrations.Load(), uploads.Load(), err != nil, lite.TransportErrnoForTest(err))
			}
			if phase == "after restart" {
				conflict := batch
				conflict.Node.Hostname = "changed"
				_, err := lite.Report(ctx, policy, token, conflict)
				var upload *sdk.UploadError
				if !errors.As(err, &upload) || upload.StatusCode != http.StatusConflict || upload.Kind != sdk.FailureConflict {
					t.Fatalf("expected HTTP 409 for conflicting replay (registrations=%d uploads=%d failed=%t errno=%d)", registrations.Load(), uploads.Load(), err != nil, lite.TransportErrnoForTest(err))
				}
			}
			nodes, err := db.Nodes(ctx, cfg.Namespace.TailnetID)
			if err != nil || len(nodes) != 1 || nodes[0].ReceivedAt == nil || nodes[0].ReceivedAt.IsZero() ||
				nodes[0].ClientVersion != buildversion.Current || !reflect.DeepEqual(nodes[0].Snapshot, &batch.Node) {
				t.Fatalf("persisted snapshot missing or changed (nodes=%d read_failed=%t)", len(nodes), err != nil)
			}
			if phase == "initial" {
				received = *nodes[0].ReceivedAt
			} else if received.IsZero() {
				t.Fatal("initial persistence was not confirmed, missing replay timestamp baseline")
			} else if !received.Equal(*nodes[0].ReceivedAt) {
				t.Error("replay incorrectly refreshed the original snapshot")
			}
		})
	}
}

func TestReportRejectsWrongPeerBindingAndAck(t *testing.T) {
	cfg, batch, token := reportFixture(t)
	var requests atomic.Int32
	policy := serve(t, cfg.Namespace, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/api/v1/agents/register" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		ack := protocol.BatchAck{
			SchemaVersion: batch.SchemaVersion, IdempotencyKey: batch.IdempotencyKey,
			BatchID: batch.BatchID, AckedThroughSeq: batch.IdempotencyKey.Sequence + 1,
		}
		if err := json.NewEncoder(w).Encode(ack); err != nil {
			t.Error(err)
		}
	}))
	wrong := batch
	wrong.Node.Binding.NodeKey = "tskey-secret"
	if _, err := lite.Report(t.Context(), policy, token, wrong); err == nil || requests.Load() != 0 {
		t.Fatal("private key material must be rejected before registration")
	}
	wrong = batch
	wrong.Node.Binding.NodeID = "other"
	if _, err := lite.Report(t.Context(), policy, token, wrong); err == nil || requests.Load() != 0 {
		t.Fatal("stale namespace must fail before registration")
	}
	untrusted := policy
	untrusted.VerifyTailnetPeer = func(context.Context, netip.Addr, string) error { return errors.New(token.Value()) }
	_, err := lite.Report(t.Context(), untrusted, token, batch)
	if !errors.Is(err, sdk.ErrPeerVerificationFailed) || strings.Contains(err.Error(), token.Value()) || requests.Load() != 0 {
		t.Fatal("unexpected peer must not receive credentials or expose them in an error")
	}
	if ack, err := lite.Report(t.Context(), policy, token, batch); err == nil || ack.AckedThroughSeq != 0 || requests.Load() != 2 {
		t.Fatalf("mismatched ACK check (requests=%d failed=%t nonzero_acked_sequence=%t errno=%d)", requests.Load(), err != nil, ack.AckedThroughSeq != 0, lite.TransportErrnoForTest(err))
	}
}

func TestReportSchemeCVerifiesCertificateBeforeRegistration(t *testing.T) {
	cfg, batch, token := reportFixture(t)
	cfg.Namespace.Channel = protocol.TransportModeSchemeCPublicDomainHTTPS
	cfg.Namespace.ServerURL = "https://example.com:8080"
	batch.TargetNamespaceKey = cfg.Namespace.Key()
	db, err := storage.Open(t.Context(), filepath.Join(t.TempDir(), "server.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	h, err := server.NewPrivateHandler(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.TLS == nil || r.TLS.ServerName != "example.com" || r.Host != "example.com:8080" {
			t.Error("missing TLS or lost the verified domain")
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	policy := sdk.DialPolicyConfig{
		TransportMode: cfg.Namespace.Channel, ServerBaseURL: cfg.Namespace.ServerURL,
		ServerTailnetIP: "100.64.0.20", ExpectedServerNodeID: "server",
		RootCAs: x509.NewCertPool(), TailnetDialer: loopbackDialer(ts.Listener.Addr().String()),
		VerifyTailnetPeer: func(_ context.Context, ip netip.Addr, node string) error {
			if ip.String() != "100.64.0.20" || node != "server" {
				return errors.New("wrong server")
			}
			return nil
		},
	}
	_, err = lite.Report(t.Context(), policy, token, batch)
	var untrusted x509.UnknownAuthorityError
	if !errors.As(err, &untrusted) || requests.Load() != 0 || strings.Contains(err.Error(), token.Value()) {
		t.Fatalf("expected certificate rejection before HTTP (requests=%d unknown_authority=%t failed=%t errno=%d)", requests.Load(), errors.As(err, &untrusted), err != nil, lite.TransportErrnoForTest(err))
	}
	// Trust only the ephemeral httptest certificate, never a system CA change.
	policy.RootCAs.AddCert(ts.Certificate())
	ack, err := lite.Report(t.Context(), policy, token, batch)
	if err != nil || ack.AckedThroughSeq != 1 || requests.Load() != 2 {
		t.Fatalf("verified upload failed (requests=%d acknowledged=%t failed=%t errno=%d)", requests.Load(), ack.AckedThroughSeq == 1, err != nil, lite.TransportErrnoForTest(err))
	}
}
