package sdk

import (
	"context"
	"errors"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	defaultMaxTrackedPeers    = 2048
	defaultMaxUnderlayRecords = 256
)

var (
	// ErrNilSystemDial indicates a missing underlying dial callback passed to WrapSystemDial.
	ErrNilSystemDial = errors.New("system dial function is nil")
	// ErrAdapterClosed indicates operations attempted after CoreObserverAdapter shutdown.
	ErrAdapterClosed = errors.New("observer adapter is closed")
)

// OverlayPathKind reflects raw magicsock path labels emitted by upstream hooks
// (see upstream/metacubex-tailscale/0001-magicsock-observer-hooks.patch).
type OverlayPathKind string

const (
	OverlayPathUnknown       OverlayPathKind = "unknown"
	OverlayPathDirectIPv4    OverlayPathKind = "direct_ipv4"
	OverlayPathDirectIPv6    OverlayPathKind = "direct_ipv6"
	OverlayPathPeerRelayIPv4 OverlayPathKind = "peer_relay_ipv4"
	OverlayPathPeerRelayIPv6 OverlayPathKind = "peer_relay_ipv6"
	OverlayPathPeerRelay     OverlayPathKind = "peer_relay"
	OverlayPathDERP          OverlayPathKind = "derp"
)

// ProtocolPathType normalizes the upstream magicsock path label onto protocol.PathType.
func (k OverlayPathKind) ProtocolPathType() protocol.PathType {
	return protocol.NormalizeUpstreamPathType(string(k))
}

// RawPathTransitionEvent represents a non-blocking path transition emitted by
// MagicSock hooks without holding engine locks during delivery.
type RawPathTransitionEvent struct {
	PeerNodeID        string
	PreviousPath      OverlayPathKind
	CurrentPath       OverlayPathKind
	DERPRegionID      int
	ActiveEndpoint    string
	RTTMs             *float64
	ReasonCode        string
	Source            protocol.EvidenceSource
	Confidence        protocol.CausalConfidence
	ArbitrationCause  protocol.ArbitrationCause
	ObservedAt        time.Time
	MonotonicOffsetNS int64
}

// RawPeerTrafficCounters captures per-peer cumulative counters emitted asynchronously
// by an upstream MagicSock/Conn hook or poll reader.
type RawPeerTrafficCounters struct {
	PeerNodeID        string
	PeerDNSName       string
	PeerTailnetIPs    []string
	Path              OverlayPathKind
	DERPRegionID      int
	ActiveEndpoint    string
	Activity          protocol.ActivityState
	RTTMs             *float64
	TxBytes           uint64
	RxBytes           uint64
	TxPackets         uint64
	RxPackets         uint64
	BootGeneration    uint64
	CounterSourceID   string
	Layer             string
	Source            protocol.EvidenceSource
	Confidence        protocol.CausalConfidence
	Observed          bool
	ObservedAt        time.Time
	MonotonicOffsetNS int64
}

// UnderlayDialRecordInput records an underlay connection outcome emitted after
// SystemDial returns (never while holding engine locks or blocking data paths).
type UnderlayDialRecordInput struct {
	DialID            string
	TargetAddr        string
	ResolvedIP        string
	Network           string
	DurationMs        *float64
	Succeeded         bool
	ProxyBypassed     bool
	Cause             protocol.ArbitrationCause
	Err               error
	ObservedAt        time.Time
	MonotonicOffsetNS int64
}

// MagicSockObserver receives non-blocking read-only notifications from upstream
// magicsock hooks without calling unstable (*tsnet.Server).Sys().
type MagicSockObserver interface {
	OnPathTransition(ev RawPathTransitionEvent)
	OnPeerTraffic(sample RawPeerTrafficCounters)
}

// MagicSockConnInjector binds read-only observation hooks to a tsnet/tailscaled core.
type MagicSockConnInjector interface {
	AttachMagicSockObserver(observer MagicSockObserver) (detach func(), err error)
	PollPeerSnapshot(ctx context.Context) ([]RawPeerTrafficCounters, error)
}

// SystemDialFunc matches Mihomo/tsnet underlay SystemDial signatures.
type SystemDialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// UnderlayEvidenceRecorder consumes non-blocking underlay dial observations.
type UnderlayEvidenceRecorder interface {
	RecordUnderlayDial(rec UnderlayDialRecordInput)
}

