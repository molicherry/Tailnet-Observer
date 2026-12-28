//go:build integration && resourcelab && (windows || linux)

package phase3_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/history"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/server"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/test/testutil"
)

// One real HTTP listener per simulated source. Each rewrites only its own
// loopback address, so shared authorization and accounting run unchanged.
type participant struct {
	in            setup
	scratch       string
	uploads       atomic.Int64
	challenges    atomic.Int64
	registrations atomic.Int64
	first, second atomic.Int64
}

func newParticipant(t *testing.T, cfg server.PrivateConfig, handler http.Handler, mode protocol.AgentMode, i int, smoke bool) *participant {
	t.Helper()
	return newParticipantOn(t, cfg, handler, mode, i, smoke, nil)
}

func newParticipantOn(t *testing.T, cfg server.PrivateConfig, handler http.Handler, mode protocol.AgentMode, i int, smoke bool, pipe net.Listener) *participant {
	t.Helper()
	p := &participant{in: setup{Index: i, Mode: mode, Smoke: smoke}, scratch: testutil.TempDir(t)}
	self := node(i)
	var digest [32]byte
	if mode == protocol.AgentModeEmbedded {
		raw, g, err := ingest.IssueEmbedded(cfg.Namespace, pin, self)
		if err != nil {
			t.Fatal("issue Embedded test grant")
		}
		defer raw.Clear()
		defer g.Bearer.Clear()
		p.in.Credential = raw.Value()
		digest = sha256.Sum256([]byte(g.Bearer.Value()))
	} else {
		seed := sha256.Sum256([]byte(rand.Text()))
		p.in.Credential = hex.EncodeToString(seed[:])
		digest = sha256.Sum256([]byte(p.in.Credential))
	}
	p.in.Agent, p.in.Namespace = ingest.IdentityForMode(cfg.Namespace, self, digest, mode)
	if state, err := cfg.Collectors.RequestMode(t.Context(), cfg.Namespace, self, digest, time.Now(), mode); err != nil || state != "pending" {
		t.Fatal("request grant", err)
	}
	if err := cfg.Collectors.Decide(t.Context(), p.in.Agent, "approve", time.Now()); err != nil {
		t.Fatal("approve grant", err)
	}
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = fmt.Sprintf("100.64.0.%d:12345", i+1)
		switch r.URL.Path {
		case "/api/v1/collectors/embedded/verify":
			p.challenges.Add(1)
		case "/api/v1/agents/register":
			p.registrations.Add(1)
		case "/api/v1/telemetry/batch":
			if r.Header.Get("Content-Encoding") != "gzip" {
				t.Error("uncompressed private report")
			}
			switch p.uploads.Add(1) {
			case 1:
				p.first.Store(time.Now().UnixNano())
			case 2:
				p.second.Store(time.Now().UnixNano())
			}
		}
		handler.ServeHTTP(w, r)
	})
	var listener *httptest.Server
	if pipe == nil {
		listener = httptest.NewServer(serve)
	} else {
		listener = &httptest.Server{Listener: pipe, Config: &http.Server{Handler: serve}}
		listener.Start()
	}
	t.Cleanup(listener.Close)
	p.in.Addr = listener.Listener.Addr().String()
	return p
}

func startWorker(ctx context.Context, exe string, p *participant) (stats, error) {
	var record stats
	data, err := json.Marshal(p.in)
	if err != nil {
		return record, errors.New("encode fixture")
	}
	defer clear(data)
	// Only an anonymous pipe carries synthetic credentials. No command-line
	// parameters, environment variables, log files or external destinations.
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPassiveBudget$", "-test.timeout=250s")
	cmd.Env = append(os.Environ(), workerEnv+"=1", "GOMAXPROCS=2", "TMP="+p.scratch, "TEMP="+p.scratch, "TMPDIR="+p.scratch)
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		for _, reason := range []string{"invalid child setup", "invalid idle measurement window", "worker timeout", "writer terminated unexpectedly", "unexpected disabled activity", "writer cancellation failed", "no steady-state traffic", "unexpected number of samples", "invalid metrics", "working set unavailable", "process times", "race detected during execution of test"} {
			if bytes.Contains(out, []byte(reason)) {
				return record, errors.New(reason)
			}
		}
		return record, errors.New("child did not finish successfully")
	}
	for line := range bytes.Lines(out) {
		value, ok := bytes.CutPrefix(line, []byte("LAB "))
		if ok {
			if record.Samples != 0 || json.Unmarshal(value, &record) != nil {
				return stats{}, errors.New("invalid child metric")
			}
		}
	}
	if record.Samples == 0 || record.Min == 0 || record.Idle == 0 {
		return record, errors.New("missing metrics")
	}
	return record, nil
}

