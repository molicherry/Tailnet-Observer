package lite

import (
	"context"
	"crypto/rand"
	"errors"
	random "math/rand/v2"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/full"
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"github.com/molicherry/Tailnet-Observer/pkg/sdk"
)

const sampleInterval = 30 * time.Second

// Hosts that distinguish a stopped writer from a temporary outage opt in to
// these fixed errors. Never pass the transport error or response to the UI.
var (
	ErrAuthorizationRejected = errors.New("collector authorization rejected")
	ErrDeliveryRejected      = errors.New("collector delivery rejected")
)

// ContinuousConfig is immutable for one run. The host verifies the installed
// node in Collect, owns the queue directory and supplies a private dialer.
// Notify receives fixed, non-sensitive status strings on the sampling loop.
type ContinuousConfig struct {
	QueuePath    string
	Namespace    protocol.NamespaceBinding
	AgentID      string
	Token        protocol.SecretString
	Policy       sdk.DialPolicyConfig
	FallbackHost string
	// Embedded never inherits Lite's system resolver or public dialer.
	// Obtain a fresh, explicitly protected pair only after authorization.
	EmbeddedNetwork func(context.Context) (sdk.Dialer, sdk.HostResolver, error)
	Diagnostics     *EmbeddedDiagnostics
	Collect         func(context.Context) (protocol.NodeSnapshot, error)
	// Full sends counters. When explicitly enabled a separate Linux Lite
	// writer uses only the matching daemon incarnation, never its counters.
	MatchCore bool
	ReadCore  func(context.Context) (full.Frame, error)
	Notify    func(string)
	// Acknowledged replaces the generic success notification. The version
	// is empty unless a current private sample received a valid version.
	Acknowledged func(serverVersion string)
	// StopOnRejection ends sampling and diagnostics on a terminal rejection.
	// The default keeps the local queue running with delivery paused.
	StopOnRejection bool
}

func (cfg *ContinuousConfig) valid() bool {
	ns, p := cfg.Namespace, cfg.Policy
	isFull := ingest.CoreCollector(cfg.AgentID)
	embedded := ingest.EmbeddedCollector(cfg.AgentID)
	if cfg.Diagnostics != nil && (!isFull || !cfg.Diagnostics.valid(ns, cfg.AgentID) || cfg.Diagnostics.Ledger == cfg.QueuePath) {
		return false
	}
	if (isFull || cfg.MatchCore) != (cfg.ReadCore != nil) || (cfg.ReadCore != nil && !embedded && cfg.FallbackHost != "") ||
		(cfg.EmbeddedNetwork != nil) != (embedded && cfg.FallbackHost != "") ||
		(cfg.MatchCore && (isFull || !ingest.ValidCollectorID(cfg.AgentID))) {
		return false
	}
	u := ingest.Target(ns)
	dst, err := netip.ParseAddr(p.ServerTailnetIP)
	if u == nil || err != nil || !protocol.IsTailnetIP(dst) || dst.Is4In6() || dst.String() != p.ServerTailnetIP ||
		p.ServerBaseURL != ns.ServerURL || p.ExpectedServerNodeID != ns.ServerNodeID || ns.ServerNodeID == ns.LocalNodeID ||
		p.TransportMode != ns.Channel || p.TailnetDialer == nil || p.VerifyTailnetPeer == nil ||
		p.PublicFallback != nil || cfg.Collect == nil || !cfg.Token.IsSet() || !ingest.ValidID(cfg.AgentID) {
		return false
	}
	if cfg.FallbackHost != "" && !validFallback(cfg.FallbackHost, u.Hostname(), embedded) {
		return false
	}
	if u.Scheme == "http" {
		return p.AllowTailnetHTTP && u.Hostname() == p.ServerTailnetIP
	}
	_, ipErr := netip.ParseAddr(u.Hostname())
	return ipErr != nil && !p.AllowTailnetHTTP
}

// One session per process. A queued batch never inherits the session,
// sequence, observation time or credentials of a subsequent process.
type sampler struct {
	probes        *diagnostics
	core          full.Cursor
	start         time.Time
	boot, session string
	seq           uint64
	lastBatch     string
	lastSample    time.Time
}

// Pending writes in the current process share a session with new samples.
// A delayed ACK still commits its queue entry, but it cannot arm new probes
// or change the live schedule after a gap or a more recent sample.
func (s *sampler) liveSample(batch string, at time.Time, interval time.Duration) bool {
	age := at.Sub(s.lastSample)
	return batch != "" && batch == s.lastBatch && age >= 0 && age < interval
}

func (s *sampler) liveReceipt(batch string, at time.Time, interval time.Duration, d deliveryResult) deliveryResult {
	if !s.liveSample(batch, at, interval) {
		d.serverVersion = ""
		d.private = false
		d.passiveV1 = false
		d.relaysV1 = false
		d.reportSeconds = 0
	}
	return d
}

func newSampler() *sampler {
	return &sampler{start: time.Now(), boot: rand.Text(), session: rand.Text()}
}