// UnderlayDialBinding binds a base SystemDialFunc to an UnderlayEvidenceRecorder.
type UnderlayDialBinding struct {
	Base         SystemDialFunc
	Recorder     UnderlayEvidenceRecorder
	Clock        protocol.MonotonicClock
	DefaultCause protocol.ArbitrationCause
	BypassProxy  bool
}

var dialSeqCounter atomic.Uint64

// WrapSystemDial wraps an explicit SystemDialFunc to record read-only underlay dial
// outcomes strictly AFTER the dial completes, without modifying target, network,
// proxy routing, or blocking the caller's network path (PRD D04, D07, T26, T45).
func WrapSystemDial(binding UnderlayDialBinding) SystemDialFunc {
	cause := binding.DefaultCause
	if cause == "" {
		cause = protocol.ArbitrationCauseUnderlayConnect
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if binding.Base == nil {
			return nil, ErrNilSystemDial
		}
		var startTime time.Time
		var startMono int64
		if binding.Clock != nil {
			startTime = binding.Clock.Now()
			startMono = binding.Clock.MonotonicOffsetNS()
		} else {
			startTime = time.Now()
		}

		conn, err := binding.Base(ctx, network, addr)

		var endMono int64
		var obsTime time.Time
		var durMs float64
		if binding.Clock != nil {
			obsTime = binding.Clock.Now()
			endMono = binding.Clock.MonotonicOffsetNS()
			if endMono >= startMono {
				durMs = float64(endMono-startMono) / 1e6
			} else {
				durMs = float64(obsTime.Sub(startTime).Nanoseconds()) / 1e6
			}
		} else {
			obsTime = time.Now()
			durMs = float64(obsTime.Sub(startTime).Nanoseconds()) / 1e6
		}
		if durMs < 0 {
			durMs = 0
		}

		var resolvedIP string
		if conn != nil && conn.RemoteAddr() != nil {
			if tcpAddr, ok := conn.RemoteAddr().(*net.TCPAddr); ok && tcpAddr.IP != nil {
				resolvedIP = tcpAddr.IP.String()
			} else if udpAddr, ok := conn.RemoteAddr().(*net.UDPAddr); ok && udpAddr.IP != nil {
				resolvedIP = udpAddr.IP.String()
			}
		}

		if binding.Recorder != nil {
			durCopy := durMs
			binding.Recorder.RecordUnderlayDial(UnderlayDialRecordInput{
				DialID:            formatDialID(dialSeqCounter.Add(1)),
				TargetAddr:        addr,
				ResolvedIP:        resolvedIP,
				Network:           network,
				DurationMs:        &durCopy,
				Succeeded:         err == nil,
				ProxyBypassed:     binding.BypassProxy,
				Cause:             cause,
				Err:               err,
				ObservedAt:        obsTime,
				MonotonicOffsetNS: endMono,
			})
		}

		return conn, err
	}
}

func formatDialID(seq uint64) string {
	var buf [32]byte
	pos := len(buf)
	if seq == 0 {
		pos--
		buf[pos] = '0'
	} else {
		for seq > 0 {
			pos--
			buf[pos] = byte('0' + seq%10)
			seq /= 10
		}
	}
	prefix := "dial-"
	out := make([]byte, len(prefix)+len(buf)-pos)
	copy(out, prefix)
	copy(out[len(prefix):], buf[pos:])
	return string(out)
}

// Adapter freezes docs/ARCHITECTURE.md §5's read-only collector interface.
type Adapter interface {
	Capabilities(ctx context.Context) (protocol.Capabilities, error)
	SubscribeEvents(ctx context.Context, out chan<- protocol.Event) error
	Snapshot(ctx context.Context) (protocol.NodeSnapshot, error)
}

// CoreAdapterConfig configures a CoreObserverAdapter.
type CoreAdapterConfig struct {
	Binding        protocol.TailnetBinding
	Hostname       string
	OS             string
	AgentMode      protocol.AgentMode
	AgentVersion   string
	UpstreamCommit string
	ProbeMode      protocol.ProbeMode
	InstanceID     string
	SessionID      string
	CounterSource  string
	BootGeneration uint64
	Capabilities   protocol.Capabilities
	Clock          protocol.MonotonicClock
	Queue          *BoundedQueue
	Injector       MagicSockConnInjector
}

