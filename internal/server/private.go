package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// PrivateConfig is supplied by the trusted listener, never decoded from a request.
// A grant is valid for exactly one agent instance and one server target.
type PrivateConfig struct {
	WhoIs                     func(context.Context, string) (nodeID string, err error)
	Namespace                 protocol.NamespaceBinding
	AgentID, ReaderNodeID     string
	AgentDigest, ReaderDigest [sha256.Size]byte
}

type privateAPI struct {
	cfg          PrivateConfig
	db           *storage.Store
	mu           sync.Mutex
	host         string
	lastRefill   time.Time
	available    float64
	historyLimit webBudget
}

// NewPrivateHandler builds only the private routes. It must never be mounted on
// a Tunnel origin or a listener that trusts forwarding headers.
func NewPrivateHandler(db *storage.Store, cfg PrivateConfig) (http.Handler, error) {
	var zero [sha256.Size]byte
	empty := sha256.Sum256(nil)
	target := ingest.Target(cfg.Namespace)
	if db == nil || cfg.WhoIs == nil || target == nil ||
		!ingest.ValidID(cfg.AgentID) || !ingest.ValidID(cfg.ReaderNodeID) ||
		cfg.AgentDigest == cfg.ReaderDigest || cfg.AgentDigest == zero || cfg.ReaderDigest == zero ||
		cfg.AgentDigest == empty || cfg.ReaderDigest == empty {
		return nil, errors.New("invalid private listener configuration")
	}
	api := &privateAPI{cfg: cfg, db: db, host: target.Host, available: protocol.MaxAgentEventsPerSec, historyLimit: historyBudget()}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/agents/register", api.register)
	mux.HandleFunc("POST /api/v1/telemetry/batch", api.ingest)
	mux.HandleFunc("GET /api/v1/nodes", api.nodes)
	mux.HandleFunc("GET /api/v1/links", api.currentLinks)
	mux.HandleFunc("GET /api/v1/topology", api.currentLinks)
	mux.HandleFunc("GET /api/v1/links/{peer}/history", api.history)
	// Apply to mux-generated errors (including 405) as well as route handlers.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	}), nil
}

func (a *privateAPI) authorize(w http.ResponseWriter, r *http.Request, reader bool) bool {
	if !strings.EqualFold(r.Host, a.host) || r.URL.RawQuery != "" ||
		(r.TLS != nil) != (a.cfg.Namespace.Channel == protocol.TransportModeSchemeCPublicDomainHTTPS) {
		http.Error(w, "wrong listener", http.StatusForbidden)
		return false
	}
	expected, digest := a.cfg.Namespace.LocalNodeID, a.cfg.AgentDigest
	if reader {
		expected, digest = a.cfg.ReaderNodeID, a.cfg.ReaderDigest
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	hash := sha256.Sum256([]byte(token))
	if !ok || token == "" || len(r.Header.Values("Authorization")) != 1 ||
		subtle.ConstantTimeCompare(hash[:], digest[:]) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	id, err := a.cfg.WhoIs(r.Context(), r.RemoteAddr)
	if err != nil || id != expected {
		http.Error(w, "peer rejected", http.StatusForbidden)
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
	if !a.authorize(w, r, false) {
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
	ns := a.cfg.Namespace
	if req.AgentID != a.cfg.AgentID || req.InstanceID != ns.InstanceID ||
		req.TargetNamespaceKey != ns.Key() || req.Binding.NodeID != ns.LocalNodeID || req.Binding.TailnetID != ns.TailnetID {
		writeError(w, storage.ErrConflict)
		return
	}
	if err := a.db.Register(r.Context(), a.cfg.AgentID, ns.InstanceID, req.Binding); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *privateAPI) allowUpload(now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	const rate = protocol.MaxAgentEventsPerSec
	if now.After(a.lastRefill) {
		a.available = min(rate, a.available+now.Sub(a.lastRefill).Seconds()*rate)
		a.lastRefill = now
	}
	if a.available < 1 {
		return false
	}
	a.available--
	return true
}

func (a *privateAPI) ingest(w http.ResponseWriter, r *http.Request) {
	if !a.authorize(w, r, false) {
		return
	}
	if !a.allowUpload(time.Now()) {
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
	ns, k := a.cfg.Namespace, b.IdempotencyKey
	if k.AgentID != a.cfg.AgentID || k.InstanceID != ns.InstanceID || b.TargetNamespaceKey != ns.Key() ||
		b.Node.Binding.NodeID != ns.LocalNodeID || b.Node.Binding.TailnetID != ns.TailnetID {
		writeError(w, storage.ErrConflict)
		return
	}
	if !ingest.ValidBatchForChannel(b, ns.Channel) {
		http.Error(w, "invalid Lite snapshot", http.StatusBadRequest)
		return
	}
	ack, err := a.db.Ingest(r.Context(), b)
	if err != nil {
		writeError(w, err)
		return
	}
	respond(w, ack)
}

func (a *privateAPI) nodes(w http.ResponseWriter, r *http.Request) {
	if !a.authorize(w, r, true) {
		return
	}
	nodes, err := a.db.Nodes(r.Context(), a.cfg.Namespace.TailnetID)
	if err != nil {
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
