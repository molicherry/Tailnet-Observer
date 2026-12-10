package g07isolation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// TargetNamespace scopes credentials and offline telemetry queues strictly to one target binding (T73).
type TargetNamespace struct {
	ServerNodeID    string
	TailnetID       string
	LocalNodeID     string
	InstanceID      string
	TargetURL       string
	PublicBackupURL string
}

var (
	ErrInvalidNamespace      = errors.New("invalid target namespace")
	ErrCredentialConflict    = errors.New("conflicting credentials: provide exactly one of token, bootstrap_token, or token_ref")
	ErrCredentialMissing     = errors.New("missing credential: provide one of token, bootstrap_token, or token_ref")
	ErrTargetSealed          = errors.New("target namespace has been sealed after target switch")
	ErrNoActiveTarget        = errors.New("no active target namespace configured")
	ErrStaleTargetEpoch      = errors.New("upload acknowledgement rejected due to stale target epoch")
	ErrAuthRejectedNoBackoff = errors.New("authentication or authorization rejected; public fallback forbidden")
)

// Validate verifies required binding fields on TargetNamespace.
func (ns TargetNamespace) Validate() error {
	if strings.TrimSpace(ns.ServerNodeID) == "" {
		return fmt.Errorf("%w: server_node_id required", ErrInvalidNamespace)
	}
	if strings.TrimSpace(ns.TailnetID) == "" {
		return fmt.Errorf("%w: tailnet_id required", ErrInvalidNamespace)
	}
	if strings.TrimSpace(ns.LocalNodeID) == "" {
		return fmt.Errorf("%w: local_node_id required", ErrInvalidNamespace)
	}
	if strings.TrimSpace(ns.InstanceID) == "" {
		return fmt.Errorf("%w: instance_id required", ErrInvalidNamespace)
	}
	if strings.TrimSpace(ns.TargetURL) == "" {
		return fmt.Errorf("%w: target_url required", ErrInvalidNamespace)
	}
	return nil
}