type peerTracker struct {
	sample        protocol.PeerLinkSample
	prevObserved  bool
	prevTxBytes   uint64
	prevRxBytes   uint64
	prevTxPackets uint64
	prevRxPackets uint64
	lastSeenOrder uint64
}

// CoreObserverAdapter implements Adapter, MagicSockObserver, and UnderlayEvidenceRecorder
// using strictly non-blocking in-memory updates and zero I/O under locks.
type CoreObserverAdapter struct {
	mu                sync.Mutex
	closed            bool
	cfg               CoreAdapterConfig
	clock             protocol.MonotonicClock
	nextSeq           uint64
	peerUpdateOrder   uint64
	peers             map[string]*peerTracker
	underlay          []protocol.UnderlayRecord
	underlayIndex     map[string]int
	underlayTotal     uint64
	underlayFailed    uint64
	subNextID         uint64
	subscribers       map[uint64]chan<- protocol.Event
	subscriberDropped uint64
	detachHook        func()
}

// NewCoreObserverAdapter creates a CoreObserverAdapter ready to accept MagicSock and
// SystemDial callbacks. If cfg.Injector is provided, it attaches non-blockingly.
func NewCoreObserverAdapter(cfg CoreAdapterConfig) (*CoreObserverAdapter, error) {
	if err := cfg.Binding.Validate(); err != nil {
		return nil, err
	}
	if !cfg.AgentMode.IsValid() {
		cfg.AgentMode = protocol.AgentModeEmbedded
	}
	if !cfg.ProbeMode.IsValid() {
		cfg.ProbeMode = protocol.ProbeModePassive
	}
	if cfg.Capabilities == (protocol.Capabilities{}) {
		cfg.Capabilities = protocol.DefaultCapabilitiesForMode(cfg.AgentMode)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = protocol.NewSessionClock()
	}
	if cfg.InstanceID == "" {
		cfg.InstanceID = cfg.Binding.NodeID
	}
	if cfg.SessionID == "" {
		cfg.SessionID = "session-1"
	}
	if cfg.CounterSource == "" {
		cfg.CounterSource = "tsnet:" + cfg.Binding.NodeID
	}
	a := &CoreObserverAdapter{
		cfg:           cfg,
		clock:         clk,
		peers:         make(map[string]*peerTracker),
		underlayIndex: make(map[string]int),
		subscribers:   make(map[uint64]chan<- protocol.Event),
	}
	if cfg.Injector != nil {
		detach, err := cfg.Injector.AttachMagicSockObserver(a)
		if err != nil {
			return nil, err
		}
		a.detachHook = detach
	}
	return a, nil
}

// Capabilities reports what read-only observations and probes are supported.
func (a *CoreObserverAdapter) Capabilities(ctx context.Context) (protocol.Capabilities, error) {
	if err := ctx.Err(); err != nil {
		return protocol.Capabilities{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return protocol.Capabilities{}, ErrAdapterClosed
	}
	return a.cfg.Capabilities, nil
}

// SubscribeEvents registers out for non-blocking event delivery until ctx is canceled.
// Slow receivers never block OnPathTransition, OnPeerTraffic, or RecordUnderlayDial;
// undeliverable events are dropped cleanly and counted in SubscriberDroppedCount().
func (a *CoreObserverAdapter) SubscribeEvents(ctx context.Context, out chan<- protocol.Event) error {
	if out == nil {
		return errors.New("subscriber channel is nil")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return ErrAdapterClosed
	}
	a.subNextID++
	subID := a.subNextID
	a.subscribers[subID] = out
	a.mu.Unlock()

	<-ctx.Done()

	a.mu.Lock()
	delete(a.subscribers, subID)
	a.mu.Unlock()
	return ctx.Err()
}

// Close detaches any active MagicSock hook and tears down subscriber registrations.
func (a *CoreObserverAdapter) Close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	detach := a.detachHook
	a.detachHook = nil
	clear(a.subscribers)
	a.mu.Unlock()

	if detach != nil {
		detach()
	}
}

// SubscriberDroppedCount returns how many events were skipped on full subscriber channels.
func (a *CoreObserverAdapter) SubscriberDroppedCount() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.subscriberDropped
}

