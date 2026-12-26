package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// HostCapture is installed only by a verified host listener. The source is
// selected by the local grant, never by an HTTP request or a forwarded IP.
type HostCapture func(context.Context, string, protocol.NamespaceBinding) (*protocol.TelemetryBatch, error)

type HostCollector struct {
	capture HostCapture
	wake    chan struct{}
	periods samplePeriods
	mu      sync.Mutex
	last    hostStatus
}

type hostStatus struct {
	State      string             `json:"state"`
	Agent      string             `json:"agent_id,omitempty"`
	Mode       protocol.AgentMode `json:"mode,omitempty"`
	LastSample *time.Time         `json:"last_sample,omitempty"`
}

func NewHostCollector(capture HostCapture) *HostCollector {
	return &HostCollector{capture: capture, wake: make(chan struct{}, 1)}
}

func (cfg PrivateConfig) localEnabled() bool {
	return cfg.HostServer && !cfg.liteOnly && cfg.Fallback == nil && cfg.HostCollector != nil &&
		cfg.HostCollector.capture != nil && cfg.Collectors.BoundTo(WebScope(cfg)) && cfg.ServerIP != "" &&
		cfg.ReaderNodeID != cfg.Namespace.ServerNodeID && cfg.Namespace.LocalNodeID != cfg.Namespace.ServerNodeID
}

func (h *HostCollector) notify() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// RunHostCollector owns the sampler cursor until shutdown. No network I/O
// runs inside an authorization or monitoring transaction.
func RunHostCollector(ctx context.Context, cfg PrivateConfig, db *storage.Store, accounts *storage.WebAuth) {
	if !cfg.localEnabled() || db == nil || accounts == nil || !accounts.BoundTo(WebScope(cfg)) {
		return
	}
	h := cfg.HostCollector
	for ctx.Err() == nil {
		start := time.Now()
		attempt, cancel := context.WithTimeout(ctx, 9*time.Second)
		seconds, err := accounts.ReportSeconds(attempt)
		if err == nil {
			err = h.sample(attempt, cfg, db, seconds)
		}
		cancel()
		if err != nil && ctx.Err() == nil && !errors.Is(err, storage.ErrCollectorDenied) {
			slog.Warn("host collector sample unavailable")
		}
		if seconds != 10 && seconds != 15 && seconds != 30 {
			seconds = 30
		}
		timer := time.NewTimer(time.Duration(seconds)*time.Second - time.Since(start))
		select {
		case <-ctx.Done():
		case <-h.wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (h *HostCollector) sample(ctx context.Context, cfg PrivateConfig, db *storage.Store, seconds int) error {
	if !cfg.localEnabled() || cfg.HostCollector != h || db == nil || (seconds != 10 && seconds != 15 && seconds != 30) {
		return storage.ErrInvalid
	}
	w, err := cfg.Collectors.Host(ctx, cfg.Namespace)
	if err != nil || w.Agent == "" {
		return err
	}
	b, err := h.capture(ctx, w.Agent, w.Namespace)
	if err == nil {
		err = h.store(ctx, cfg, db, seconds, w, b)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last.Agent != w.Agent {
		h.last = hostStatus{Agent: w.Agent, Mode: ingest.WriterMode(w.Agent)}
	}
	h.last.State = "unavailable"
	if err == nil {
		at := b.Node.LatestDiagnostic.CapturedAt
		h.last.State, h.last.LastSample = "collecting", &at
	}
	return err
}

func (h *HostCollector) store(ctx context.Context, cfg PrivateConfig, db *storage.Store, seconds int, w storage.HostWriter, b *protocol.TelemetryBatch) error {
	ns := w.Namespace
	if b == nil || b.Validate() != nil || !ingest.ValidBatchForChannel(b, ns.Channel) ||
		b.IdempotencyKey.AgentID != w.Agent || b.IdempotencyKey.InstanceID != ns.InstanceID ||
		b.TargetNamespaceKey != ns.Key() || b.Node.LatestDiagnostic == nil || b.Node.OS != "linux" ||
		b.Node.Binding.NodeID != ns.ServerNodeID || b.Node.Binding.TailnetID != ns.TailnetID ||
		(b.Node.Binding.TailnetIPv4 != cfg.ServerIP && b.Node.Binding.TailnetIPv6 != cfg.ServerIP) {
		return storage.ErrInvalid
	}
	for _, e := range b.Events {
		if e.Event == protocol.EventProbeCompleted {
			return storage.ErrInvalid
		}
	}
	var ack protocol.BatchAck
	b.ClockExchange = &protocol.ClockExchangeWire{T1: time.Now().UTC()}
	err := cfg.Collectors.WithHostWriter(ctx, w, func() error {
		if err := db.Register(ctx, w.Agent, ns.InstanceID, b.Node.Binding); err != nil {
			return err
		}
		var ingestErr error
		ack, ingestErr = db.IngestWithClientVersion(ctx, b, buildversion.Current)
		return ingestErr
	})
	if err != nil {
		return err
	}
	if ack.ClockExchange == nil || ack.DuplicateCount != 0 || ack.QuarantinedCount != 0 {
		return storage.ErrConflict
	}
	h.periods.record(w.Agent, ns.InstanceID, b.Node.LatestDiagnostic, seconds, ack.ClockExchange.T2)
	return nil
}

func (h *HostCollector) status(w storage.HostWriter, now time.Time) hostStatus {
	if w.Agent == "" {
		return hostStatus{State: "off"}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last.Agent != w.Agent {
		return hostStatus{State: "starting", Agent: w.Agent, Mode: ingest.WriterMode(w.Agent)}
	}
	v := h.last
	if v.LastSample != nil && (v.LastSample.After(now) || now.Sub(*v.LastSample) > 2*liteInterval) {
		v.State = "unavailable"
	}
	return v
}

func (a *dashboardAPI) hostCollector(w http.ResponseWriter, r *http.Request, s webSession, now time.Time) {
	cfg := a.cfg
	if !cfg.localEnabled() {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet {
		g, err := cfg.Collectors.Host(r.Context(), cfg.Namespace)
		if err != nil {
			writeError(w, err)
			return
		}
		if !a.sessions.valid(s, a.now()) {
			http.Error(w, "login required", http.StatusUnauthorized)
			return
		}
		respond(w, cfg.HostCollector.status(g, a.now()))
		return
	}
	var in struct {
		Mode    protocol.AgentMode `json:"mode"`
		Current string             `json:"current_password"`
	}
	if !readSettings(w, r, &in) {
		return
	}
	if (in.Mode != protocol.AgentModeFull && in.Mode != protocol.AgentModeLite) || len(in.Current) < 12 || len(in.Current) > 512 {
		http.Error(w, "invalid host grant", http.StatusBadRequest)
		return
	}
	if !a.passwordLimit.allow(now) {
		slowDown(w)
		return
	}
	a.asOwner(w, r, s, now, in.Current, func(storage.WebAccount) {
		if err := cfg.Collectors.EnableHost(r.Context(), cfg.Namespace, in.Mode, a.now()); err != nil {
			writeError(w, err)
			return
		}
		cfg.HostCollector.notify()
		w.WriteHeader(http.StatusAccepted)
	})
}
