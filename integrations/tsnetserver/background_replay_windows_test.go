//go:build windows && observer_windows_full

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	wc "github.com/molicherry/Tailnet-Observer/internal/wincollector"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Exercise the production sender, DPAPI and receiver over a private memory
// connection. Only the network adapter readings and service control are
// simulated. The child dies after the database commit, before an ACK can
// reach the client. Both sides must recover their own SQLite journals.
type deliveryEvidence struct {
	crashTo            string
	prior              [32]byte
	replay, fresh, bad atomic.Int32
	onReplay           chan chan struct{}
}

func (d *deliveryEvidence) observe(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/telemetry/batch" {
			h.ServeHTTP(w, r)
			return
		}
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		var ack protocol.BatchAck
		// A heartbeat contains zero events. Both accepted_count and
		// duplicate_count must be zero even for a durable replay. Compare the
		// complete batch identity and independently count the persisted samples.
		if rw.Code != http.StatusOK || json.Unmarshal(rw.Body.Bytes(), &ack) != nil ||
			ack.QuarantinedCount != 0 || ack.ConflictCount != 0 || ack.BatchID == "" ||
			ack.IdempotencyKey.SessionID == "" || ack.AckedThroughSeq == 0 ||
			ack.IdempotencyKey.Sequence != ack.AckedThroughSeq || ack.AcceptedCount != 0 || ack.DuplicateCount != 0 {
			d.bad.Add(1)
		} else {
			ids, err := json.Marshal([]any{ack.BatchID, ack.IdempotencyKey})
			digest := sha256.Sum256(ids)
			switch {
			case err != nil:
				d.bad.Add(1)
			case d.crashTo != "":
				file, err := os.OpenFile(d.crashTo, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
				if err != nil {
					os.Exit(39)
				}
				n, err := file.Write(digest[:])
				if err != nil || n != len(digest) || file.Sync() != nil || file.Close() != nil {
					os.Exit(39)
				}
				os.Exit(38)
			case digest == d.prior && d.fresh.Load() == 0:
				d.replay.Add(1)
				// Hold only the duplicate ACK. The receiver has completed its
				// transaction but the writer cannot send the next batch yet.
				if d.onReplay != nil {
					resume := make(chan struct{})
					select {
					case d.onReplay <- resume:
						select {
						case <-resume:
						case <-r.Context().Done():
							d.bad.Add(1)
						}
					case <-r.Context().Done():
						d.bad.Add(1)
					}
				}
			case digest != d.prior && d.replay.Load() == 1:
				d.fresh.Add(1)
			default:
				d.bad.Add(1)
			}
		}
		for key, values := range rw.Header() {
			w.Header()[key] = values
		}
		w.WriteHeader(rw.Code)
		if _, err := w.Write(rw.Body.Bytes()); err != nil {
			d.bad.Add(1)
		}
	})
}

func (d *deliveryEvidence) counts() [3]int32 {
	return [3]int32{d.fresh.Load(), d.replay.Load(), d.bad.Load()}
}

type receiptWindow struct {
	sampled, fresh, reporting time.Time
}

// Query the independent read-only API. Neither a resend nor its receipt
// may move the sample timestamp or extend the original freshness window.
func (b *bootFixture) window(ctx context.Context) (receiptWindow, error) {
	r, err := readRoster(ctx, b.lab.base, b.lab.reader)
	if err != nil {
		return receiptWindow{}, err
	}
	for _, row := range r.Sources {
		if row.Delivery != nil || row.ClientVersion != "" {
			return receiptWindow{}, errors.New("administrative fields exposed to a reader")
		}
		if row.AgentID != b.writer.AgentID {
			continue
		}
		if !row.Registered || row.InstanceID != b.writer.Namespace.InstanceID || row.NodeID != b.writer.Namespace.LocalNodeID ||
			row.Mode != protocol.AgentModeFull || row.SampledAt == nil || row.FreshUntil == nil || row.ReportingUntil == nil ||
			!row.FreshUntil.After(*row.SampledAt) || !row.ReportingUntil.After(*row.SampledAt) {
			return receiptWindow{}, errors.New("invalid observation window")
		}
		return receiptWindow{*row.SampledAt, *row.FreshUntil, *row.ReportingUntil}, nil
	}
	return receiptWindow{}, errors.New("source missing")
}