func TestPassiveSmoke(t *testing.T) {
	for _, mode := range []protocol.AgentMode{protocol.AgentModeFull, protocol.AgentModeEmbedded, protocol.AgentModeLite} {
		t.Run(string(mode), func(t *testing.T) { exercise(t, mode, true) })
	}
}

// Keep this separate so Full and Embedded comparisons retain the same
// process lifetime as previous measurements. Run without -race for RSS.
func TestLitePassiveBudget(t *testing.T) {
	exercise(t, protocol.AgentModeLite, false)
}

func TestPassiveBudget(t *testing.T) {
	if os.Getenv(workerEnv) == "1" {
		runWorker(t)
		return
	}
	for _, mode := range []protocol.AgentMode{protocol.AgentModeFull, protocol.AgentModeEmbedded} {
		t.Run(string(mode), func(t *testing.T) { exercise(t, mode, false) })
	}
}

func newReceiver(t *testing.T, ctx context.Context, n int) (*storage.Store, server.PrivateConfig, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "telemetry.sqlite"))
	if err != nil {
		t.Fatal("temporary telemetry store", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	ns := protocol.NamespaceBinding{LocalNodeID: node(48), ServerNodeID: node(49), TailnetID: "network", InstanceID: "main", ServerURL: "http://" + pin + ":8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	cfg := server.PrivateConfig{Namespace: ns, AgentID: "main", ReaderNodeID: node(48),
		AgentDigest: sha256.Sum256([]byte(rand.Text())), ReaderDigest: sha256.Sum256([]byte(rand.Text())),
		WhoIs: func(ctx context.Context, remote string) (string, error) {
			for i := range n {
				if remote == fmt.Sprintf("100.64.0.%d:12345", i+1) {
					return node(i), ctx.Err()
				}
			}
			return "", errors.New("unexpected source")
		}}
	access, err := storage.OpenCollectorAccess(ctx, filepath.Join(dir, "access.sqlite"), server.WebScope(cfg))
	if err != nil {
		t.Fatal("temporary access store", err)
	}
	t.Cleanup(func() {
		if err := access.Close(); err != nil {
			t.Error(err)
		}
	})
	cfg.Collectors = access
	h, err := server.NewPrivateHandler(db, cfg)
	if err != nil {
		t.Fatal("private test handler", err)
	}
	return db, cfg, h
}

// Check the single-frame smoke run too. For a single snapshot, a valid
// current path must not turn into an inferred duration or traffic total.
func checkLiteRoster(t *testing.T, rows []storage.Node, children []*participant) {
	t.Helper()
	for i, child := range children {
		matched := 0
		for _, row := range rows {
			if row.AgentID != child.in.Agent || row.NodeID != node(i) {
				continue
			}
			matched++
			if row.Snapshot == nil {
				t.Fatalf("Lite writer %d has no snapshot", i)
			}
			// ValidSnapshot is the *bare* sample validator. The continuous
			// writer adds batch-only capture metadata before publication.
			sample := *row.Snapshot
			d := sample.LatestDiagnostic
			if d == nil || !ingest.ValidID(d.SnapshotID) || !ingest.ValidID(d.BootID) || d.NodeID != row.NodeID ||
				d.CapturedAt.IsZero() || d.MonotonicOffsetNS < 0 || d.TransportMode != child.in.Namespace.Channel ||
				d.Reporting != sample.Reporting || d.Lifecycle != sample.Lifecycle || d.Capabilities != sample.Capabilities ||
				d.OfflineCacheStatus != protocol.OfflineCacheEmpty || d.ClockOffsetKnown || d.ClockOffsetMs != nil || d.TimeQualityWarning || d.Findings != nil {
				t.Fatalf("Lite writer %d missing or invalid capture metadata", i)
			}
			sample.LatestDiagnostic = nil
			valid := ingest.ValidSnapshot(sample)
			current := row.ClientVersion == buildversion.Current
			empty := row.Queue != nil && *row.Queue == (protocol.QueueHealth{})
			if !valid || !current || !empty || len(row.Snapshot.Peers) != nodes-1 {
				t.Fatalf("Lite writer %d valid=%t current=%t has_queue=%t empty=%t peers=%d", i, valid, current, row.Queue != nil, empty, len(row.Snapshot.Peers))
			}
			var direct, unknown, idle int
			for _, peer := range row.Snapshot.Peers {
				switch {
				case peer.Activity == protocol.ActivityActive && peer.PathType == protocol.PathTypeDirectIPv4 && peer.Observed:
					direct++
				case peer.Activity == protocol.ActivityActive && peer.PathType == protocol.PathTypeUnknown && !peer.Observed:
					unknown++
				case peer.Activity == protocol.ActivityIdle && peer.PathType == protocol.PathTypeUnknown && !peer.Observed:
					idle++
				default:
					t.Fatalf("unexpected Lite activity or selected path for writer %d", i)
				}
			}
			if direct != active/2 || unknown != active-direct || idle != nodes-1-active {
				t.Fatalf("Lite writer %d direct=%d unknown=%d idle=%d", i, direct, unknown, idle)
			}
		}
		if matched != 1 {
			t.Fatalf("got %d roster matches for Lite writer %d", matched, i)
		}
	}
}

func exercise(t *testing.T, mode protocol.AgentMode, smoke bool) {
	const mib = 1 << 20
	n, frames := writers, heartbeats
	if smoke {
		n, frames = 1, 1
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	db, cfg, h := newReceiver(t, ctx, n)
	children := make([]*participant, n)
	for i := range children {
		children[i] = newParticipant(t, cfg, h, mode, i, smoke)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal("locate test program")
	}
	type observation struct {
		index int
		s     stats
		err   error
	}
	results := make(chan observation, n)
	var group sync.WaitGroup
	start := time.Now()
	for i, p := range children {
		group.Go(func() { s, err := startWorker(ctx, exe, p); results <- observation{i, s, err} })
	}
	defer func() { cancel(); group.Wait() }()
	memMax := uint64(0)
	var serverSum, serverCount uint64
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	statsByWorker := make([]stats, n)
	for remaining := n; remaining > 0; {
		select {
		case <-ctx.Done():
			t.Fatal("client timeout")
		case <-ticker.C:
			if !smoke && time.Since(start) > interval+8*time.Second {
				rss := measure(t).rss
				memMax = max(memMax, rss)
				serverSum += rss
				serverCount++
			}
		case got := <-results:
			remaining--
			if got.err != nil {
				t.Fatalf("child %d: %v", got.index, got.err)
			}
			statsByWorker[got.index] = got.s
		}
	}
	var deltas, cpu, traffic, resident []float64
	var lastInitial, firstSecond int64
	var challenges, registrations int64
	for i, p := range children {
		s := statsByWorker[i]
		if smoke {
			s.Connections.log(t, p)
		}
		if p.uploads.Load() != int64(frames) || s.Samples != int64(frames) {
			t.Fatalf("worker %d uploaded %d frames, sampled %d", i, p.uploads.Load(), s.Samples)
		}
		if p.registrations.Load() == 0 || (p.challenges.Load() > 0) != (p.in.Mode == protocol.AgentModeEmbedded) {
			t.Fatalf("unexpected registration or challenge counts for worker %d", i)
		}
		challenges += p.challenges.Load()
		registrations += p.registrations.Load()
		if !smoke {
			if s.WindowMS < int64(frames-1)*interval.Milliseconds()-100 || s.WindowMS > int64(frames-1)*interval.Milliseconds()+2000 {
				t.Fatal("invalid sampling span")
			}
			lastInitial = max(lastInitial, p.first.Load())
			if firstSecond == 0 || firstSecond > p.second.Load() {
				firstSecond = p.second.Load()
			}
			delta := (float64(s.Mean) - float64(s.Idle)) / mib
			rate := float64(s.Tx+s.Rx) * float64(24*time.Hour/time.Millisecond) / float64(s.WindowMS) / mib
			deltas = append(deltas, delta)
			resident = append(resident, float64(s.Mean)/mib)
			cpu = append(cpu, s.CPU-s.IdleCPU)
			traffic = append(traffic, rate)
			t.Logf("client=%02d idle_MiB=%.3f on_min=%.3f on_avg=%.3f on_max=%.3f delta=%.3f idle_pct=%.4f on_pct=%.4f tx_B=%d rx_B=%d span_ms=%d", i, float64(s.Idle)/mib, float64(s.Min)/mib, float64(s.Mean)/mib, float64(s.Max)/mib, delta, s.IdleCPU, s.CPU, s.Tx, s.Rx, s.WindowMS)
		}
		for j := 1; j <= active; j++ {
			hist, err := db.LinkHistory(ctx, p.in.Namespace, p.in.Agent, node(i+j), time.Now().UTC())
			if err != nil || hist.Samples != frames {
				t.Fatalf("missing client %d direction %d history: %v", i, j, err)
			}
			if mode == protocol.AgentModeLite {
				if hist.Traffic != nil || hist.ProbeStats != nil || len(hist.Probes) != 0 {
					t.Fatalf("worker %d direction %d invented core counters or probes", i, j)
				}
				if smoke {
					if hist.Totals[history.Gap] != history.Window.Milliseconds() {
						t.Fatal("one Lite sample cannot establish a duration")
					}
				} else {
					want := history.Direct4
					if j > active/2 {
						want = history.ActiveUnknown
					}
					span := hist.Totals[want]
					if span <= 0 || span+hist.Totals[history.Gap] != history.Window.Milliseconds() || hist.ChangeCount != 0 || hist.Limited || hist.Excluded != 0 {
						t.Fatalf("worker %d direction %d inconsistent Lite history for %s", i, j, want)
					}
				}
				continue
			}
			if smoke {
				continue
			}
			if hist.Traffic == nil || hist.Traffic.Intervals != frames-1 || hist.Traffic.Breaks != 0 || len(hist.Traffic.Paths) != 4 {
				t.Fatal("missing or discontinuous counters")
			}
			for _, counter := range hist.Traffic.Paths {
				var spans uint64
				if counter.Path == protocol.PathTypeDirectIPv4 {
					spans = uint64(frames - 1)
				}
				if counter.TxBytes != spans*128 || counter.RxBytes != spans*64 || counter.TxPackets != 2*spans || counter.RxPackets != spans {
					t.Fatal("inaccurate history")
				}
			}
		}
	}
	if mode == protocol.AgentModeLite {
		rows, err := db.Nodes(ctx, cfg.Namespace.TailnetID)
		if err != nil || len(rows) != n {
			t.Fatalf("Lite roster has %d of %d writers, read error=%T", len(rows), n, err)
		}
		checkLiteRoster(t, rows, children)
	}
	if smoke {
		return
	}
	t.Logf("including startup: registrations=%d embedded_challenges=%d", registrations, challenges)
	if lastInitial == 0 || lastInitial >= firstSecond || serverCount == 0 {
		t.Fatal("clients did not overlap")
	}
	summarize := func(label string, values []float64) {
		slices.Sort(values)
		var sum float64
		for _, v := range values {
			sum += v
		}
		t.Logf("%s min=%.4f mean=%.4f max=%.4f", label, values[0], sum/float64(len(values)), values[len(values)-1])
	}
	summarize("extra_MiB", deltas)
	if mode == protocol.AgentModeLite {
		summarize("resident_MiB", resident)
	}
	summarize("extra_core_percent", cpu)
	summarize("HTTP_projected_MiB_day", traffic)
	t.Logf("writers=%d samples=%d directions=%d overlap=yes server_RSS_mean_MiB=%.3f server_RSS_sample_max_MiB=%.3f readings=%d", n, n*frames, n*active, float64(serverSum)/float64(serverCount)/mib, float64(memMax)/mib, serverCount)
}
