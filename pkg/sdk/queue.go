package sdk

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	defaultFlushInterval = 2 * time.Second
	maxSpoolScanLineSize = 1 << 20 // 1 MiB safety bound per JSONL line
)

var (
	// ErrQueueSealed indicates an operation attempted after Seal() or Close().
	ErrQueueSealed = errors.New("bounded queue is sealed")
	// ErrInvalidQueueConfig indicates malformed capacity or namespace settings.
	ErrInvalidQueueConfig = errors.New("invalid queue configuration")
)

// GapRecord logs intentionally dropped or rejected events for transparent gap accounting (PRD T11, T67).
type GapRecord struct {
	RecordedAt   time.Time          `json:"recorded_at"`
	DroppedSeq   uint64             `json:"dropped_seq"`
	EventType    protocol.EventType `json:"event_type"`
	Severity     protocol.Severity  `json:"severity"`
	Reason       string             `json:"reason"`
	NamespaceKey string             `json:"namespace_key"`
}

// QueueConfig tunes memory bounds, priority eviction, and optional namespace-isolated disk spooling.
type QueueConfig struct {
	NamespaceKey    string
	MemoryCapacity  int
	DiskSpoolPath   string
	MaxDiskBytes    int64
	MaxRetentionAge time.Duration
	MaxGaps         int
	FlushInterval   time.Duration
	EnableBgFlush   bool
	Clock           protocol.Clock
}

func (c QueueConfig) withDefaults() (QueueConfig, error) {
	if strings.TrimSpace(c.NamespaceKey) == "" {
		return QueueConfig{}, fmt.Errorf("%w: namespace_key is required", ErrInvalidQueueConfig)
	}
	if c.MemoryCapacity <= 0 {
		c.MemoryCapacity = protocol.DefaultMemoryQueueEvents
	}
	if c.MemoryCapacity > protocol.MaxMemoryQueueEvents {
		c.MemoryCapacity = protocol.MaxMemoryQueueEvents
	}
	if c.MaxDiskBytes <= 0 {
		c.MaxDiskBytes = protocol.DefaultDiskSpoolBytes
	}
	if c.MaxDiskBytes > protocol.DefaultDiskSpoolBytes {
		return QueueConfig{}, fmt.Errorf("%w: max_disk_bytes %d exceeds hard cap %d", ErrInvalidQueueConfig, c.MaxDiskBytes, protocol.DefaultDiskSpoolBytes)
	}
	if c.MaxRetentionAge <= 0 {
		c.MaxRetentionAge = protocol.DefaultDiskSpoolRetention
	}
	if c.MaxRetentionAge > protocol.DefaultDiskSpoolRetention {
		return QueueConfig{}, fmt.Errorf("%w: max_retention_age %s exceeds hard cap %s", ErrInvalidQueueConfig, c.MaxRetentionAge, protocol.DefaultDiskSpoolRetention)
	}
	if c.MaxGaps <= 0 {
		c.MaxGaps = 256
	}
	if c.FlushInterval <= 0 {
		c.FlushInterval = defaultFlushInterval
	}
	if c.Clock == nil {
		c.Clock = protocol.RealClock{}
	}
	if strings.TrimSpace(c.DiskSpoolPath) != "" {
		c.DiskSpoolPath = filepath.Clean(c.DiskSpoolPath)
	} else {
		c.DiskSpoolPath = ""
	}
	return c, nil
}

// EnqueueResult reports the synchronous non-blocking outcome of Enqueue.
type EnqueueResult struct {
	Accepted     bool
	Rejected     bool
	Evicted      bool
	AssignedSeq  uint64
	EvictedSeq   uint64
	Reason       string
	DepthAfter   int
	TotalDropped uint64
}

// QueueStats summarizes queue occupancy and drop accounting.
type QueueStats struct {
	NamespaceKey   string
	Depth          int
	Capacity       int
	Sealed         bool
	TotalEnqueued  uint64
	TotalAcked     uint64
	TotalDropped   uint64
	DiskFlushCount uint64
	LastSpoolBytes int64
	CacheStatus    protocol.OfflineCacheStatus
	// LastFlushError is the redacted error from the most recent background
	// spool flush, or empty when the last flush succeeded.
	LastFlushError string
}

