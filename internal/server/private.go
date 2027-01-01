package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// PrivateConfig is supplied by the trusted listener, never decoded from a request.
// A grant is valid for exactly one agent instance and one server target.
type PrivateConfig struct {
	clocks                    *collectorClocks
	periods                   *samplePeriods
	reports                   *reportMeter
	reportSeconds             func(context.Context) (int, error)
	liteOnly                  bool // public read projection cannot select private Full sources
	WhoIs                     func(context.Context, string) (nodeID string, err error)
	Namespace                 protocol.NamespaceBinding
	AgentID, ReaderNodeID     string
	AgentDigest, ReaderDigest [sha256.Size]byte
	Collectors                *storage.CollectorAccess // optional, only for the persistent private listener
	ServerIP                  string                   // pinned private IP for the administrator's join command
	HostServer                bool                     // host traffic can include both application and reporting traffic
	HostCollector             *HostCollector           // private in-process grant only
	LocalFull                 LocalFullInstaller       // private, locally preauthorized installation only
	DERP                      DERPConsole              // local Manager view and drafts only
	RelayUsage                *storage.RelayUsage      // receiver-only, not a manager capability
	Alerts                    *AlertCenter             // only the private dashboard worker
	Fallback                  *FallbackAccess          // nil unless the operator enables the separate origin runtime
}

func (cfg PrivateConfig) receiverMode() string {
	if cfg.HostServer {
		return "host"
	}
	return "standalone"
}

type privateAPI struct {
	cfg PrivateConfig
	db  *storage.Store
	uploadBudget
	host         string
	joinLimit    webBudget
	verifyLimit  webBudget
	historyLimit webBudget
}

// NewPrivateHandler builds only the private routes. It must never be mounted on
// a Tunnel origin or a listener that trusts forwarding headers.
func NewPrivateHandler(db *storage.Store, cfg PrivateConfig) (http.Handler, error) {
	var zero [sha256.Size]byte
	empty := sha256.Sum256(nil)
	target := ingest.Target(cfg.Namespace)
	if db == nil || cfg.WhoIs == nil || target == nil ||
		!ingest.ValidID(cfg.AgentID) || ingest.CoreCollector(cfg.AgentID) || !ingest.ValidID(cfg.ReaderNodeID) ||
		cfg.AgentDigest == cfg.ReaderDigest || cfg.AgentDigest == zero || cfg.ReaderDigest == zero ||
		cfg.AgentDigest == empty || cfg.ReaderDigest == empty {
		return nil, errors.New("invalid private listener configuration")
	}
	if cfg.Collectors != nil && (!cfg.Collectors.BoundTo(WebScope(cfg)) || ingest.ValidCollectorID(cfg.AgentID)) {
		return nil, errors.New("invalid collector authorization scope")
	}
	if cfg.HostCollector != nil && !cfg.localEnabled() {
		return nil, errors.New("invalid host collector scope")
	}
	if cfg.Fallback != nil && !cfg.Fallback.boundTo(db, cfg) {
		return nil, errors.New("invalid fallback authorization scope")
	}
	if cfg.Collectors != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := cfg.Collectors.ImportPairedLite(ctx, WebScope(cfg), cfg.Namespace, cfg.AgentID, cfg.AgentDigest); err != nil {
			return nil, errors.Join(errors.New("cannot verify paired collector grant"), err)
		}
	}
	api := &privateAPI{cfg: cfg, db: db, host: target.Host, historyLimit: historyBudget(), joinLimit: webBudget{max: 300, period: time.Minute}, verifyLimit: webBudget{max: 2400, period: time.Minute}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/agents/register", api.register)
	mux.HandleFunc("POST /api/v1/telemetry/batch", api.ingest)
	if cfg.Fallback != nil {
		mux.HandleFunc("POST /api/v1/telemetry/fallback", api.authorizeFallback)
	}
	mux.HandleFunc("GET /api/v1/nodes", api.nodes)
	mux.HandleFunc("GET /api/v1/links", api.currentLinks)
	mux.HandleFunc("GET /api/v1/topology", api.currentLinks)
	mux.HandleFunc("GET /api/v1/diagnostics", api.currentLinks)
	mux.HandleFunc("GET /api/v1/links/{peer}/history", api.history)
	mux.HandleFunc("GET /api/v1/links/{peer}/history/{window...}", api.history)
	if cfg.Collectors != nil {
		mux.HandleFunc("POST /api/v1/collectors/verify", api.enroll)
		mux.HandleFunc("POST /api/v1/collectors/request", api.enroll)
		mux.HandleFunc("POST /api/v1/collectors/full/verify", api.enroll)
		mux.HandleFunc("POST /api/v1/collectors/full/request", api.enroll)
		mux.HandleFunc("POST /api/v1/collectors/embedded/verify", api.enroll)
		mux.HandleFunc("POST /api/v1/collectors/embedded/bootstrap", api.embeddedEnrollment)
		mux.HandleFunc("POST /api/v1/collectors/embedded/bootstrap-state", api.embeddedEnrollment)
		mux.HandleFunc("GET /api/v1/collectors", api.collectors)
		mux.HandleFunc("GET /api/v1/collectors/{agent}/links", api.currentLinks)
		mux.HandleFunc("GET /api/v1/collectors/{agent}/topology", api.currentLinks)
		mux.HandleFunc("GET /api/v1/collectors/{agent}/diagnostics", api.currentLinks)
		mux.HandleFunc("GET /api/v1/collectors/{agent}/links/{peer}/history", api.history)
		mux.HandleFunc("GET /api/v1/collectors/{agent}/links/{peer}/history/{window...}", api.history)
	}
	// Apply to mux-generated errors (including 405) as well as route handlers.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	}), nil
}