func (s *sampler) batch(q *outbox, node protocol.NodeSnapshot, now time.Time) *protocol.TelemetryBatch {
	s.seq++
	id := rand.Text()
	node.LatestDiagnostic = &protocol.DiagnosticSnapshot{
		SnapshotID: id, BootID: s.boot, NodeID: node.Binding.NodeID, CapturedAt: now.UTC(),
		MonotonicOffsetNS: now.Sub(s.start).Nanoseconds(), TransportMode: q.ns.Channel,
		Reporting: node.Reporting, Lifecycle: node.Lifecycle, Capabilities: node.Capabilities,
	}
	return &protocol.TelemetryBatch{
		SchemaVersion: protocol.CurrentSchemaVersion, TargetNamespaceKey: q.ns.Key(),
		BatchID: id, BootID: s.boot, Node: node,
		IdempotencyKey: protocol.IdempotencyKey{AgentID: q.agent, InstanceID: q.ns.InstanceID, SessionID: s.session, Sequence: s.seq},
	}
}

func (s *sampler) capture(ctx context.Context, q *outbox, cfg *ContinuousConfig) (*protocol.TelemetryBatch, time.Time, error) {
	attempt, stop := context.WithTimeout(ctx, 20*time.Second)
	// Bracket status with a stable daemon identity. An intervening restart
	// must not associate paths or traffic with another running core.
	var before full.Frame
	var err error
	if cfg.ReadCore != nil {
		before, err = cfg.ReadCore(attempt)
	}
	validCore := err == nil && (cfg.ReadCore == nil || before.ValidFor(q.ns.LocalNodeID, q.agent))
	node, err := cfg.Collect(attempt)
	valid := validCore && err == nil && attempt.Err() == nil && node.Binding.NodeID == q.ns.LocalNodeID &&
		node.Binding.TailnetID == q.ns.TailnetID && ingest.ValidSnapshot(node)
	var frame full.Frame
	if valid && cfg.ReadCore != nil {
		frame, err = cfg.ReadCore(attempt)
		valid = err == nil && attempt.Err() == nil && ((ingest.FullCollector(q.agent) || cfg.MatchCore && node.OS == "linux") && frame.ValidOn(node.Binding.NodeID, node.OS) ||
			ingest.EmbeddedCollector(q.agent) && frame.ValidFor(q.ns.LocalNodeID, q.agent)) &&
			frame.Source == before.Source && frame.Revision == before.Revision && frame.LinuxProfile == before.LinuxProfile &&
			frame.Cursor >= before.Cursor && frame.Dropped >= before.Dropped
	}
	stop()
	if ctx.Err() != nil {
		return nil, time.Time{}, ctx.Err()
	}
	now := time.Now()
	var b *protocol.TelemetryBatch
	if valid {
		b = s.batch(q, node, now)
		if cfg.MatchCore {
			b.Node.CoreRef = frame.Source
		} else if cfg.ReadCore != nil {
			b.Node.LatestDiagnostic.OfflineCacheStatus = protocol.OfflineCacheEmpty
			if err := s.core.AttachAt(b, frame, now); err != nil {
				b = nil
			} else {
				if s.probes != nil {
					s.probes.attach(b, now)
				}
				s.seq = b.IdempotencyKey.Sequence
			}
		}
	}
	return b, now, nil
}

func (s *sampler) sample(ctx context.Context, q *outbox, cfg *ContinuousConfig) error {
	s.lastBatch = ""
	b, now, err := s.capture(ctx, q, cfg)
	if err != nil {
		return err
	}
	valid := b != nil
	gap, err := q.record(ctx, now, b)
	if err != nil {
		return err
	}
	if !valid {
		q.sampleFailures.Add(1)
		cfg.Notify("Lite sampling gap: local status or identity unavailable")
	} else if gap {
		cfg.Notify("Lite sampling gap: missed, expired or evicted snapshots")
	} else {
		s.lastBatch, s.lastSample = b.BatchID, now
	}
	if s.probes != nil {
		if valid && !gap {
			s.probes.observe(ctx, b, now)
		} else {
			s.probes.stopProbes()
		}
	}
	return nil
}

// Retry the same private target. A zero delay pauses delivery until the
// operator fixes a binding/credential error and restarts the process.
func retryDelay(err error, failures int) (time.Duration, string) {
	var u *sdk.UploadError
	var minimum time.Duration
	if errors.As(err, &u) {
		switch {
		case u.Kind == sdk.FailureAuthRejected:
			return 0, "Lite delivery paused: authorization rejected"
		case u.Kind == sdk.FailureConflict:
			return 0, "Lite delivery paused: binding or idempotency conflict"
		case u.StatusCode >= 400 && u.StatusCode < 500 && u.StatusCode != http.StatusTooManyRequests && u.StatusCode != http.StatusRequestTimeout:
			return 0, "Lite delivery paused: request rejected"
		}
		minimum = u.RetryAfter
	}
	// Equal jitter bounds reconnect bursts across agents. A rate-limited
	// request also honors the server's Retry-After.
	base := time.Second << min(failures, 6)
	return max(minimum, base+random.N(base)), "Lite delivery delayed: pending snapshots retained"
}