// SpoolLoadResult reports valid vs rejected entries recovered from disk spool.
type SpoolLoadResult struct {
	Loaded                   int
	CorruptedSkipped         int
	ForeignNamespaceRejected int
	ExpiredSkipped           int
	DroppedOnMemoryCap       int
}

type queuedEntry struct {
	seq        uint64
	enqueuedAt time.Time
	event      protocol.Event
}

type spoolLine struct {
	NamespaceKey string         `json:"namespace_key"`
	Seq          uint64         `json:"seq"`
	EnqueuedAt   time.Time      `json:"enqueued_at"`
	Event        protocol.Event `json:"event"`
}

// BoundedQueue implements a thread-safe in-memory priority-evicting queue backed by
// an optional namespace-bound disk spool.
//
// Critical lock invariant (PRD D04, T26; AGENTS.md §4.1):
// `mu` is NEVER held while performing any filesystem I/O. All disk reads and atomic
// rewrites synchronize via `spoolMu` AFTER unlocking `mu`.
type BoundedQueue struct {
	cfg   QueueConfig
	clock protocol.Clock

	mu            sync.Mutex
	sealed        bool
	events        []queuedEntry
	gaps          []GapRecord
	pendingDrops  uint64
	nextSeq       uint64
	totalEnqueued uint64
	totalAcked    uint64
	totalDropped  uint64
	diskFlushes   uint64
	lastSpoolSize int64
	lastFlushErr  string

	spoolMu     sync.Mutex
	spoolPurged bool // guarded by spoolMu
	notifyCh    chan struct{}
	stopCh      chan struct{}
	stopOnce    sync.Once
	doneCh      chan struct{}
	hasBg       bool
}