// OnPathTransition handles a non-blocking path switch notification from MagicSock.
func (a *CoreObserverAdapter) OnPathTransition(raw RawPathTransitionEvent) {
	now, mono := a.resolveTimes(raw.ObservedAt, raw.MonotonicOffsetNS)
	prevPath := raw.PreviousPath.ProtocolPathType()
	curPath := raw.CurrentPath.ProtocolPathType()
	src := raw.Source
	if src == "" {
		src = protocol.SourceObserved
	}
	conf := raw.Confidence
	if conf == "" {
		conf = protocol.ConfidenceHigh
	}
	severity := protocol.SeverityInfo
	evType := protocol.EventPathChanged
	if prevPath == "" || prevPath == protocol.PathTypeUnknown {
		evType = protocol.EventPathSelected
	} else if prevPath != protocol.PathTypeDERP && curPath == protocol.PathTypeDERP {
		evType = protocol.EventPathDegraded
		severity = protocol.SeverityWarn
	} else if prevPath == protocol.PathTypeDERP && (curPath == protocol.PathTypeDirectIPv4 || curPath == protocol.PathTypeDirectIPv6) {
		evType = protocol.EventPathRecovered
	}

	var rttCopy *float64
	if raw.RTTMs != nil {
		v := *raw.RTTMs
		rttCopy = &v
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	if tr, ok := a.peers[raw.PeerNodeID]; ok {
		tr.sample.PathType = curPath
		tr.sample.DERPRegionID = raw.DERPRegionID
		if raw.ActiveEndpoint != "" {
			tr.sample.ActiveEndpoint = raw.ActiveEndpoint
		}
		if rttCopy != nil {
			tr.sample.RTTMs = rttCopy
		}
		tr.sample.Observed = true
		tr.sample.LastSeenAt = now
		tr.sample.MonotonicOffsetNS = mono
	}

	a.nextSeq++
	ev := protocol.Event{
		SchemaVersion:     protocol.CurrentSchemaVersion,
		TailnetID:         a.cfg.Binding.TailnetID,
		AgentID:           a.cfg.Binding.NodeID,
		InstanceID:        a.cfg.InstanceID,
		SessionID:         a.cfg.SessionID,
		Sequence:          a.nextSeq,
		ObservedAt:        now,
		MonotonicOffsetNS: mono,
		CounterSourceID:   a.cfg.CounterSource,
		SourceNodeID:      a.cfg.Binding.NodeID,
		TargetNodeID:      raw.PeerNodeID,
		Event:             evType,
		Severity:          severity,
		Source:            src,
		Confidence:        conf,
		Path: &protocol.PathTransition{
			Previous:     prevPath,
			Current:      curPath,
			DERPRegionID: raw.DERPRegionID,
		},
		Activity:         protocol.ActivityActive,
		RTTMs:            rttCopy,
		ReasonCode:       protocol.RedactSecrets(raw.ReasonCode),
		ArbitrationCause: raw.ArbitrationCause,
	}
	queue := a.cfg.Queue
	subs := a.snapshotSubscribersLocked()
	a.mu.Unlock()

	a.dispatchNonBlocking(ev, queue, subs)
}

// OnPeerTraffic records non-blocking cumulative traffic counters and computes safe deltas.
func (a *CoreObserverAdapter) OnPeerTraffic(raw RawPeerTrafficCounters) {
	if raw.PeerNodeID == "" {
		return
	}
	now, mono := a.resolveTimes(raw.ObservedAt, raw.MonotonicOffsetNS)
	pathType := raw.Path.ProtocolPathType()
	layer := raw.Layer
	if layer == "" {
		layer = "magicsock"
	}
	counterSource := raw.CounterSourceID
	if counterSource == "" {
		counterSource = a.cfg.CounterSource
	}
	src := raw.Source
	if src == "" {
		if raw.Observed {
			src = protocol.SourceObserved
		} else {
			src = protocol.SourceUnknown
		}
	}
	conf := raw.Confidence
	if conf == "" {
		if raw.Observed {
			conf = protocol.ConfidenceHigh
		} else {
			conf = protocol.ConfidenceLow
		}
	}
	activity := raw.Activity
	if activity == "" {
		activity = protocol.ActivityUnknown
	}
	var rttCopy *float64
	if raw.RTTMs != nil {
		v := *raw.RTTMs
		rttCopy = &v
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}

	tr, exists := a.peers[raw.PeerNodeID]
	if !exists {
		if len(a.peers) >= defaultMaxTrackedPeers {
			a.evictOldestPeerLocked()
		}
		tr = &peerTracker{}
		a.peers[raw.PeerNodeID] = tr
	}

	delta := protocol.ComputeCounterDelta(
		tr.prevObserved,
		tr.prevTxBytes, tr.prevRxBytes, tr.prevTxPackets, tr.prevRxPackets,
		raw.TxBytes, raw.RxBytes, raw.TxPackets, raw.RxPackets,
	)
	tr.prevObserved = true
	tr.prevTxBytes = raw.TxBytes
	tr.prevRxBytes = raw.RxBytes
	tr.prevTxPackets = raw.TxPackets
	tr.prevRxPackets = raw.RxPackets
	a.peerUpdateOrder++
	tr.lastSeenOrder = a.peerUpdateOrder

	dedupKey := protocol.CounterDedupKey{
		CounterSourceID: counterSource,
		BootGeneration:  raw.BootGeneration,
		PeerID:          raw.PeerNodeID,
		Direction:       "tx",
		PathType:        pathType,
		Layer:           layer,
	}

	ips := make([]string, len(raw.PeerTailnetIPs))
	copy(ips, raw.PeerTailnetIPs)

	tr.sample = protocol.PeerLinkSample{
		PeerNodeID:        raw.PeerNodeID,
		PeerDNSName:       raw.PeerDNSName,
		PeerTailnetIPs:    ips,
		PathType:          pathType,
		Activity:          activity,
		ActiveEndpoint:    raw.ActiveEndpoint,
		DERPRegionID:      raw.DERPRegionID,
		RTTMs:             rttCopy,
		TxBytesDelta:      delta.DeltaTxBytes,
		RxBytesDelta:      delta.DeltaRxBytes,
		TxPacketsDelta:    delta.DeltaTxPackets,
		RxPacketsDelta:    delta.DeltaRxPackets,
		DedupKey:          dedupKey,
		Source:            src,
		Confidence:        conf,
		Observed:          raw.Observed,
		LastSeenAt:        now,
		MonotonicOffsetNS: mono,
	}
	a.mu.Unlock()
}

// RecordUnderlayDial records a SystemDial outcome using T78 cause arbitration
// without performing any blocking I/O.
func (a *CoreObserverAdapter) RecordUnderlayDial(in UnderlayDialRecordInput) {
	now, mono := a.resolveTimes(in.ObservedAt, in.MonotonicOffsetNS)
	cause := in.Cause
	if cause == "" {
		cause = protocol.ArbitrationCauseUnderlayConnect
	}
	var errText string
	if in.Err != nil {
		errText = protocol.RedactSecrets(in.Err.Error())
	}
	var durCopy *float64
	if in.DurationMs != nil {
		v := *in.DurationMs
		durCopy = &v
	}

	rec := protocol.UnderlayRecord{
		DialID:            in.DialID,
		TargetAddr:        in.TargetAddr,
		ResolvedIP:        in.ResolvedIP,
		Network:           in.Network,
		DurationMs:        durCopy,
		Succeeded:         in.Succeeded,
		ProxyBypassed:     in.ProxyBypassed,
		Cause:             cause,
		ErrorRedacted:     errText,
		ObservedAt:        now,
		MonotonicOffsetNS: mono,
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.underlayTotal++
	if !rec.Succeeded {
		a.underlayFailed++
	}
	if rec.DialID != "" {
		if idx, exists := a.underlayIndex[rec.DialID]; exists && idx >= 0 && idx < len(a.underlay) {
			rec.Cause = protocol.ArbitrateCause(a.underlay[idx].Cause, rec.Cause)
			a.underlay[idx] = rec
			a.mu.Unlock()
			return
		}
	}
	if len(a.underlay) >= defaultMaxUnderlayRecords {
		evicted := a.underlay[0]
		copy(a.underlay, a.underlay[1:])
		a.underlay = a.underlay[:len(a.underlay)-1]
		delete(a.underlayIndex, evicted.DialID)
		for id, pos := range a.underlayIndex {
			a.underlayIndex[id] = pos - 1
		}
	}
	idx := len(a.underlay)
	a.underlay = append(a.underlay, rec)
	if rec.DialID != "" {
		a.underlayIndex[rec.DialID] = idx
	}
	a.mu.Unlock()
}

// Snapshot gathers a consistent point-in-time NodeSnapshot without fabricating
// missing RTT or unobserved path claims (PRD T11, T37, T67).
func (a *CoreObserverAdapter) Snapshot(ctx context.Context) (protocol.NodeSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return protocol.NodeSnapshot{}, err
	}

	// Optionally poll external MagicSockConnInjector OUTSIDE adapter lock to honor
	// non-blocking & lock-ordering rules (AGENTS.md §4.1).
	var polled []RawPeerTrafficCounters
	if a.cfg.Injector != nil {
		var err error
		polled, err = a.cfg.Injector.PollPeerSnapshot(ctx)
		if err != nil {
			return protocol.NodeSnapshot{}, err
		}
		for _, p := range polled {
			a.OnPeerTraffic(p)
		}
	}

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return protocol.NodeSnapshot{}, ErrAdapterClosed
	}

	peers := make([]protocol.PeerLinkSample, 0, len(a.peers))
	for _, tr := range a.peers {
		s := tr.sample
		if s.PeerTailnetIPs != nil {
			cp := make([]string, len(s.PeerTailnetIPs))
			copy(cp, s.PeerTailnetIPs)
			s.PeerTailnetIPs = cp
		}
		peers = append(peers, s)
	}
	sort.Slice(peers, func(i, j int) bool {
		return peers[i].PeerNodeID < peers[j].PeerNodeID
	})

	underlayRecs := make([]protocol.UnderlayRecord, len(a.underlay))
	copy(underlayRecs, a.underlay)

	now := a.clock.Now()
	mono := a.clock.MonotonicOffsetNS()

	snap := protocol.NodeSnapshot{
		Binding:        a.cfg.Binding,
		Hostname:       a.cfg.Hostname,
		OS:             a.cfg.OS,
		AgentMode:      a.cfg.AgentMode,
		AgentVersion:   a.cfg.AgentVersion,
		UpstreamCommit: a.cfg.UpstreamCommit,
		ProbeMode:      a.cfg.ProbeMode,
		Capabilities:   a.cfg.Capabilities,
		Lifecycle:      protocol.LifecycleRunning,
		Reporting:      protocol.ReportingHealthy,
		Peers:          peers,
		Underlay: &protocol.UnderlaySnapshot{
			SampledAt:   now,
			TotalDials:  a.underlayTotal,
			FailedDials: a.underlayFailed,
			Records:     underlayRecs,
		},
		LatestDiagnostic: &protocol.DiagnosticSnapshot{
			SnapshotID:        "snap-" + a.cfg.InstanceID,
			BootID:            a.cfg.SessionID,
			NodeID:            a.cfg.Binding.NodeID,
			CapturedAt:        now,
			MonotonicOffsetNS: mono,
			Reporting:         protocol.ReportingHealthy,
			Lifecycle:         protocol.LifecycleRunning,
			Capabilities:      a.cfg.Capabilities,
		},
	}
	a.mu.Unlock()

	snap.Sanitize()
	return snap, nil
}