// RunContinuous samples immediately, defaulting to 30 seconds. Only one
// upload runs at a time. The sampling loop owns all SQLite I/O and does not
// hold a transaction while waiting on the network (ADR-0010).
func RunContinuous(ctx context.Context, cfg ContinuousConfig) error {
	ticker := time.NewTicker(sampleInterval)
	defer ticker.Stop()
	return scheduled(ctx, cfg, ticker.C, ticker.Reset)
}

func runContinuous(parent context.Context, cfg ContinuousConfig, ticks <-chan time.Time) (err error) {
	return scheduled(parent, cfg, ticks, nil)
}

// Never restart an unchanged ticker on every receipt. Fast outbox replays
// would otherwise keep pushing the next live sample into the future.
func nextInterval(current time.Duration, d deliveryResult) time.Duration {
	if d.private && d.err == nil {
		switch d.reportSeconds {
		case 10, 15, 30:
			return time.Duration(d.reportSeconds) * time.Second
		}
	}
	return current
}

func scheduled(parent context.Context, cfg ContinuousConfig, ticks <-chan time.Time, reset func(time.Duration)) (err error) {
	defer cfg.Token.Clear()
	if !cfg.valid() {
		return errors.New("invalid continuous Lite configuration")
	}
	if cfg.Notify == nil {
		cfg.Notify = func(string) {}
	}
	if ingest.CoreCollector(cfg.AgentID) {
		notify := cfg.Notify
		mode := "Full "
		if ingest.EmbeddedCollector(cfg.AgentID) {
			mode = "Embedded "
		}
		cfg.Notify = func(status string) { notify(strings.ReplaceAll(status, "Lite ", mode)) }
	}
	q, err := openOutbox(parent, cfg.QueuePath, cfg.Namespace, cfg.AgentID, cfg.Policy.ServerTailnetIP)
	if err != nil {
		return err
	}
	defer func() {
		if err == errOutbox && parent.Err() != nil {
			err = parent.Err()
		}
		if closeErr := q.close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	ctx, cancel := context.WithCancel(parent)
	var result <-chan deliveryResult
	s := newSampler()
	if cfg.Diagnostics != nil {
		d, openErr := newDiagnostics(ctx, &cfg, protocol.RealClock{})
		if openErr != nil {
			cfg.Notify("Lite diagnostics disabled. Cannot open private budget")
		} else {
			s.probes = d
		}
	}
	sender := newDelivery(s.session)
	defer func() {
		cancel()
		if s.probes != nil {
			err = errors.Join(err, s.probes.close())
		}
		if result != nil {
			<-result
		}
		sender.scrub()
	}()
	if err := s.sample(ctx, q, &cfg); err != nil {
		return err
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	ready := timer.C
	var pendingID int64
	var pendingBatch string
	var failures int
	var paused bool
	interval := sampleInterval
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticks:
			if err := s.sample(ctx, q, &cfg); err != nil {
				return err
			}
			if !paused && result == nil && ready == nil {
				timer.Reset(0)
				ready = timer.C
			}
		case <-ready:
			ready = nil
			id, b, health, err := q.firstForReport(ctx, time.Now())
			if err != nil {
				return err
			}
			if b == nil {
				continue
			}
			pendingID = id
			pendingBatch = b.BatchID
			sender.queue = health
			if reset != nil && !ingest.EmbeddedCollector(cfg.AgentID) && s.liveSample(pendingBatch, time.Now(), interval) {
				sender.sampleSeconds = int(interval / time.Second)
			}
			done := make(chan deliveryResult, 1)
			result = done
			go func() {
				attempt, stop := context.WithTimeout(ctx, 45*time.Second)
				defer stop()
				done <- sender.deliver(attempt, &cfg, *b, uploadSnapshot)
			}()
		case delivery := <-result:
			result = nil
			delivery = s.liveReceipt(pendingBatch, time.Now(), interval, delivery)
			if delivery.private && delivery.err == nil {
				s.core.IncludePassive = delivery.passiveV1
				s.core.IncludeRelays = delivery.relaysV1
			}
			if s.probes != nil {
				s.probes.delivered(delivery)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			delay := 200 * time.Millisecond // At most five replayed batches per second.
			if delivery.notice != "" {
				cfg.Notify(delivery.notice)
			}
			if delivery.err == nil {
				if err := q.acknowledge(ctx, pendingID); err != nil {
					return err
				}
				if next := nextInterval(interval, delivery); reset != nil && next != interval {
					interval = next
					reset(next)
				}
				failures = 0
				if cfg.Acknowledged != nil {
					cfg.Acknowledged(delivery.serverVersion)
				} else {
					cfg.Notify("Lite snapshot acknowledged")
				}
			} else {
				var message string
				delay, message = retryDelay(delivery.err, failures)
				failures++
				if delay == 0 && cfg.StopOnRejection {
					var u *sdk.UploadError
					if errors.As(delivery.err, &u) && u.Kind == sdk.FailureAuthRejected {
						return ErrAuthorizationRejected
					}
					return ErrDeliveryRejected
				}
				cfg.Notify(message)
				if delay == 0 {
					paused = true
					continue
				}
			}
			timer.Reset(delay)
			ready = timer.C
		}
	}
}