// NewBoundedQueue allocates a BoundedQueue and optionally starts its background spooler.
func NewBoundedQueue(cfg QueueConfig) (*BoundedQueue, error) {
	norm, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	q := &BoundedQueue{
		cfg:      norm,
		clock:    norm.Clock,
		nextSeq:  1,
		notifyCh: make(chan struct{}, 1),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	if norm.EnableBgFlush && norm.DiskSpoolPath != "" {
		q.hasBg = true
		go q.bgFlushLoop()
	} else {
		close(q.doneCh)
	}
	return q, nil
}

// Enqueue appends ev using purely in-memory operations with zero disk/network I/O.
// When memory reaches MemoryCapacity, lower-severity entries are dropped first.
func (q *BoundedQueue) Enqueue(ev protocol.Event) EnqueueResult {
	// Sanitize before taking q.mu to keep critical section minimal.
	ev.Sanitize()
	now := q.clock.Now()

	q.mu.Lock()
	if q.sealed {
		depth := len(q.events)
		dropped := q.totalDropped
		q.mu.Unlock()
		return EnqueueResult{
			Rejected:     true,
			Reason:       "queue_sealed",
			DepthAfter:   depth,
			TotalDropped: dropped,
		}
	}

	// Sequence numbers are strictly increasing within the queue namespace. A
	// zero, duplicate or regressing caller-supplied sequence is reassigned so it
	// can never collide with queued or synthetic drop-summary events.
	seq := ev.Sequence
	if seq < q.nextSeq {
		seq = q.nextSeq
	}
	ev.Sequence = seq
	q.nextSeq = seq + 1

	var evicted bool
	var evictedSeq uint64
	if len(q.events) >= q.cfg.MemoryCapacity {
		minIdx := q.findLowestPriorityIndexLocked()
		incomingPrio := ev.Severity.Priority()
		lowestPrio := q.events[minIdx].event.Severity.Priority()
		if incomingPrio < lowestPrio {
			q.totalDropped++
			q.pendingDrops++
			q.recordGapLocked(now, seq, ev.Event, ev.Severity, "backpressure_low_priority")
			depth := len(q.events)
			dropped := q.totalDropped
			q.mu.Unlock()
			return EnqueueResult{
				Rejected:     true,
				AssignedSeq:  seq,
				Reason:       "backpressure_low_priority",
				DepthAfter:   depth,
				TotalDropped: dropped,
			}
		}

		victim := q.events[minIdx]
		evicted = true
		evictedSeq = victim.seq
		copy(q.events[minIdx:], q.events[minIdx+1:])
		q.events = q.events[:len(q.events)-1]
		q.totalDropped++
		q.pendingDrops++
		q.recordGapLocked(now, victim.seq, victim.event.Event, victim.event.Severity, "memory_capacity_priority_eviction")
	}

	q.events = append(q.events, queuedEntry{
		seq:        seq,
		enqueuedAt: now,
		event:      ev,
	})
	q.totalEnqueued++

	res := EnqueueResult{
		Accepted:     true,
		Evicted:      evicted,
		AssignedSeq:  seq,
		EvictedSeq:   evictedSeq,
		DepthAfter:   len(q.events),
		TotalDropped: q.totalDropped,
	}
	q.mu.Unlock()

	if q.cfg.DiskSpoolPath != "" {
		select {
		case q.notifyCh <- struct{}{}:
		default:
		}
	}
	return res
}

func (q *BoundedQueue) findLowestPriorityIndexLocked() int {
	bestIdx := 0
	bestPrio := q.events[0].event.Severity.Priority()
	for i := 1; i < len(q.events); i++ {
		p := q.events[i].event.Severity.Priority()
		if p < bestPrio {
			bestPrio = p
			bestIdx = i
		}
	}
	return bestIdx
}

func (q *BoundedQueue) recordGapLocked(now time.Time, seq uint64, evType protocol.EventType, sev protocol.Severity, reason string) {
	if len(q.gaps) >= q.cfg.MaxGaps {
		copy(q.gaps, q.gaps[1:])
		q.gaps = q.gaps[:len(q.gaps)-1]
	}
	q.gaps = append(q.gaps, GapRecord{
		RecordedAt:   now,
		DroppedSeq:   seq,
		EventType:    evType,
		Severity:     sev,
		Reason:       reason,
		NamespaceKey: q.cfg.NamespaceKey,
	})
}

// PeekBatch returns up to max queued events in FIFO order without removing them.
// Sequence cursor advances strictly upon AckThrough (PROTOCOL.md §6.2).
func (q *BoundedQueue) PeekBatch(max int) []protocol.Event {
	if max <= 0 {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.sealed || len(q.events) == 0 {
		return nil
	}
	limit := max
	if limit > len(q.events) {
		limit = len(q.events)
	}
	out := make([]protocol.Event, limit)
	for i := 0; i < limit; i++ {
		out[i] = q.events[i].event
	}
	return out
}

// AckThrough removes all queued events with sequence <= ackedThroughSeq.
func (q *BoundedQueue) AckThrough(ackedThroughSeq uint64) int {
	if ackedThroughSeq == 0 {
		return 0
	}
	q.mu.Lock()
	if q.sealed || len(q.events) == 0 {
		q.mu.Unlock()
		return 0
	}
	kept := q.events[:0]
	acked := 0
	for _, entry := range q.events {
		if entry.seq <= ackedThroughSeq {
			acked++
		} else {
			kept = append(kept, entry)
		}
	}
	q.events = kept
	q.totalAcked += uint64(acked)
	q.mu.Unlock()

	if acked > 0 && q.cfg.DiskSpoolPath != "" {
		select {
		case q.notifyCh <- struct{}{}:
		default:
		}
	}
	return acked
}

// DrainPendingDropEvents returns synthetic EventTelemetryDropped summaries if drops occurred,
// resetting the pending drop counter without re-acquiring file locks.
func (q *BoundedQueue) DrainPendingDropEvents(sourceNodeID, tailnetID, instanceID, sessionID string) []protocol.Event {
	now := q.clock.Now()
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.pendingDrops == 0 || q.sealed {
		return nil
	}
	count := q.pendingDrops
	q.pendingDrops = 0
	seq := q.nextSeq
	q.nextSeq++
	ev := protocol.Event{
		SchemaVersion: protocol.CurrentSchemaVersion,
		TailnetID:     tailnetID,
		AgentID:       sourceNodeID,
		InstanceID:    instanceID,
		SessionID:     sessionID,
		Sequence:      seq,
		ObservedAt:    now,
		SourceNodeID:  sourceNodeID,
		Event:         protocol.EventTelemetryDropped,
		Severity:      protocol.SeverityWarn,
		Source:        protocol.SourceObserved,
		Confidence:    protocol.ConfidenceHigh,
		Message:       fmt.Sprintf("dropped %d telemetry events due to bounded buffer limits", count),
	}
	return []protocol.Event{ev}
}

// Gaps returns a copy of recorded drop gap records.
func (q *BoundedQueue) Gaps() []GapRecord {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]GapRecord, len(q.gaps))
	copy(out, q.gaps)
	return out
}