func (w receiptWindow) advances(previous receiptWindow) bool {
	return w.sampled.After(previous.sampled) && w.fresh.After(previous.fresh) && w.reporting.After(previous.reporting)
}

type bootFixture struct {
	root     string
	lab      *collectorTestServer
	writer   liteCredential
	sampled  atomic.Int32
	receipts atomic.Int32
}

// Read the private administrator's report projection independently of the
// roster. It must reflect the committed samples, not upload attempts or ACKs.
func (b *bootFixture) deliveries() ([]storage.DeliveryPoint, error) {
	w, err := b.lab.db.RecentDeliveries(b.lab.ctx, b.writer.Namespace, b.writer.AgentID, time.Now())
	return w.Samples, err
}

func (b *bootFixture) run(ctx context.Context, notify func(string)) (err error) {
	if checkLiteDir(b.root, false) != nil {
		return wc.ErrSetup
	}
	lock, err := lockLite(b.root)
	if err != nil {
		return wc.ErrSetup
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	if ok, e := writerDirectory(b.root); !ok || e != nil {
		return wc.ErrSetup
	}
	c, err := loadWriter(ctx, b.root)
	if err != nil || c != b.writer {
		return wc.ErrSetup
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	report := backgroundEvents(func(event string) {
		if event == wc.Sending {
			b.receipts.Add(1)
		}
		notify(event)
	}, stop)
	cfg, err := writerConfig(b.root, nil, c, withProof(b.lab.base, c), "", "", false, report, echoTarget{}, true)
	if err != nil {
		return wc.ErrSetup
	}
	cfg.Collect = func(context.Context) (protocol.NodeSnapshot, error) {
		b.sampled.Add(1)
		return lite.ParseStatus([]byte(`{"BackendState":"Running","Self":{"ID":"second","OS":"windows","TailscaleIPs":["100.64.0.4"]},"Peer":{"a":{"ID":"sender","Active":true,"CurAddr":"192.0.2.1:1234"}}}`), c.Namespace.TailnetID)
	}
	cfg.ReadCore = func(context.Context) (full.Frame, error) {
		paths := map[protocol.PathType]protocol.PathCounters{}
		for _, k := range protocol.CorePaths() {
			paths[k] = protocol.PathCounters{}
		}
		seq := uint64(b.sampled.Load())
		paths[protocol.PathTypeDirectIPv4] = protocol.PathCounters{TxBytes: 220 * seq, RxBytes: 300 * seq, TxPackets: 2 * seq, RxPackets: 3 * seq}
		return full.Frame{Revision: ingest.WindowsFullRevision, Self: c.Namespace.LocalNodeID, Source: "mc-" + strings.Repeat("b", 32), Peers: map[string]protocol.CorePeer{
			"sender": {Generation: 1, Selected: protocol.PathTypeDirectIPv4, Paths: paths},
		}}, nil
	}
	return backgroundResult(ctx, serveApprovedBackground(run, c, cfg))
}

// The subprocess receives just a disposable private path, never credentials.
func crashAfterBackgroundCommit(t *testing.T, dir string) {
	t.Helper()
	if !filepath.IsAbs(dir) || filepath.Base(dir) != "replay-lab" || checkLiteDir(dir, false) != nil {
		t.Fatal("bad fixture directory")
	}
	root := filepath.Join(dir, "writer")
	if checkLiteDir(root, true) != nil {
		t.Fatal("writer directory")
	}
	proof := &deliveryEvidence{crashTo: filepath.Join(dir, "test-receipt")}
	lab := collectorTestServerAt(t, dir, proof.observe, 20*time.Second)
	target, e := parseJoin([]string{"100.64.0.1", lab.cfg.Namespace.ServerNodeID, lab.cfg.Namespace.TailnetID})
	if e != nil {
		t.Fatal("target")
	}
	target.full = true
	c, e := newWriter(target, liveNode{id: "second", tailnet: lab.cfg.Namespace.TailnetID, ip: netip.MustParseAddr("100.64.0.4")})
	if e != nil || saveWriter(lab.ctx, root, c) != nil {
		t.Fatal("profile")
	}
	b := &bootFixture{root: root, lab: lab, writer: c}
	pending, cancel := context.WithCancel(lab.ctx)
	defer cancel()
	waited := false
	err := b.run(pending, func(event string) {
		if event == wc.Pending {
			waited = true
			cancel()
		}
	})
	if !waited || !errors.Is(err, context.Canceled) || b.sampled.Load() != 0 || proof.counts() != [3]int32{} {
		t.Fatal("pending writer sampled")
	}
	if _, e = os.Lstat(filepath.Join(root, "pending.sqlite")); !os.IsNotExist(e) {
		t.Fatal("queue opened before approval")
	}
	if lab.cfg.Collectors.Decide(lab.ctx, c.AgentID, "approve", time.Now()) != nil {
		t.Fatal("test approval")
	}
	svc := wc.Supervisor{Run: b.run, Publish: func(h wc.Health) error {
		if !h.Valid() || h.LastAck != 0 || h.State == wc.Sending {
			return wc.ErrSetup
		}
		return nil
	}}
	if err := svc.Serve(lab.ctx); err != nil {
		t.Fatal("child stopped before commit")
	}
	t.Fatal("expected abrupt exit")
}

func TestBackgroundRestartAfterCommittedUpload(t *testing.T) {
	const child = "OBSERVER_TEST_BACKGROUND_COMMIT_EXIT"
	if dir := os.Getenv(child); dir != "" {
		crashAfterBackgroundCommit(t, dir)
		return
	}
	dir := filepath.Join(t.TempDir(), "replay-lab")
	if checkLiteDir(dir, true) != nil {
		t.Fatal("secure fixture root")
	}
	self, e := os.Executable()
	if e != nil {
		t.Fatal("executable")
	}
	wait, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(wait, self, "-test.run=^TestBackgroundRestartAfterCommittedUpload$")
	cmd.Env = append(os.Environ(), child+"="+dir)
	var ended *exec.ExitError
	result, e := cmd.CombinedOutput()
	if !errors.As(e, &ended) || ended.ExitCode() != 38 || wait.Err() != nil {
		stage := "unknown stage"
		for _, s := range []string{"bad fixture directory", "writer directory", "target", "profile", "pending writer sampled", "queue opened before approval", "test approval", "child stopped before commit", "expected abrupt exit", "DATA RACE"} {
			if strings.Contains(string(result), s) {
				stage = s
				break
			}
		}
		t.Fatalf("child did not reach durable commit: %v (%s)", e, stage)
	}
	root := filepath.Join(dir, "writer")
	prior, e := os.ReadFile(filepath.Join(dir, "test-receipt"))
	if e != nil || len(prior) != sha256.Size {
		t.Fatal("test receipt missing")
	}
	proof := &deliveryEvidence{prior: [32]byte(prior), onReplay: make(chan chan struct{})}
	lab := collectorTestServerAt(t, dir, proof.observe, 20*time.Second)
	c, e := loadWriter(lab.ctx, root)
	if e != nil || !validWriter(c) || !ingest.FullCollector(c.AgentID) {
		t.Fatal("failed to open committed profile")
	}
	saved := &bootFixture{root: root, lab: lab, writer: c}
	checkHistory := func(want int) {
		t.Helper()
		sel, err := readerSource(lab.ctx, lab.base, lab.reader, c.AgentID)
		if err != nil || !sel.full || sel.ns != c.Namespace {
			t.Fatal("unexpected recovered writer")
		}
		var r server.LinkHistory
		if !readPinnedJSON(lab.ctx, lab.base, lab.reader.Token, sel.prefix+"links/sender/history", http.StatusOK, &r) ||
			!expectedHistory(r, sel.ns, "sender") || r.Samples != want || r.Excluded != 0 {
			t.Fatalf("unexpected committed history: got samples=%d, excluded=%d want=%d", r.Samples, r.Excluded, want)
		}
		if r.Traffic != nil && r.Traffic.Intervals != 0 {
			t.Fatal("crossed a process boundary in traffic history")
		}
	}
	checkHistory(1)
	committed, err := saved.window(lab.ctx)
	if err != nil {
		t.Fatal("committed batch not visible to reader", err)
	}
	original, err := saved.deliveries()
	if err != nil || len(original) != 1 || original[0].Relation != "first" ||
		!original[0].SampledAt.Equal(committed.sampled) || original[0].ReceivedAt.Before(original[0].SampledAt) {
		t.Fatal("the last committed sample was lost or changed on shutdown")
	}
	// The first proof is unavailable after boot. This may neither trigger
	// re-enrollment nor let the new worker sample or replay the old queue.
	before := lab.auth.Load()
	lab.offline.Store(true)
	resumed, stop := context.WithCancel(lab.ctx)
	defer stop()
	retried, received := false, false
	svc := wc.Supervisor{Run: saved.run, Publish: func(h wc.Health) error {
		if !h.Valid() {
			return wc.ErrSetup
		}
		if h.State == wc.Retrying && h.RetrySeconds > 0 {
			if retried || h.LastAck != 0 || lab.auth.Load() != before || saved.sampled.Load() != 0 || proof.counts() != [3]int32{} {
				return wc.ErrSetup
			}
			retried = true
			lab.offline.Store(false)
		}
		if h.State == wc.Sending && saved.receipts.Load() == 2 && proof.fresh.Load() == 1 {
			if !retried || h.LastAck == 0 || proof.replay.Load() != 1 {
				return wc.ErrSetup
			}
			received = true
			stop()
		}
		return nil
	}}
	serviceDone := make(chan error, 1)
	go func() { serviceDone <- svc.Serve(resumed) }()
	select {
	case resume := <-proof.onReplay:
		replayed, e := saved.window(lab.ctx)
		records, readErr := saved.deliveries()
		close(resume)
		if e != nil || replayed != committed || readErr != nil || len(records) != 1 || records[0] != original[0] {
			stop()
			<-serviceDone
			t.Fatal("duplicate extended an observation window", e)
		}
	case e := <-serviceDone:
		t.Fatal("no replay", e)
	case <-lab.ctx.Done():
		stop()
		<-serviceDone
		t.Fatal("timeout waiting for replay")
	}
	err = <-serviceDone
	if !errors.Is(err, context.Canceled) || !received || saved.sampled.Load() != 1 || saved.receipts.Load() != 2 || proof.counts() != [3]int32{1, 1, 0} {
		t.Fatalf("retry=%t receipt=%t attempts=%d totals=%v err=%v", retried, received, saved.sampled.Load(), proof.counts(), err)
	}
	checkHistory(2)
	next, e := saved.window(lab.ctx)
	if e != nil || !next.advances(committed) {
		t.Fatal("new sample did not advance both evidence windows", e)
	}
	records, err := saved.deliveries()
	if err != nil || len(records) != 2 || records[0] != original[0] || records[1].Relation != "session" ||
		!records[1].SampledAt.Equal(next.sampled) || !records[1].ReceivedAt.After(original[0].ReceivedAt) {
		t.Fatal("the administrator's history did not distinguish a restarted collector from its replay")
	}
	if lab.cfg.Collectors.Decide(lab.ctx, c.AgentID, "revoke", time.Now()) != nil {
		t.Fatal("revoke")
	}
	rejected := false
	svc.Publish = func(h wc.Health) error {
		if h.State == wc.Rejected {
			rejected = true
		}
		if h.LastAck != 0 || !h.Valid() {
			return wc.ErrSetup
		}
		return nil
	}
	err = svc.Serve(lab.ctx)
	if !rejected || !errors.Is(err, wc.ErrRejected) || saved.sampled.Load() != 1 || saved.receipts.Load() != 2 || proof.counts() != [3]int32{1, 1, 0} {
		t.Fatalf("revoked writer did not stop: rejected=%t err=%v", rejected, err)
	}
	if _, err := readerSource(lab.ctx, lab.base, lab.reader, c.AgentID); !errors.Is(err, errRoster) {
		t.Fatal("reader retained access to revoked writer")
	}
}