func (a *privateAPI) listenerOK(w http.ResponseWriter, r *http.Request) bool {
	if !strings.EqualFold(r.Host, a.host) || r.URL.RawQuery != "" ||
		(r.TLS != nil) != (a.cfg.Namespace.Channel == protocol.TransportModeSchemeCPublicDomainHTTPS) {
		http.Error(w, "wrong listener", http.StatusForbidden)
		return false
	}
	return true
}

// Bound wire bytes before decompression. DecodeBatchJSON independently limits
// inflated bytes and requires the gzip stream (including checksum) to end.
func readJSON(w http.ResponseWriter, r *http.Request, limit int64, allowGzip bool) ([]byte, bool) {
	content, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	encoding := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	if err != nil || content != "application/json" || len(r.Header.Values("Content-Type")) != 1 ||
		len(r.Header.Values("Content-Encoding")) > 1 ||
		(encoding != "" && encoding != "identity" && !(allowGzip && encoding == "gzip")) {
		http.Error(w, "unsupported representation", http.StatusUnsupportedMediaType)
		return nil, false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		badBody(w, err)
		return nil, false
	}
	return data, true
}

func (a *privateAPI) register(w http.ResponseWriter, r *http.Request) {
	writer, ok := a.writer(w, r)
	if !ok {
		return
	}
	data, ok := readJSON(w, r, 8192, false)
	if !ok {
		return
	}
	var req protocol.Registration
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(json.RawMessage)) != io.EOF ||
		req.SchemaVersion != protocol.CurrentSchemaVersion || !ingest.ValidBinding(req.Binding) {
		http.Error(w, "invalid registration", http.StatusBadRequest)
		return
	}
	ns := writer.ns
	if req.AgentID != writer.agent || req.InstanceID != ns.InstanceID ||
		req.TargetNamespaceKey != ns.Key() || !writer.matches(req.Binding, r.RemoteAddr) {
		writeError(w, storage.ErrConflict)
		return
	}
	if err := writer.commit(r.Context(), func() error { return a.db.Register(r.Context(), writer.agent, ns.InstanceID, req.Binding) }); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type uploadBucket struct {
	last      time.Time
	available float64
}

