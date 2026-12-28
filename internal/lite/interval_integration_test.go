package lite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	collector "github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestOnlyLatestReceiptSchedules(t *testing.T) {
	now := time.Now()
	s := sampler{lastBatch: "latest", lastSample: now}
	result := deliveryResult{private: true, reportSeconds: 15, passiveV1: true, relaysV1: true, serverVersion: "24e"}
	for _, tc := range []struct {
		batch  string
		age    time.Duration
		accept bool
	}{
		{"", 0, false}, {"old", time.Millisecond, false}, {"latest", -time.Nanosecond, false},
		{"latest", time.Second, true}, {"latest", 30 * time.Second, false},
	} {
		d := s.liveReceipt(tc.batch, now.Add(tc.age), 30*time.Second, result)
		if d.private != tc.accept || d.passiveV1 != tc.accept || d.relaysV1 != tc.accept || (d.serverVersion == "24e") != tc.accept ||
			(d.reportSeconds == 15) != tc.accept || d.err != nil {
			t.Fatal("invalid live decision", tc)
		}
	}
}

// Exercise the actual SQLite setting, private dashboard, registration,
// compressed SDK delivery and outbox. Only the network and tick source are
// synthetic. A newer sample is queued before the first receipt returns.
func TestReportingChangeThroughPrivateACK(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(map[bool]string{false: "Lite", true: "Full"}[full], func(t *testing.T) {
			cfg, _ := continuousFixture(t)
			primary := cfg.Namespace
			sum := sha256.Sum256([]byte(rand.Text()))
			cfg.Token = protocol.NewSecretString(hex.EncodeToString(sum[:]))
			defer cfg.Token.Clear()
			digest := sha256.Sum256([]byte(cfg.Token.Value()))
			if full {
				core, _ := coreFixture(t, true)
				primary.LocalNodeID, primary.InstanceID = "primary", "main"
				cfg.AgentID, cfg.Namespace = ingest.WriterIdentity(primary, "sender", digest, true)
				cfg.Collect = core.Collect
				var sample uint64
				cfg.ReadCore = func(ctx context.Context) (collector.Frame, error) {
					f, err := core.ReadCore(ctx)
					sample++
					peer := f.Peers["other"]
					peer.Selected, peer.RelayName = protocol.PathTypePeerRelay, "lab-hop"
					f.Peers["other"] = peer
					f.Quality = map[string]collector.Reading{"other": {
						Received: 98 * sample, Missing: 2 * sample, Path: protocol.PathTypePeerRelay,
						Pongs: 2 * sample, RTTUS: []uint32{17000, 21000},
					}}
					return f, err
				}
			}
			pc := server.PrivateConfig{Namespace: primary, AgentID: "agent", ReaderNodeID: "reader",
				AgentDigest: digest, ReaderDigest: sha256.Sum256([]byte("reader")),
				WhoIs: func(context.Context, string) (string, error) { return "sender", nil },
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			dir := t.TempDir()
			db, err := storage.Open(ctx, filepath.Join(dir, "private.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if e := db.Close(); e != nil {
					t.Error(e)
				}
			}()
			if full {
				pc.AgentDigest = sha256.Sum256([]byte("primary"))
				pc.Collectors, err = storage.OpenCollectorAccess(ctx, filepath.Join(dir, "grants.sqlite"), server.WebScope(pc))
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if e := pc.Collectors.Close(); e != nil {
						t.Error(e)
					}
				}()
				if pending, e := pc.Collectors.RequestWriter(ctx, primary, "sender", digest, time.Now(), true); e != nil || pending != "pending" {
					t.Fatal("request", e)
				}
				if e := pc.Collectors.Decide(ctx, cfg.AgentID, "approve", time.Now()); e != nil {
					t.Fatal(e)
				}
			}
			auth, err := storage.OpenWebAuth(ctx, filepath.Join(dir, "web.sqlite"), server.WebScope(pc))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if e := auth.Close(); e != nil {
					t.Error(e)
				}
			}()
			if err = auth.SetReportSeconds(ctx, 30, 10); err != nil {
				t.Fatal(err)
			}
			h, err := server.NewPrivateDashboard(db, pc, auth, fstest.MapFS{"index.html": {Data: []byte("fixture")}})
			if err != nil {
				t.Fatal(err)
			}
			ticks := make(chan time.Time)
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.RemoteAddr = "100.64.0.2:1234"
				var request int32
				if r.URL.Path == "/api/v1/telemetry/batch" {
					request = count.Add(1)
					want := "30"
					if request == 3 {
						want = "15"
					}
					if got := r.Header.Get("X-Observer-Sample-Seconds"); got != want {
						t.Errorf("upload %d reported %q, want %q", request, got, want)
					}
				} else if r.Header.Get("X-Observer-Sample-Seconds") != "" {
					t.Error("period attached to registration")
				}
				if request == 1 {
					rec := httptest.NewRecorder()
					h.ServeHTTP(rec, r)
					if rec.Code != 200 {
						t.Errorf("first upload HTTP %d", rec.Code)
						cancel()
						return
					}
					if e := auth.SetReportSeconds(ctx, 10, 15); e != nil {
						t.Error(e)
						cancel()
						return
					}
					select {
					case ticks <- time.Now():
					case <-ctx.Done():
						return
					}
					for k, v := range rec.Header() {
						w.Header()[k] = v
					}
					if _, e := w.Write(rec.Body.Bytes()); e != nil {
						t.Error("first receipt lost")
					}
					return
				}
				h.ServeHTTP(w, r)
			}))
			defer srv.Close()
			cfg.Policy.TailnetDialer = loopDial(srv.Listener.Addr().String())
			trackTestDials(t, &cfg)
			var intervals []time.Duration
			acks := 0
			cfg.Notify = func(msg string) {
				if strings.HasSuffix(msg, "snapshot acknowledged") {
					acks++
					if full {
						nodes, e := db.Nodes(ctx, primary.TailnetID)
						if e != nil || len(nodes) != 1 || nodes[0].Snapshot == nil || nodes[0].Snapshot.Core == nil {
							t.Error("missing accepted Full snapshot", e)
							cancel()
							return
						}
						other := nodes[0].Snapshot.Core.Peers["other"]
						if nodes[0].ClientVersion != buildversion.Current || (other.RelayName == "lab-hop") != (acks == 3) {
							t.Error("client version or private relay negotiation inconsistent", acks)
						}
						p := other.Passive
						if acks < 3 && p != nil {
							t.Error("used a stale receipt to enable the extension")
						}
						// Each snapshot brackets its status call with two reads.
						// Both reads advance counters, only the final two RTTs survive.
						if acks == 3 && (p == nil || p.Positions != 200 || p.Missing != 4 || !p.Limited ||
							p.Path != protocol.PathTypePeerRelay || !slices.Equal(p.RTTUS, []uint32{17000, 21000})) {
							t.Errorf("missing negotiated interval in actual server snapshot: %+v", p)
						}
					}
					if acks == 2 {
						go func() {
							select {
							case ticks <- time.Now():
							case <-ctx.Done():
							}
						}()
					}
					if acks == 3 {
						cancel()
					}
				}
			}
			cfg.Acknowledged = func(version string) {
				if acks == 0 && version != "" || acks > 0 && version != buildversion.Current {
					t.Error("stale or missing server version in live acknowledgement", acks)
				}
				cfg.Notify("snapshot acknowledged")
			}
			err = scheduled(ctx, cfg, ticks, func(d time.Duration) { intervals = append(intervals, d) })
			if !errors.Is(err, context.Canceled) || acks != 3 || count.Load() != 3 || !slices.Equal(intervals, []time.Duration{15 * time.Second}) {
				t.Fatalf("outbox ack count %d, uploads %d, schedule %v, error=%T deadline=%t",
					acks, count.Load(), intervals, err, errors.Is(err, context.DeadlineExceeded))
			}
		})
	}
}