// Key computes a deterministic length-framed SHA-256 namespace key.
func (ns TargetNamespace) Key() string {
	fields := []string{
		strings.TrimSpace(ns.ServerNodeID),
		strings.TrimSpace(ns.TailnetID),
		strings.TrimSpace(ns.LocalNodeID),
		strings.TrimSpace(ns.InstanceID),
		strings.TrimSpace(ns.TargetURL),
		strings.TrimSpace(ns.PublicBackupURL),
	}
	h := sha256.New()
	for _, f := range fields {
		_, _ = fmt.Fprintf(h, "%d:%s|", len(f), f)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// EventPriority ranks telemetry retention importance during bounded queue pressure.
type EventPriority uint8

const (
	PriorityLow    EventPriority = 0
	PriorityNormal EventPriority = 1
	PriorityHigh   EventPriority = 2
)

// TelemetryEvent represents a non-secret observation queued for upload.
type TelemetryEvent struct {
	Sequence     uint64
	ObservedAt   time.Time
	EventType    string
	Priority     EventPriority
	SourceNodeID string
	TargetNodeID string
	Payload      string
}

// GapRecord records bounded queue drops explicitly so telemetry gaps are never hidden (T67/AT14).
type GapRecord struct {
	DroppedAt       time.Time
	DroppedSequence uint64
	DroppedPriority EventPriority
	NamespaceKey    string
	Reason          string
}

// EnqueueResult reports non-blocking enqueue outcome.
type EnqueueResult struct {
	Accepted       bool
	DroppedOld     bool
	DroppedSelf    bool
	RejectedSealed bool
	QueueDepth     int
}

// QueueStats summarizes current queue capacity, depth, and drops.
type QueueStats struct {
	Depth        int
	Capacity     int
	DroppedCount uint64
	GapCount     int
	Sealed       bool
}

// BoundedTelemetryQueue is a fixed-capacity, non-blocking, race-safe queue (T26/AT14/AT25).
type BoundedTelemetryQueue struct {
	mu           sync.Mutex
	capacity     int
	maxGaps      int
	namespaceKey string
	clock        Clock
	items        []TelemetryEvent
	gaps         []GapRecord
	droppedCount uint64
	sealed       bool
}

// NewBoundedTelemetryQueue allocates a bounded non-blocking queue for one TargetNamespace.
func NewBoundedTelemetryQueue(capacity int, namespaceKey string, clk Clock) *BoundedTelemetryQueue {
	if capacity <= 0 {
		capacity = 64
	}
	if clk == nil {
		clk = RealClock{}
	}
	maxGaps := capacity
	if maxGaps < 64 {
		maxGaps = 64
	}
	return &BoundedTelemetryQueue{
		capacity:     capacity,
		maxGaps:      maxGaps,
		namespaceKey: namespaceKey,
		clock:        clk,
		items:        make([]TelemetryEvent, 0, capacity),
	}
}

// Enqueue inserts ev without ever blocking the caller. On overflow it drops the oldest
// lower-priority entry (or incoming low-priority if all queued items have higher priority,
// otherwise the oldest queued entry) and records a gap.
func (q *BoundedTelemetryQueue) Enqueue(ev TelemetryEvent) EnqueueResult {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.sealed {
		return EnqueueResult{RejectedSealed: true, QueueDepth: len(q.items)}
	}

	if len(q.items) < q.capacity {
		q.items = append(q.items, ev)
		return EnqueueResult{Accepted: true, QueueDepth: len(q.items)}
	}

	// Queue is at capacity: find oldest item with lowest priority strictly below ev.Priority.
	evictIdx := -1
	lowestPrio := ev.Priority
	for i, item := range q.items {
		if item.Priority < lowestPrio {
			lowestPrio = item.Priority
			evictIdx = i
			if lowestPrio == PriorityLow {
				break
			}
		}
	}

	if evictIdx == -1 {
		// Check if all queued items have strictly higher priority than incoming ev.
		allHigher := true
		for _, item := range q.items {
			if item.Priority <= ev.Priority {
				allHigher = false
				break
			}
		}
		if allHigher {
			q.recordDropLocked(ev, "queue_full_drop_low_priority")
			return EnqueueResult{Accepted: false, DroppedSelf: true, QueueDepth: len(q.items)}
		}
		// Evict oldest entry (FIFO).
		evictIdx = 0
	}

	dropped := q.items[evictIdx]
	q.recordDropLocked(dropped, "queue_full_evict_oldest_or_low_priority")
	copy(q.items[evictIdx:], q.items[evictIdx+1:])
	q.items[len(q.items)-1] = ev

	return EnqueueResult{Accepted: true, DroppedOld: true, QueueDepth: len(q.items)}
}

func (q *BoundedTelemetryQueue) recordDropLocked(dropped TelemetryEvent, reason string) {
	q.droppedCount++
	rec := GapRecord{
		DroppedAt:       q.clock.Now(),
		DroppedSequence: dropped.Sequence,
		DroppedPriority: dropped.Priority,
		NamespaceKey:    q.namespaceKey,
		Reason:          reason,
	}
	if len(q.gaps) >= q.maxGaps {
		copy(q.gaps, q.gaps[1:])
		q.gaps[len(q.gaps)-1] = rec
		return
	}
	q.gaps = append(q.gaps, rec)
}

// PeekBatch returns up to max queued items without removing them until ACK.
func (q *BoundedTelemetryQueue) PeekBatch(max int) []TelemetryEvent {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.sealed || len(q.items) == 0 || max <= 0 {
		return nil
	}
	n := max
	if n > len(q.items) {
		n = len(q.items)
	}
	out := make([]TelemetryEvent, n)
	copy(out, q.items[:n])
	return out
}

// AckThrough removes all queued events with Sequence <= ackedThroughSeq.
func (q *BoundedTelemetryQueue) AckThrough(ackedThroughSeq uint64) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.sealed || len(q.items) == 0 {
		return 0
	}
	kept := q.items[:0]
	removed := 0
	for _, item := range q.items {
		if item.Sequence <= ackedThroughSeq {
			removed++
			continue
		}
		kept = append(kept, item)
	}
	for i := len(kept); i < len(q.items); i++ {
		q.items[i] = TelemetryEvent{}
	}
	q.items = kept
	return removed
}

// DequeueBatch pops up to max queued items immediately.
func (q *BoundedTelemetryQueue) DequeueBatch(max int) []TelemetryEvent {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.sealed || len(q.items) == 0 || max <= 0 {
		return nil
	}
	n := max
	if n > len(q.items) {
		n = len(q.items)
	}
	out := make([]TelemetryEvent, n)
	copy(out, q.items[:n])
	copy(q.items, q.items[n:])
	rem := len(q.items) - n
	for i := rem; i < len(q.items); i++ {
		q.items[i] = TelemetryEvent{}
	}
	q.items = q.items[:rem]
	return out
}

// Seal locks the queue and clears buffered unsent telemetry on target switch.
func (q *BoundedTelemetryQueue) Seal() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sealed = true
	clear(q.items)
	q.items = nil
}