type uploadBudget struct {
	mu      sync.Mutex
	uploads map[string]uploadBucket
}

func (a *uploadBudget) allowAgentUpload(agent string, now time.Time) bool {
	return a.consume(agent, now, 1)
}

func (a *uploadBudget) consume(agent string, now time.Time, units int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	const rate = protocol.MaxAgentEventsPerSec
	if a.uploads == nil {
		a.uploads = make(map[string]uploadBucket)
	}
	b, ok := a.uploads[agent]
	if !ok {
		for id, old := range a.uploads {
			if now.Sub(old.last) >= time.Second {
				delete(a.uploads, id)
			}
		}
		b = uploadBucket{last: now, available: rate}
	} else if now.After(b.last) {
		b.available = min(rate, b.available+now.Sub(b.last).Seconds()*rate)
		b.last = now
	}
	if units < 1 || b.available < float64(units) {
		return false
	}
	b.available -= float64(units)
	a.uploads[agent] = b
	return true
}

func (a *privateAPI) ingest(w http.ResponseWriter, r *http.Request) {
	writer, ok := a.writer(w, r)
	if !ok {
		return
	}
	limit := &a.uploadBudget
	if a.cfg.Fallback != nil {
		limit = &a.cfg.Fallback.uploads
	}
	writer.reportSeconds = a.cfg.reportSeconds
	writer.periods = a.cfg.periods
	writer.clocks = a.cfg.clocks
	writer.reports = a.cfg.reports
	submitSnapshot(w, r, a.db, limit, writer, func(b protocol.TailnetBinding) bool { return writer.matches(b, r.RemoteAddr) }, nil)
}

// Both channels commit the original private namespace and digest. The
// transport changes neither the observed path nor the idempotency key.
func submitSnapshot(w http.ResponseWriter, r *http.Request, db *storage.Store, limit *uploadBudget, writer privateWriter,
	matches func(protocol.TailnetBinding) bool, authorized func() bool) {
	if !limit.allowAgentUpload(writer.agent, time.Now()) {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "slow down", http.StatusTooManyRequests)
		return
	}
	data, ok := readJSON(w, r, protocol.MaxCompressedBatchBytes, true)
	if !ok {
		return
	}
	var reader io.Reader = bytes.NewReader(data)
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			http.Error(w, "invalid gzip", http.StatusBadRequest)
			return
		}
		defer gz.Close()
		reader = gz
	}
	b, err := protocol.DecodeBatchJSON(reader)
	if err != nil {
		badBody(w, err)
		return
	}
	ns, k := writer.ns, b.IdempotencyKey
	if k.AgentID != writer.agent || k.InstanceID != ns.InstanceID || b.TargetNamespaceKey != ns.Key() ||
		!matches(b.Node.Binding) {
		writeError(w, storage.ErrConflict)
		return
	}
	core := ingest.CoreCollector(writer.agent) || b.Node.CoreRef != ""
	if !ingest.ValidBatchForChannel(b, ns.Channel) || core && (writer.access == nil ||
		authorized != nil && (!ingest.EmbeddedCollector(writer.agent) || b.Node.AgentMode != protocol.AgentModeEmbedded)) {
		http.Error(w, "invalid collector snapshot", http.StatusBadRequest)
		return
	}
	for _, event := range b.Events {
		if event.Event == protocol.EventProbeCompleted && event.TargetNodeID == ns.ServerNodeID {
			http.Error(w, "invalid diagnostic target", http.StatusBadRequest)
			return
		}
	}
	if len(b.Events) > 1 && !limit.consume(writer.agent, time.Now(), len(b.Events)-1) {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "slow down", http.StatusTooManyRequests)
		return
	}
	var clientVersion string
	var queue *protocol.QueueHealth
	if authorized == nil {
		clientVersion = protocol.ReportedVersion(r.Header.Values(protocol.ClientVersionHeader))
		if clientVersion != "" {
			queue = protocol.ReportedQueueHealth(r.Header.Values(protocol.QueueHealthHeader))
		}
	}
	var ack protocol.BatchAck
	var published bool
	err = writer.commit(r.Context(), func() error {
		var ingestErr error
		if authorized != nil && !authorized() {
			return storage.ErrCollectorDenied
		}
		ack, published, ingestErr = db.IngestWithClientHealth(r.Context(), b, clientVersion, queue)
		return ingestErr
	})
	if err != nil {
		writeError(w, err)
		return
	}
	// A separate Web settings failure must not turn a durable ACK into
	// a failed upload. Only the private listener supplies this callback.
	if authorized == nil {
		if clientVersion != "" && ack.QuarantinedCount == 0 {
			w.Header().Set(protocol.ServerVersionHeader, buildversion.Current)
			if ingest.FullCollector(writer.agent) {
				w.Header().Set(protocol.RelaysHeader, "1")
			}
		}
		if published && clientVersion != "" && ack.QuarantinedCount == 0 {
			writer.clocks.remember(b, ack, r.Header.Values(protocol.ClockReceiptHeader))
		}
		writer.reports.record(writer.agent, len(data), time.Now().UTC())
		ack.PassiveV1 = ingest.FullCollector(writer.agent) && ack.QuarantinedCount == 0
	}
	if writer.reportSeconds != nil && authorized == nil && !ingest.EmbeddedCollector(writer.agent) {
		if ack.ClockExchange != nil && ack.DuplicateCount == 0 && ack.QuarantinedCount == 0 {
			writer.periods.remember(writer.agent, ns.InstanceID, b.Node.LatestDiagnostic, r.Header, ack.ClockExchange.T2)
		}
		seconds, readErr := writer.reportSeconds(r.Context())
		if readErr == nil {
			ack.ReportSeconds = seconds
		} else if r.Context().Err() == nil {
			slog.Warn("private report interval unavailable")
		}
	}
	respond(w, ack)
}

