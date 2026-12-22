package lite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

// Exercise the actual private writer, registration, SDK, both SQLite
// databases and history reader. Only the Tailnet transport, WhoIs, daemon
// frames, source address and test TLS certificate are synthetic.
func TestFullOfflineRecovery(t *testing.T) {
	for _, secure := range []bool{false, true} {
		t.Run(map[bool]string{false: "A", true: "C"}[secure], func(t *testing.T) {
			ctx := t.Context()
			cfg, f := coreFixture(t, true)
			if secure {
				cfg.Namespace.Channel = protocol.TransportModeSchemeCPublicDomainHTTPS
				cfg.Namespace.ServerURL = "https://example.com:8080"
				cfg.Policy.TransportMode, cfg.Policy.ServerBaseURL, cfg.Policy.AllowTailnetHTTP = cfg.Namespace.Channel, cfg.Namespace.ServerURL, false
				cfg.Policy.RootCAs = x509.NewCertPool()
			}
			primary := cfg.Namespace
			primary.LocalNodeID, primary.InstanceID = "primary", "main"
			sum := sha256.Sum256([]byte(rand.Text()))
			cfg.Token = protocol.NewSecretString(hex.EncodeToString(sum[:]))
			defer cfg.Token.Clear()
			digest := sha256.Sum256([]byte(cfg.Token.Value()))
			cfg.AgentID, cfg.Namespace = ingest.WriterIdentity(primary, "sender", digest, true)
			private := server.PrivateConfig{Namespace: primary, AgentID: "agent", ReaderNodeID: "reader",
				AgentDigest: sha256.Sum256([]byte("main")), ReaderDigest: sha256.Sum256([]byte("reader")),
				WhoIs: func(context.Context, string) (string, error) { return "sender", nil },
			}
			db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "metrics.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			access, err := storage.OpenCollectorAccess(ctx, filepath.Join(t.TempDir(), "grants.sqlite"), server.WebScope(private))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := access.Close(); err != nil {
					t.Error(err)
				}
			})
			private.Collectors = access
			agent := cfg.AgentID
			state, err := access.RequestWriter(ctx, primary, "sender", digest, time.Now(), true)
			if err != nil || state != "pending" {
				t.Fatal("sender grant", err)
			}
			if err := access.Decide(ctx, agent, "approve", time.Now()); err != nil {
				t.Fatal(err)
			}
			handler, err := server.NewPrivateHandler(db, private)
			if err != nil {
				t.Fatal(err)
			}
			var uploads, requests atomic.Int32
			var lost atomic.Bool
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if secure && (r.TLS == nil || r.TLS.ServerName != "example.com") {
					t.Error("TLS identity lost")
				}
				r.RemoteAddr = "100.64.0.2:1234"
				if r.URL.Path == "/api/v1/telemetry/batch" && uploads.Add(1) == 2 {
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, r)
					if rec.Code != 200 {
						t.Errorf("commit returned %d", rec.Code)
					} else {
						lost.Store(true)
					}
					http.Error(w, "synthetic-private-marker", http.StatusServiceUnavailable)
					return
				}
				handler.ServeHTTP(w, r)
			})
			srv := httptest.NewUnstartedServer(h)
			if secure {
				srv.StartTLS()
			} else {
				srv.Start()
			}
			defer srv.Close()
			if !cfg.valid() {
				t.Fatal("invalid Full configuration")
			}
			q, s := testOutbox(t, cfg), newSampler()
			start := time.Now().UTC().Add(-2 * time.Hour)
			s.start = start.Add(-sampleInterval)
			paths := []protocol.PathType{protocol.PathTypeDirectIPv4, protocol.PathTypeDERP, protocol.PathTypePeerRelay, protocol.PathTypeDirectIPv6, protocol.PathTypeDirectIPv4}
			for i, path := range paths {
				now := start.Add(time.Duration(i) * sampleInterval)
				node, err := cfg.Collect(ctx)
				if err != nil {
					t.Fatal(err)
				}
				b := s.batch(q, node, now)
				b.Node.LatestDiagnostic.OfflineCacheStatus = protocol.OfflineCacheEmpty
				p := f.Peers["other"]
				p.Selected = path
				if i != 0 {
					f.Cursor = uint64(i)
					f.Events = []full.Change{{Sequence: f.Cursor, Peer: "other", At: now.Add(-time.Second), AgeNS: int64(time.Second), Previous: paths[i-1], Current: path}}
					p.Paths[path] = protocol.PathCounters{TxPackets: 1, RxPackets: 2, TxBytes: 100, RxBytes: 300}
				}
				f.Peers["other"] = p
				if err := s.core.Attach(b, *f); err != nil {
					t.Fatal(err)
				}
				if gap, err := q.record(ctx, now, b); err != nil || gap {
					t.Fatalf("store %d: %v, gap=%t", i, err, gap)
				}
			}
			// Unreachable route. A retry must keep the exact snapshot and stay private.
			id, head, err := q.first(ctx, time.Now())
			if err != nil || head == nil {
				t.Fatal("missing initial snapshot", err)
			}
			delivery := newDelivery(s.session)
			defer delivery.scrub()
			result := delivery.deliver(ctx, &cfg, *head, func(context.Context, *sdk.VerifiedHTTPClient, protocol.SecretString, protocol.TelemetryBatch) (protocol.BatchAck, error) {
				t.Error("Full attempted public delivery")
				return protocol.BatchAck{}, errors.New("forbidden")
			})
			if result.err == nil || requests.Load() != 0 {
				t.Fatal("unreachable route accepted")
			}
			dials := &testDialStats{dialer: loopDial(srv.Listener.Addr().String())}
			cfg.Policy.TailnetDialer = dials
			if secure {
				_, err := Report(ctx, cfg.Policy, cfg.Token, *head)
				var cert x509.UnknownAuthorityError
				if requests.Load() != 0 {
					t.Fatalf("untrusted TLS reached the HTTP handler: requests=%d", requests.Load())
				}
				if !errors.As(err, &cert) {
					t.Fatalf("TLS authority check not verified: error=%T dials=%d failed_dials=%d errno=%d",
						err, dials.attempts.Load(), dials.failed.Load(), dials.lastErrno.Load())
				}
				cfg.Policy.RootCAs.AddCert(srv.Certificate())
			}
			var retryID int64
			var retryDigest string
			for i := 0; i < len(paths); i++ {
				row, b, err := q.first(ctx, time.Now())
				if err != nil || b == nil || b.IdempotencyKey.Sequence != uint64(i+1) || !b.Node.LatestDiagnostic.CapturedAt.Equal(start.Add(time.Duration(i)*sampleInterval)) {
					t.Fatalf("replay order at %d: %v", i, err)
				}
				if i == 0 && (row != id || b.PayloadSHA256 != head.PayloadSHA256) {
					t.Fatal("unavailable route mutated backlog")
				}
				if i == 1 {
					failed, err := Report(ctx, cfg.Policy, cfg.Token, *b)
					if err == nil || failed.AckedThroughSeq != 0 || !lost.Load() || strings.Contains(err.Error(), "synthetic-private-marker") {
						t.Fatalf("lost receipt not verified: error=%T committed=%t uploads=%d failed_dials=%d errno=%d",
							err, lost.Load(), uploads.Load(), dials.failed.Load(), dials.lastErrno.Load())
					}
					retryID, retryDigest = row, b.PayloadSHA256
					if err := q.close(); err != nil {
						t.Fatal(err)
					}
					data, err := os.ReadFile(cfg.QueuePath)
					if err != nil || bytes.Contains(data, []byte(cfg.Token.Value())) {
						t.Fatal("queue confidentiality", err)
					}
					q = testOutbox(t, cfg)
					row, b, err = q.first(ctx, time.Now())
					if err != nil || row != retryID || b == nil || b.PayloadSHA256 != retryDigest {
						t.Fatal("restart mutated queue", err)
					}
				}
				ack, err := Report(ctx, cfg.Policy, cfg.Token, *b)
				if err != nil || ack.AckedThroughSeq != uint64(i+1) || (i == 1 && ack.DuplicateCount != 1) || (i > 1 && ack.AcceptedCount != 1) {
					t.Fatalf("replay %d: error=%T acked=%d accepted=%d duplicates=%d uploads=%d failed_dials=%d errno=%d",
						i, err, ack.AckedThroughSeq, ack.AcceptedCount, ack.DuplicateCount, uploads.Load(), dials.failed.Load(), dials.lastErrno.Load())
				}
				if err := q.acknowledge(ctx, row); err != nil {
					t.Fatal(err)
				}
			}
			if _, b, err := q.first(ctx, time.Now()); err != nil || b != nil || uploads.Load() != 6 {
				t.Fatal("failed to drain exact backlog", err)
			}
			report, err := db.LinkHistory(ctx, cfg.Namespace, agent, "other", time.Now().UTC())
			if err != nil || report.Samples != 5 || report.Traffic == nil || report.Traffic.Intervals != 4 || report.Traffic.Breaks != 0 ||
				report.Traffic.EventGaps != 0 || len(report.Traffic.Events) != 4 || len(report.Traffic.Paths) != 4 || report.Traffic.CoveredMS != 120000 {
				t.Fatalf("history after restart: error=%v samples=%d traffic=%+v", err, report.Samples, report.Traffic)
			}
			for _, p := range report.Traffic.Paths {
				if p.TxBytes != 100 || p.RxBytes != 300 || p.TxPackets != 1 || p.RxPackets != 2 {
					t.Fatal("incorrect replay delta", p)
				}
			}
			for i, e := range report.Traffic.Events {
				if e.Previous != paths[i] || e.Current != paths[i+1] || !e.At.Equal(start.Add(time.Duration(i+1)*sampleInterval-time.Second)) {
					t.Fatal("event time or direction lost", i)
				}
			}
			if err := access.Decide(ctx, agent, "revoke", time.Now()); err != nil {
				t.Fatal(err)
			}
			// This new registration starts after revocation, so authorization
			// must fail with 401. A 403 at commit time is a different case.
			before := requests.Load()
			_, err = Report(ctx, cfg.Policy, cfg.Token, *head)
			var rejected *sdk.UploadError
			if !errors.As(err, &rejected) {
				t.Fatalf("missing registration rejection: error=%T requests=%d uploads=%d failed_dials=%d errno=%d",
					err, requests.Load()-before, uploads.Load(), dials.failed.Load(), dials.lastErrno.Load())
			}
			if rejected.Kind != sdk.FailureAuthRejected || rejected.StatusCode != http.StatusUnauthorized ||
				requests.Load() != before+1 || uploads.Load() != 6 {
				t.Fatalf("revocation not verified: status=%d kind=%v requests=%d uploads=%d",
					rejected.StatusCode, rejected.Kind, requests.Load()-before, uploads.Load())
			}
		})
	}
}