// Stats returns an immutable snapshot of current queue telemetry.
func (q *BoundedQueue) Stats() QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	status := protocol.OfflineCacheEmpty
	if q.totalDropped > 0 {
		status = protocol.OfflineCacheDegradedDropped
	} else if len(q.events) > 0 || q.lastSpoolSize > 0 {
		status = protocol.OfflineCacheBuffering
	}
	if q.cfg.DiskSpoolPath == "" && q.cfg.MemoryCapacity <= 0 {
		status = protocol.OfflineCacheUnsupported
	}
	return QueueStats{
		NamespaceKey:   q.cfg.NamespaceKey,
		Depth:          len(q.events),
		Capacity:       q.cfg.MemoryCapacity,
		Sealed:         q.sealed,
		TotalEnqueued:  q.totalEnqueued,
		TotalAcked:     q.totalAcked,
		TotalDropped:   q.totalDropped,
		DiskFlushCount: q.diskFlushes,
		LastSpoolBytes: q.lastSpoolSize,
		CacheStatus:    status,
		LastFlushError: q.lastFlushErr,
	}
}

// Seal freezes the queue permanently, drops pending memory items, and prevents any
// further enqueue or batch reads (PRD T73 target switch isolation).
func (q *BoundedQueue) Seal() {
	q.mu.Lock()
	if !q.sealed {
		q.sealed = true
		q.events = nil
		q.gaps = nil
		q.pendingDrops = 0
	}
	q.mu.Unlock()
	q.stopBackground()
}

// PurgeDiskSpool securely removes the on-disk spool file outside q.mu (used on target
// switch). After a purge this queue never writes its spool again.
func (q *BoundedQueue) PurgeDiskSpool() error {
	if q.cfg.DiskSpoolPath == "" {
		return nil
	}
	q.spoolMu.Lock()
	defer q.spoolMu.Unlock()
	q.spoolPurged = true
	err := os.Remove(q.cfg.DiskSpoolPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove spool file: %w", err)
	}
	q.mu.Lock()
	q.lastSpoolSize = 0
	q.mu.Unlock()
	return nil
}

// FlushToDisk snapshots un-acked in-memory events, prunes retention-expired records,
// bounds total encoded bytes to MaxDiskBytes, and atomically writes the JSONL spool
// strictly AFTER unlocking q.mu (zero I/O under queue lock). An empty queue still
// rewrites the spool so that acknowledged events are never replayed after restart.
func (q *BoundedQueue) FlushToDisk() error {
	return q.flushDisk(false)
}

// flushDisk implements FlushToDisk. allowSealed is only set by Close, which seals
// the queue first (rejecting new Enqueue) and then persists the final snapshot.
func (q *BoundedQueue) flushDisk(allowSealed bool) error {
	if q.cfg.DiskSpoolPath == "" {
		return nil
	}
	now := q.clock.Now()

	q.mu.Lock()
	if q.sealed && !allowSealed {
		q.mu.Unlock()
		return ErrQueueSealed
	}
	// Prune expired events before serialization.
	kept := make([]queuedEntry, 0, len(q.events))
	for _, entry := range q.events {
		if now.Sub(entry.enqueuedAt) > q.cfg.MaxRetentionAge {
			q.totalDropped++
			q.pendingDrops++
			q.recordGapLocked(now, entry.seq, entry.event.Event, entry.event.Severity, "disk_spool_retention_expired")
			continue
		}
		kept = append(kept, entry)
	}
	q.events = kept

	snapshot := make([]queuedEntry, len(q.events))
	copy(snapshot, q.events)
	nsKey := q.cfg.NamespaceKey
	maxDiskBytes := q.cfg.MaxDiskBytes
	q.mu.Unlock()

	// Encode lines outside q.mu. Retain newest items if byte budget exceeded.
	encodedLines := make([][]byte, 0, len(snapshot))
	for _, entry := range snapshot {
		lineBytes, err := json.Marshal(spoolLine{
			NamespaceKey: nsKey,
			Seq:          entry.seq,
			EnqueuedAt:   entry.enqueuedAt,
			Event:        entry.event,
		})
		if err != nil {
			return fmt.Errorf("marshal spool line: %w", err)
		}
		lineBytes = append(lineBytes, '\n')
		encodedLines = append(encodedLines, lineBytes)
	}

	// Enforce MaxDiskBytes by evicting oldest entries if total exceeds cap.
	var totalBytes int64
	for _, l := range encodedLines {
		totalBytes += int64(len(l))
	}
	startIdx := 0
	for startIdx < len(encodedLines) && totalBytes > maxDiskBytes {
		totalBytes -= int64(len(encodedLines[startIdx]))
		startIdx++
	}
	if startIdx > 0 {
		q.mu.Lock()
		for i := 0; i < startIdx && i < len(snapshot); i++ {
			q.totalDropped++
			q.pendingDrops++
			q.recordGapLocked(now, snapshot[i].seq, snapshot[i].event.Event, snapshot[i].event.Severity, "disk_spool_bytes_cap_exceeded")
		}
		q.mu.Unlock()
	}
	encodedLines = encodedLines[startIdx:]

	q.spoolMu.Lock()
	defer q.spoolMu.Unlock()
	if q.spoolPurged {
		// Target switch already purged this namespace; never resurrect it (PRD T73).
		return nil
	}

	written, err := writeSpoolAtomically(q.cfg.DiskSpoolPath, encodedLines)
	if err != nil {
		return err
	}

	q.mu.Lock()
	q.diskFlushes++
	q.lastSpoolSize = written
	q.mu.Unlock()
	return nil
}

