package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const receiptRoute = webPrefix + "receipts"

func deliveryForTest(t *testing.T, f *webTest, b *browserTest, route string) storage.DeliveryWindow {
	t.Helper()
	w := f.request(t, b, route, nil, 200)
	var v storage.DeliveryWindow
	decoder := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&v); err != nil || v.ServerTime.IsZero() || v.Samples == nil || len(v.Samples) > 4 {
		t.Fatalf("invalid or unbounded receipt evidence: %v", err)
	}
	return v
}

func TestPrivateDeliveryWindow(t *testing.T) {
	f, browser := collectorFixture(t, false)
	if n := len(deliveryForTest(t, f, browser, receiptRoute).Samples); n != 0 {
		t.Fatalf("invented %d samples", n)
	}
	from := machinePeer("100.64.0.4", f.agent)
	start := time.Now().UTC().Add(-2 * time.Hour)
	for i := 1; i <= 6; i++ {
		reg, b := collectorSample(f.cfg.Namespace, f.cfg.AgentID, "100.64.0.4", "peer", protocol.PathTypeDirectIPv4, start.Add(time.Duration(i)*30*time.Second))
		if i == 1 {
			f.request(t, browser, registerPath, mustJSON(t, reg), 204, from)
		}
		b.BatchID = "sample-" + strconv.Itoa(i)
		b.IdempotencyKey.Sequence = uint64(i)
		d := b.Node.LatestDiagnostic
		d.SnapshotID = b.BatchID
		d.MonotonicOffsetNS = int64(i) * int64(30*time.Second)
		if i == 6 {
			b.IdempotencyKey.SessionID = "new-session"
			b.IdempotencyKey.Sequence = 1
			d.MonotonicOffsetNS = int64(time.Second)
		}
		b.SentAt = time.Now().UTC()
		f.request(t, browser, ingestPath, mustJSON(t, b), 200, from)
		if i == 5 {
			f.request(t, browser, ingestPath, mustJSON(t, b), 200, from)
		}
	}
	v := deliveryForTest(t, f, browser, receiptRoute)
	if len(v.Samples) != 4 {
		t.Fatalf("wrong delivery count: %d", len(v.Samples))
	}
	for i, p := range v.Samples {
		if !p.SampledAt.Equal(start.Add(time.Duration(i+3)*30*time.Second)) || p.ReceivedAt.Before(start.Add(time.Hour)) || p.ReceivedAt.After(v.ServerTime) {
			t.Fatal("sample, duplicate or receipt outside expected range", i)
		}
		expected := "first"
		if i == 3 {
			expected = "session"
		} else if i > 0 {
			expected = "advanced"
			if !p.ReceivedAt.After(v.Samples[i-1].ReceivedAt) {
				expected = "unordered"
			}
		}
		if p.Relation != expected {
			t.Fatalf("point %d got %s want %s", i, p.Relation, expected)
		}
	}
	if later, err := f.db.RecentDeliveries(t.Context(), f.cfg.Namespace, f.cfg.AgentID, v.ServerTime.Add(8*24*time.Hour)); err != nil || len(later.Samples) != 0 {
		t.Fatal("retention", err)
	}
	other := f.cfg.Namespace
	other.InstanceID = "other-instance"
	if wrong, err := f.db.RecentDeliveries(t.Context(), other, f.cfg.AgentID, v.ServerTime); err != nil || len(wrong.Samples) != 0 {
		t.Fatal("namespace isolation", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.db.RecentDeliveries(ctx, f.cfg.Namespace, f.cfg.AgentID, v.ServerTime); !errors.Is(err, context.Canceled) {
		t.Fatal("did not honor request cancellation", err)
	}
}

func TestPrivateDeliveryGrant(t *testing.T) {
	f, browser := collectorFixture(t, true)
	token := collectorToken()
	id, ns := ingest.CollectorIdentity(f.cfg.Namespace, "second", sha256.Sum256([]byte(token)))
	writer := machinePeer("100.64.0.5", token)
	decision := mustJSON(t, map[string]string{"agent_id": id})
	route := webPrefix + "collectors/" + id + "/receipts"
	f.request(t, browser, rosterPath+"/request", mustJSON(t, map[string]string{"value": ns.Key()}), 200, writer)
	f.request(t, browser, route, nil, 404)
	f.request(t, browser, approvePath, decision, 204)
	reg, b := collectorSample(ns, id, "100.64.0.5", "peer", protocol.PathTypeDirectIPv4, time.Now().UTC().Add(-time.Minute))
	f.request(t, browser, registerPath, mustJSON(t, reg), 204, writer)
	f.request(t, browser, ingestPath, mustJSON(t, b), 200, writer)
	if len(deliveryForTest(t, f, browser, receiptRoute).Samples) != 0 || len(deliveryForTest(t, f, browser, route).Samples) != 1 {
		t.Fatal("collector evidence mixed")
	}
	f.request(t, browser, revokePath, decision, 204)
	f.request(t, browser, route, nil, 404)
}

func TestPrivateDeliveryPermissions(t *testing.T) {
	f := makeWebTest(t, false)
	access, err := storage.OpenCollectorAccess(t.Context(), filepath.Join(t.TempDir(), "collectors.sqlite"), WebScope(f.cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := access.Close(); err != nil {
			t.Error(err)
		}
	})
	f.cfg.Collectors = access
	f.restart(t)
	password, second := rand.Text(), rand.Text()
	admin := signInAs(t, f, "owner", password, true)
	f.request(t, admin, webPrefix+"accounts", mustJSON(t, accountChange{"create", "reader", password, second}), 204)
	viewer := signInAs(t, f, "reader", second, false)
	f.request(t, viewer, receiptRoute, nil, 403)
	for i := 0; i < historyBudget().max; i++ {
		f.request(t, admin, receiptRoute, nil, 200)
	}
	f.request(t, admin, receiptRoute, nil, 429)
	public := dashboardAPI{public: true, cfg: f.cfg}
	w := httptest.NewRecorder()
	public.read(w, httptest.NewRequest(http.MethodGet, receiptRoute, nil), time.Now())
	if w.Code != 404 {
		t.Fatal("public route exposed")
	}
}