func TestFullOfflineBlockedTransportAndEviction(t *testing.T) {
	cfg, _ := coreFixture(t, true)
	defer cfg.Token.Clear()
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	ticks := make(chan time.Time, 4)
	var checks atomic.Int32
	cfg.Policy.VerifyTailnetPeer = func(c context.Context, _ netip.Addr, _ string) error {
		checks.Add(1)
		for range cap(ticks) {
			ticks <- time.Now()
		}
		<-c.Done()
		return c.Err()
	}
	collect := cfg.Collect
	count := 0
	cfg.Collect = func(c context.Context) (protocol.NodeSnapshot, error) {
		count++
		if count == 5 {
			stop()
		}
		return collect(c)
	}
	if err := runContinuous(ctx, cfg, ticks); !errors.Is(err, context.Canceled) || checks.Load() != 1 || count != 5 {
		t.Fatal("blocked delivery stalled sampler", err, count)
	}
	q := testOutbox(t, cfg)
	var n int
	var largest int64
	if err := q.db.QueryRowContext(t.Context(), "SELECT count(*),max(length(payload)) FROM pending").Scan(&n, &largest); err != nil || n != 4 {
		t.Fatal("lost buffered samples", n, err)
	}
	first, _, err := q.first(t.Context(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	q.maxBytes = largest + 256
	notices := 0
	cfg.Notify = func(msg string) {
		if strings.Contains(msg, "evicted") {
			notices++
		}
	}
	if err := newSampler().sample(t.Context(), q, &cfg); err != nil {
		t.Fatal(err)
	}
	if err := q.acknowledge(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	row, b, err := q.first(t.Context(), time.Now())
	if err != nil || row <= first || b == nil || b.Node.Core == nil || b.Node.LatestDiagnostic.OfflineCacheStatus != protocol.OfflineCacheDegradedDropped || notices != 1 {
		t.Fatal("late ACK, queue overflow or gap lost", err)
	}
	if err := q.db.QueryRowContext(t.Context(), "SELECT count(*) FROM pending").Scan(&n); err != nil || n != 1 {
		t.Fatal("unbounded queue", n, err)
	}
}