func (a *CoreObserverAdapter) resolveTimes(observed time.Time, mono int64) (time.Time, int64) {
	if observed.IsZero() {
		observed = a.clock.Now()
	}
	if mono <= 0 {
		mono = a.clock.MonotonicOffsetNS()
	}
	return observed, mono
}

func (a *CoreObserverAdapter) evictOldestPeerLocked() {
	var oldestKey string
	var oldestOrder uint64
	first := true
	for k, v := range a.peers {
		if first || v.lastSeenOrder < oldestOrder {
			first = false
			oldestKey = k
			oldestOrder = v.lastSeenOrder
		}
	}
	if oldestKey != "" {
		delete(a.peers, oldestKey)
	}
}

func (a *CoreObserverAdapter) snapshotSubscribersLocked() []chan<- protocol.Event {
	if len(a.subscribers) == 0 {
		return nil
	}
	subs := make([]chan<- protocol.Event, 0, len(a.subscribers))
	for _, ch := range a.subscribers {
		subs = append(subs, ch)
	}
	return subs
}

func (a *CoreObserverAdapter) dispatchNonBlocking(ev protocol.Event, queue *BoundedQueue, subs []chan<- protocol.Event) {
	ev.Sanitize()
	if queue != nil {
		if res := queue.Enqueue(ev); res.AssignedSeq != 0 {
			ev.Sequence = res.AssignedSeq
		}
	}
	if len(subs) == 0 {
		return
	}
	var dropped uint64
	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
			dropped++
		}
	}
	if dropped > 0 {
		a.mu.Lock()
		a.subscriberDropped += dropped
		a.mu.Unlock()
	}
}