// Stats returns a consistent snapshot of queue depth and drop counters.
func (q *BoundedTelemetryQueue) Stats() QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	return QueueStats{
		Depth:        len(q.items),
		Capacity:     q.capacity,
		DroppedCount: q.droppedCount,
		GapCount:     len(q.gaps),
		Sealed:       q.sealed,
	}
}

// Gaps returns recorded overflow gap entries.
func (q *BoundedTelemetryQueue) Gaps() []GapRecord {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]GapRecord, len(q.gaps))
	copy(out, q.gaps)
	return out
}

// CredentialConfig enforces PROTOCOL.md §4 three-way credential mutual exclusion.
type CredentialConfig struct {
	Token          string
	BootstrapToken string
	TokenRef       string
}

// ValidateCredentialConfig ensures exactly one of Token, BootstrapToken, or TokenRef is set,
// without ever embedding secret values in error messages.
func ValidateCredentialConfig(cfg CredentialConfig) (kind string, err error) {
	count := 0
	if strings.TrimSpace(cfg.Token) != "" {
		count++
		kind = "token"
	}
	if strings.TrimSpace(cfg.BootstrapToken) != "" {
		count++
		kind = "bootstrap_token"
	}
	if strings.TrimSpace(cfg.TokenRef) != "" {
		count++
		kind = "token_ref"
	}
	if count == 0 {
		return "", ErrCredentialMissing
	}
	if count > 1 {
		return "", ErrCredentialConflict
	}
	return kind, nil
}

type targetSlot struct {
	namespace TargetNamespace
	nsKey     string
	cred      CredentialConfig
	credKind  string
	queue     *BoundedTelemetryQueue
	ctx       context.Context
	cancel    context.CancelFunc
	epoch     uint64
	sealed    bool
}

// ActiveUploadBatch contains credentials and events strictly bound to the active unsealed target.
type ActiveUploadBatch struct {
	Namespace      TargetNamespace
	NamespaceKey   string
	Credential     CredentialConfig
	CredentialKind string
	Events         []TelemetryEvent
	Epoch          uint64
}

// TargetIsolatedStore isolates bound credentials and telemetry queues by TargetNamespace
// and cancels/seals prior target state immediately upon SwitchTarget (T73, AT10).
type TargetIsolatedStore struct {
	mu          sync.Mutex
	clock       Clock
	active      *targetSlot
	sealedSlots map[string]int
	nextEpoch   uint64
}

// NewTargetIsolatedStore creates an empty TargetIsolatedStore.
func NewTargetIsolatedStore(clk Clock) *TargetIsolatedStore {
	if clk == nil {
		clk = RealClock{}
	}
	return &TargetIsolatedStore{
		clock:       clk,
		sealedSlots: make(map[string]int),
	}
}