func (a *privateAPI) nodes(w http.ResponseWriter, r *http.Request) {
	if !a.reader(w, r) {
		return
	}
	if _, err := resolveSource(r.Context(), a.cfg, "", time.Now()); err != nil {
		writeError(w, err)
		return
	}
	nodes, err := a.db.AuthorizedNodes(r.Context(), a.cfg.Namespace.TailnetID, []string{a.cfg.AgentID})
	if err != nil {
		writeError(w, err)
		return
	}
	if len(nodes) > 0 && (nodes[0].NodeID != a.cfg.Namespace.LocalNodeID || nodes[0].InstanceID != a.cfg.Namespace.InstanceID) {
		writeError(w, storage.ErrConflict)
		return
	}
	if _, err := resolveSource(r.Context(), a.cfg, "", time.Now()); err != nil {
		writeError(w, err)
		return
	}
	respond(w, nodes)
}

func badBody(w http.ResponseWriter, err error) {
	var max *http.MaxBytesError
	if errors.As(err, &max) || errors.Is(err, protocol.ErrPayloadTooLarge) || errors.Is(err, protocol.ErrBatchTooManyEvents) {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "invalid request body", http.StatusBadRequest)
}

func writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrCollectorDenied):
		http.Error(w, "collector denied", http.StatusForbidden)
	case errors.Is(err, storage.ErrCollectorLimit):
		slowDown(w)
	case errors.Is(err, storage.ErrLinkUnavailable):
		http.Error(w, "link unavailable", http.StatusNotFound)
	case errors.Is(err, storage.ErrUnregistered):
		http.Error(w, "registration required", http.StatusForbidden)
	case errors.Is(err, storage.ErrConflict):
		slog.Warn("registration or telemetry conflict")
		http.Error(w, "conflict", http.StatusConflict)
	case errors.Is(err, storage.ErrInvalid):
		http.Error(w, "invalid payload", http.StatusBadRequest)
	default:
		http.Error(w, "request failed", http.StatusServiceUnavailable)
	}
}

func respond(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		slog.Warn("failed to send response")
	}
}