// writeSpoolAtomically writes lines to an owner-only temp file and renames it over path.
// Callers must hold spoolMu and must NOT hold the queue mu.
func writeSpoolAtomically(path string, lines [][]byte) (written int64, err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, fmt.Errorf("create spool dir: %w", err)
	}
	tmp, err := createSpoolTemp(dir)
	if err != nil {
		return 0, fmt.Errorf("create spool temp file: %w", err)
	}
	tmpName := tmp.Name()
	closed := false
	renamed := false
	defer func() {
		if !closed {
			if cErr := tmp.Close(); cErr != nil {
				err = errors.Join(err, fmt.Errorf("close spool temp file: %w", cErr))
			}
		}
		if !renamed {
			if rErr := os.Remove(tmpName); rErr != nil && !errors.Is(rErr, os.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("remove spool temp file: %w", rErr))
			}
		}
	}()

	if err := protectSpoolTemp(tmp); err != nil {
		return 0, fmt.Errorf("protect spool temp file: %w", err)
	}
	for _, line := range lines {
		n, wErr := tmp.Write(line)
		written += int64(n)
		if wErr != nil {
			return written, fmt.Errorf("write spool temp file: %w", wErr)
		}
	}
	if err := tmp.Sync(); err != nil {
		return written, fmt.Errorf("sync spool temp file: %w", err)
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return written, fmt.Errorf("close spool temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return written, fmt.Errorf("rename spool file: %w", err)
	}
	renamed = true
	return written, nil
}