// SwitchTarget cancels any previous uploader context, seals the old namespace's credentials
// and unsent queue, and activates the new TargetNamespace.
func (s *TargetIsolatedStore) SwitchTarget(parentCtx context.Context, ns TargetNamespace, cred CredentialConfig, queueCapacity int) (context.Context, error) {
	if err := ns.Validate(); err != nil {
		return nil, err
	}
	credKind, err := ValidateCredentialConfig(cred)
	if err != nil {
		return nil, err
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.active != nil {
		s.active.sealed = true
		if s.active.cancel != nil {
			s.active.cancel()
		}
		if s.active.queue != nil {
			s.active.queue.Seal()
		}
		// Scrub active credential fields from memory.
		s.active.cred = CredentialConfig{}
		s.sealedSlots[s.active.nsKey]++
	}

	s.nextEpoch++
	nsKey := ns.Key()
	slotCtx, cancel := context.WithCancel(parentCtx)
	s.active = &targetSlot{
		namespace: ns,
		nsKey:     nsKey,
		cred:      cred,
		credKind:  credKind,
		queue:     NewBoundedTelemetryQueue(queueCapacity, nsKey, s.clock),
		ctx:       slotCtx,
		cancel:    cancel,
		epoch:     s.nextEpoch,
	}
	return slotCtx, nil
}

// EnqueueActive enqueues telemetry strictly into the active unsealed target's queue.
func (s *TargetIsolatedStore) EnqueueActive(ev TelemetryEvent) (EnqueueResult, error) {
	s.mu.Lock()
	slot := s.active
	s.mu.Unlock()

	if slot == nil {
		return EnqueueResult{}, ErrNoActiveTarget
	}
	if slot.sealed {
		return EnqueueResult{RejectedSealed: true}, ErrTargetSealed
	}
	return slot.queue.Enqueue(ev), nil
}

// NextBatchForActiveTarget returns credentials and pending events ONLY for the currently active
// unsealed target. It never returns credentials or queued telemetry from any prior target.
func (s *TargetIsolatedStore) NextBatchForActiveTarget(max int) (ActiveUploadBatch, error) {
	s.mu.Lock()
	slot := s.active
	if slot == nil {
		s.mu.Unlock()
		return ActiveUploadBatch{}, ErrNoActiveTarget
	}
	if slot.sealed {
		s.mu.Unlock()
		return ActiveUploadBatch{}, ErrTargetSealed
	}
	ns := slot.namespace
	nsKey := slot.nsKey
	cred := slot.cred
	credKind := slot.credKind
	epoch := slot.epoch
	queue := slot.queue
	s.mu.Unlock()

	events := queue.PeekBatch(max)
	return ActiveUploadBatch{
		Namespace:      ns,
		NamespaceKey:   nsKey,
		Credential:     cred,
		CredentialKind: credKind,
		Events:         events,
		Epoch:          epoch,
	}, nil
}

// AckActiveBatch advances the active queue cursor only if epoch still matches.
func (s *TargetIsolatedStore) AckActiveBatch(epoch uint64, ackedThroughSeq uint64) (int, error) {
	s.mu.Lock()
	slot := s.active
	if slot == nil {
		s.mu.Unlock()
		return 0, ErrNoActiveTarget
	}
	if slot.sealed || slot.epoch != epoch {
		s.mu.Unlock()
		return 0, ErrStaleTargetEpoch
	}
	queue := slot.queue
	s.mu.Unlock()

	return queue.AckThrough(ackedThroughSeq), nil
}

// ActiveStats returns queue stats and namespace key for the current target.
func (s *TargetIsolatedStore) ActiveStats() (nsKey string, epoch uint64, stats QueueStats, sealedCount int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.sealedSlots {
		sealedCount += c
	}
	if s.active == nil {
		return "", 0, QueueStats{}, sealedCount
	}
	return s.active.nsKey, s.active.epoch, s.active.queue.Stats(), sealedCount
}

// FailureKind categorizes upload errors for AT13 public-backup fallback decisions.
type FailureKind string

const (
	FailureNetworkUnreachable FailureKind = "network_unreachable"
	FailureAuthRejected       FailureKind = "auth_rejected_401_403"
	FailureConflict           FailureKind = "conflict_409"
	FailureTLSVerification    FailureKind = "tls_verification_failed"
	FailureRateLimitOr5xx     FailureKind = "rate_limit_or_5xx"
)

// FallbackPolicy defines dual-authorization and retry policy for public backup telemetry (AT13).
type FallbackPolicy struct {
	ServerAuthorizedPublicBackup bool
	AgentConfiguredPublicBackup  bool
	PublicBackupURL              string
	MinTailnetRetries            int
}

// FallbackDecision reports the channel and queueing action for a failed upload attempt.
type FallbackDecision struct {
	UsePublicBackup    bool
	Channel            TransportChannel
	KeepLocalQueued    bool
	StopRetriesForAuth bool
	Reason             string
}

// FallbackController enforces AT13 rules:
// - 401/403, 409, and TLS errors NEVER trigger public backup fallback.
// - Unauthorized fallback stays strictly local-queued.
// - Tailnet recovery immediately prefers ChannelVerifiedTailnet again.
type FallbackController struct {
	mu                     sync.Mutex
	policy                 FallbackPolicy
	consecutiveUnreachable int
	activeChannel          TransportChannel
}

// NewFallbackController initializes a FallbackController defaulting to ChannelVerifiedTailnet.
func NewFallbackController(policy FallbackPolicy) *FallbackController {
	if policy.MinTailnetRetries <= 0 {
		policy.MinTailnetRetries = 3
	}
	return &FallbackController{
		policy:        policy,
		activeChannel: ChannelVerifiedTailnet,
	}
}

// ActiveChannel returns the currently selected upload channel.
func (f *FallbackController) ActiveChannel() TransportChannel {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activeChannel
}

// RecordTailnetFailure decides whether to queue locally, stop for auth failure, or switch to public backup.
func (f *FallbackController) RecordTailnetFailure(kind FailureKind) FallbackDecision {
	f.mu.Lock()
	defer f.mu.Unlock()

	switch kind {
	case FailureAuthRejected:
		f.consecutiveUnreachable = 0
		f.activeChannel = ChannelVerifiedTailnet
		return FallbackDecision{
			UsePublicBackup:    false,
			Channel:            ChannelVerifiedTailnet,
			KeepLocalQueued:    true,
			StopRetriesForAuth: true,
			Reason:             "auth_rejected_401_403_no_fallback",
		}
	case FailureTLSVerification:
		f.consecutiveUnreachable = 0
		f.activeChannel = ChannelVerifiedTailnet
		return FallbackDecision{
			UsePublicBackup: false,
			Channel:         ChannelVerifiedTailnet,
			KeepLocalQueued: true,
			Reason:          "tls_verification_failed_no_fallback",
		}
	case FailureConflict:
		f.consecutiveUnreachable = 0
		f.activeChannel = ChannelVerifiedTailnet
		return FallbackDecision{
			UsePublicBackup: false,
			Channel:         ChannelVerifiedTailnet,
			KeepLocalQueued: true,
			Reason:          "idempotency_conflict_409_no_fallback",
		}
	case FailureRateLimitOr5xx:
		return FallbackDecision{
			UsePublicBackup: false,
			Channel:         f.activeChannel,
			KeepLocalQueued: true,
			Reason:          "server_backoff_local_queued",
		}
	case FailureNetworkUnreachable:
		f.consecutiveUnreachable++
		if !f.policy.ServerAuthorizedPublicBackup || !f.policy.AgentConfiguredPublicBackup || strings.TrimSpace(f.policy.PublicBackupURL) == "" {
			f.activeChannel = ChannelVerifiedTailnet
			return FallbackDecision{
				UsePublicBackup: false,
				Channel:         ChannelVerifiedTailnet,
				KeepLocalQueued: true,
				Reason:          "public_backup_not_authorized_local_queued",
			}
		}
		u, err := url.Parse(strings.TrimSpace(f.policy.PublicBackupURL))
		if err != nil || u.Scheme != "https" || u.Hostname() == "" {
			f.activeChannel = ChannelVerifiedTailnet
			return FallbackDecision{
				UsePublicBackup: false,
				Channel:         ChannelVerifiedTailnet,
				KeepLocalQueued: true,
				Reason:          "invalid_or_non_https_backup_url",
			}
		}
		if f.consecutiveUnreachable < f.policy.MinTailnetRetries {
			return FallbackDecision{
				UsePublicBackup: false,
				Channel:         ChannelVerifiedTailnet,
				KeepLocalQueued: true,
				Reason:          "retrying_tailnet_before_fallback",
			}
		}
		f.activeChannel = ChannelAuthorizedPublicBackup
		return FallbackDecision{
			UsePublicBackup: true,
			Channel:         ChannelAuthorizedPublicBackup,
			KeepLocalQueued: true,
			Reason:          "tailnet_unreachable_authorized_https_fallback",
		}
	default:
		return FallbackDecision{
			UsePublicBackup: false,
			Channel:         ChannelVerifiedTailnet,
			KeepLocalQueued: true,
			Reason:          "unknown_failure_local_queued",
		}
	}
}

// RecordTailnetRecovered switches upload routing back to the verified Tailnet channel.
func (f *FallbackController) RecordTailnetRecovered() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.consecutiveUnreachable = 0
	f.activeChannel = ChannelVerifiedTailnet
}

