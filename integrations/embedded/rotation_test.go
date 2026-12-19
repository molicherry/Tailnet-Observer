package embedded

import (
	"bytes"
	"context"
	"crypto/sha256"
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

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

type secondCore struct{ *testCore }

func (a secondCore) Verify(ctx context.Context, node string, ip netip.Addr, server string) error {
	if node != "phone" || ip.String() != a.pin || server != "standby" {
		return errors.New("wrong second identity")
	}
	return ctx.Err()
}

func (a secondCore) Capture(ctx context.Context) (Frame, error) {
	f, err := a.testCore.Capture(ctx)
	if err != nil {
		return Frame{}, err
	}
	f.Source = "mc-" + strings.Repeat("d", 32)
	f.Peers["other"].Paths[protocol.PathTypePeerRelay] = protocol.PathCounters{TxBytes: 807, TxPackets: 4}
	return f, nil
}

// The primary writer has already persisted a queued record and stopped.
// Use the same application storage across a profile change. Neither the
// old grant nor its pending stream may follow a new, independently approved
// destination. The caller subsequently switches back and drains the old queue.
func checkTargetChange(t *testing.T, primary Config, oldQueue string, original []byte) {
	t.Helper()
	ctx := t.Context()
	const pin = "100.64.0.3"
	ns := protocol.NamespaceBinding{LocalNodeID: "other-primary", ServerNodeID: "standby", TailnetID: "second-network", InstanceID: "main", ServerURL: "http://" + pin + ":8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	host := secondCore{&testCore{pin: pin}}
	cfg := primary
	cfg.Server, cfg.ServerNodeID = ns.ServerURL, ns.ServerNodeID
	if err := Run(ctx, cfg, host); !errors.Is(err, ingest.ErrEmbeddedBinding) || host.dials.Load() != 0 {
		t.Fatal("stale grant followed a new target")
	}
	token, g, err := ingest.IssueEmbedded(ns, pin, "phone")
	if err != nil {
		t.Fatal("second grant", err)
	}
	defer token.Clear()
	defer g.Bearer.Clear()
	cfg.Token = token
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "metrics.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	p := server.PrivateConfig{Namespace: ns, AgentID: "main", ReaderNodeID: "reader", AgentDigest: sha256.Sum256([]byte("second-writer")), ReaderDigest: sha256.Sum256([]byte("second-reader")),
		WhoIs: func(context.Context, string) (string, error) { return "phone", nil }}
	access, err := storage.OpenCollectorAccess(ctx, filepath.Join(t.TempDir(), "access.sqlite"), server.WebScope(p))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := access.Close(); err != nil {
			t.Error(err)
		}
	}()
	p.Collectors = access
	if state, err := access.RequestMode(ctx, ns, "phone", sha256.Sum256([]byte(g.Bearer.Value())), time.Now(), protocol.AgentModeEmbedded); err != nil || state != "pending" {
		t.Fatal("second grant request", err)
	}
	if err := access.Decide(ctx, g.Agent, "approve", time.Now()); err != nil {
		t.Fatal(err)
	}
	handler, err := server.NewPrivateHandler(db, p)
	if err != nil {
		t.Fatal(err)
	}
	batches := make(chan struct{}, 1)
	var delivered atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "100.64.0.2:7777"
		want := "Bearer " + g.Bearer.Value()
		if r.URL.Path == "/api/v1/collectors/embedded/verify" {
			want = ""
		}
		if r.Header.Get("Authorization") != want {
			t.Error("incorrect credential on second target")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
		if r.URL.Path == "/api/v1/telemetry/batch" && delivered.Add(1) == 1 {
			batches <- struct{}{}
		}
	}))
	defer srv.Close()
	host.target = srv.Listener.Addr().String()
	live, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- Run(live, cfg, host) }()
	select {
	case <-batches:
	case err := <-done:
		t.Fatalf("new target writer stopped early: %v", err)
	case <-live.Done():
		stop()
		<-done
		t.Fatal("no second target batch")
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("second target cancellation", err)
	}
	hist, err := db.LinkHistory(ctx, g.Namespace, g.Agent, "other", time.Now().UTC())
	if err != nil || hist.Samples != 1 || delivered.Load() != 1 {
		t.Fatal("misrouted backlog", err)
	}
	rows, err := db.Nodes(ctx, ns.TailnetID)
	if err != nil || len(rows) != 1 || rows[0].Snapshot == nil || rows[0].Snapshot.Core == nil ||
		rows[0].Snapshot.Core.Peers["other"].Paths[protocol.PathTypePeerRelay].TxBytes != 807 {
		t.Fatal("second target received the previous observation")
	}
	path := filepath.Join(cfg.StateDir, "observer-private", g.Agent+".sqlite")
	if path == oldQueue {
		t.Fatal("queue path reused")
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		t.Fatal("new queue missing")
	}
	if after, err := os.ReadFile(oldQueue); err != nil || !bytes.Equal(original, after) {
		t.Fatal("previous queue modified by new target")
	}
}