// LoadFromDisk recovers persisted events matching this queue's NamespaceKey.
// Corrupted JSON lines, retention-expired items, and foreign-namespace records
// are safely isolated and skipped (PRD T73, AT24).
func (q *BoundedQueue) LoadFromDisk() (SpoolLoadResult, error) {
	if q.cfg.DiskSpoolPath == "" {
		return SpoolLoadResult{}, nil
	}
	now := q.clock.Now()

	q.spoolMu.Lock()
	f, err := os.Open(q.cfg.DiskSpoolPath)
	if errors.Is(err, os.ErrNotExist) {
		q.spoolMu.Unlock()
		return SpoolLoadResult{}, nil
	}
	if err != nil {
		q.spoolMu.Unlock()
		return SpoolLoadResult{}, fmt.Errorf("open spool file: %w", err)
	}

	limited := io.LimitReader(f, q.cfg.MaxDiskBytes*2+1)
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 0, 64*1024), maxSpoolScanLineSize)

	var res SpoolLoadResult
	var recovered []queuedEntry
	for scanner.Scan() {
		rawLine := strings.TrimSpace(scanner.Text())
		if rawLine == "" {
			continue
		}
		var line spoolLine
		if err := json.Unmarshal([]byte(rawLine), &line); err != nil {
			res.CorruptedSkipped++
			continue
		}
		if line.NamespaceKey != q.cfg.NamespaceKey {
			res.ForeignNamespaceRejected++
			continue
		}
		if line.EnqueuedAt.IsZero() || now.Sub(line.EnqueuedAt) > q.cfg.MaxRetentionAge {
			res.ExpiredSkipped++
			continue
		}
		line.Event.Sanitize()
		recovered = append(recovered, queuedEntry{
			seq:        line.Seq,
			enqueuedAt: line.EnqueuedAt,
			event:      line.Event,
		})
	}
	scanErr := scanner.Err()
	closeErr := f.Close()
	q.spoolMu.Unlock()

	if scanErr != nil {
		return res, fmt.Errorf("scan spool file: %w", scanErr)
	}
	if closeErr != nil {
		return res, fmt.Errorf("close spool file: %w", closeErr)
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	if q.sealed {
		return res, ErrQueueSealed
	}
	if res.CorruptedSkipped > 0 {
		q.recordGapLocked(now, 0, protocol.EventTelemetryDropped, protocol.SeverityWarn,
			fmt.Sprintf("corrupted_spool_lines:%d", res.CorruptedSkipped))
	}
	if res.ForeignNamespaceRejected > 0 {
		q.recordGapLocked(now, 0, protocol.EventTelemetryDropped, protocol.SeverityError,
			fmt.Sprintf("foreign_namespace_rejected:%d", res.ForeignNamespaceRejected))
	}

	existing := make(map[uint64]struct{}, len(q.events))
	for _, e := range q.events {
		existing[e.seq] = struct{}{}
	}
	for _, entry := range recovered {
		if _, dup := existing[entry.seq]; dup {
			continue
		}
		if entry.seq >= q.nextSeq {
			q.nextSeq = entry.seq + 1
		}
		if len(q.events) >= q.cfg.MemoryCapacity {
			minIdx := q.findLowestPriorityIndexLocked()
			if entry.event.Severity.Priority() < q.events[minIdx].event.Severity.Priority() {
				res.DroppedOnMemoryCap++
				q.totalDropped++
				q.pendingDrops++
				continue
			}
			victim := q.events[minIdx]
			copy(q.events[minIdx:], q.events[minIdx+1:])
			q.events = q.events[:len(q.events)-1]
			res.DroppedOnMemoryCap++
			q.totalDropped++
			q.pendingDrops++
			q.recordGapLocked(now, victim.seq, victim.event.Event, victim.event.Severity, "spool_load_capacity_eviction")
		}
		q.events = append(q.events, entry)
		existing[entry.seq] = struct{}{}
		res.Loaded++
	}
	return res, nil
}

// Close seals the queue (rejecting further Enqueue), stops and waits for the
// background spooler, then persists the final un-acked snapshot. The spool is
// rewritten even when empty so acknowledged events are never replayed. Close on
// an already sealed queue (e.g. after a target switch) performs no disk I/O.
func (q *BoundedQueue) Close() error {
	q.mu.Lock()
	if q.sealed {
		q.mu.Unlock()
		q.stopBackground()
		return nil
	}
	q.sealed = true
	q.mu.Unlock()

	q.stopBackground()

	var flushErr error
	if q.cfg.DiskSpoolPath != "" {
		flushErr = q.flushDisk(true)
	}

	q.mu.Lock()
	q.events = nil
	q.pendingDrops = 0
	q.mu.Unlock()
	return flushErr
}

// stopBackground signals the background spooler exactly once and waits for it.
// It must be called without holding q.mu.
func (q *BoundedQueue) stopBackground() {
	if !q.hasBg {
		return
	}
	q.stopOnce.Do(func() { close(q.stopCh) })
	<-q.doneCh
}

func (q *BoundedQueue) bgFlushLoop() {
	defer close(q.doneCh)
	ticker := time.NewTicker(q.cfg.FlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-q.stopCh:
			return
		case <-q.notifyCh:
			q.recordFlushResult(q.FlushToDisk())
		case <-ticker.C:
			q.recordFlushResult(q.FlushToDisk())
		}
	}
}

// recordFlushResult keeps the last redacted background flush error visible via
// Stats().LastFlushError instead of silently discarding it.
func (q *BoundedQueue) recordFlushResult(err error) {
	msg := ""
	if err != nil && !errors.Is(err, ErrQueueSealed) {
		msg = protocol.RedactSecrets(err.Error())
	}
	q.mu.Lock()
	q.lastFlushErr = msg
	q.mu.Unlock()
}