var (
	rePEMPrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reTSKey         = regexp.MustCompile(`tskey-[A-Za-z0-9_-]+`)
	reBearerToken   = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	reObsToken      = regexp.MustCompile(`\bobs_(?:tok|boot|agent|mgr)_[A-Za-z0-9._~+/=-]+`)
	reURLUserinfo   = regexp.MustCompile(`(https?://)([^/\s:@]+):([^/\s@]+)@`)
	reURLQueryCred  = regexp.MustCompile(`(?i)([?&](?:bootstrap_token|agent_token|access_token|auth_key|api_key|token|auth|secret|password|key)=)([^&#\s"']+)`)
	reJSONSecretKV  = regexp.MustCompile(`(?i)("(?:bootstrap_token|agent_token|access_token|auth_key|preauth_key|private_key|api_key|client_secret|password|secret|token)"\s*:\s*)"([^"\\]*(?:\\.[^"\\]*)*)"`)
	reTextSecretKV  = regexp.MustCompile(`(?i)\b(bootstrap_token|agent_token|access_token|auth_key|preauth_key|private_key|api_key|client_secret|password|secret|token)(\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\s,"'}\];&#]+)`)
)

// RedactSecrets strips Tailscale keys, Bearer/Agent tokens, PEM private keys, and URL credentials
// from logs, telemetry strings, and diagnostic exports (T40, AT24).
func RedactSecrets(input string) string {
	out := rePEMPrivateKey.ReplaceAllString(input, "[REDACTED_PRIVATE_KEY]")
	out = reTSKey.ReplaceAllString(out, "[REDACTED_TSKEY]")
	out = reObsToken.ReplaceAllString(out, "[REDACTED_TOKEN]")
	out = reBearerToken.ReplaceAllString(out, "Bearer [REDACTED_TOKEN]")
	out = reURLUserinfo.ReplaceAllString(out, "${1}[REDACTED_USERINFO]@")
	out = reURLQueryCred.ReplaceAllString(out, "${1}[REDACTED]")
	out = reJSONSecretKV.ReplaceAllString(out, `${1}"[REDACTED]"`)
	out = reTextSecretKV.ReplaceAllString(out, "${1}${2}[REDACTED]")
	return out
}
