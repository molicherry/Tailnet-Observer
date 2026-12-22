package protocol

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
)

// Clock abstracts time retrieval for deterministic testing (T77, T80).
type Clock interface {
	Now() time.Time
}

// MonotonicClock extends Clock with an intra-process monotonic nanosecond offset.
type MonotonicClock interface {
	Clock
	MonotonicOffsetNS() int64
}

// RealClock delegates to standard library time.Now().
type RealClock struct{}

// Now implements Clock using time.Now().
func (RealClock) Now() time.Time { return time.Now() }

// SessionClock anchors a session start time and provides monotonic offsets
// derived strictly via Go's monotonic runtime clock reading.
type SessionClock struct {
	startedAt time.Time
}

// NewSessionClock initializes a SessionClock anchored at time.Now().
func NewSessionClock() *SessionClock {
	return &SessionClock{startedAt: time.Now()}
}

// Now returns current wall-clock time via time.Now().
func (s *SessionClock) Now() time.Time { return time.Now() }

// MonotonicOffsetNS returns elapsed monotonic nanoseconds since session start.
func (s *SessionClock) MonotonicOffsetNS() int64 {
	if s == nil {
		return 0
	}
	return MonotonicOffsetFrom(s.startedAt, time.Now())
}

// MonotonicOffsetFrom returns non-negative monotonic nanoseconds between start and current.
func MonotonicOffsetFrom(start, current time.Time) int64 {
	d := current.Sub(start)
	if d < 0 {
		return 0
	}
	return d.Nanoseconds()
}

// FakeClock is a thread-safe deterministic Clock and MonotonicClock for unit tests.
type FakeClock struct {
	mu           sync.Mutex
	now          time.Time
	monoOffsetNS int64
}

// NewFakeClock initializes a FakeClock at the given wall-clock instant.
func NewFakeClock(initial time.Time) *FakeClock {
	return &FakeClock{now: initial}
}

// Now implements Clock.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// MonotonicOffsetNS implements MonotonicClock; backward wall-clock Set() calls
// never regress the monotonic counter.
func (c *FakeClock) MonotonicOffsetNS() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.monoOffsetNS
}

// Advance moves the clock forward by d (if positive, also advances monotonic offset).
func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	if d > 0 {
		c.monoOffsetNS += d.Nanoseconds()
	}
}

// Set jumps the wall clock to t while keeping the monotonic counter intact.
func (c *FakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// CausalConfidence represents cross-node causal ordering confidence (PRD T77).
type CausalConfidence string

const (
	ConfidenceHigh    CausalConfidence = "high"
	ConfidenceMedium  CausalConfidence = "medium"
	ConfidenceLow     CausalConfidence = "low"
	ConfidenceUnknown CausalConfidence = "unknown"
)

// TimeQuality summarizes event timestamp quality after T77 evaluation.
type TimeQuality string

const (
	TimeQualityGood        TimeQuality = "good"
	TimeQualityDegraded    TimeQuality = "degraded"
	TimeQualityUnknown     TimeQuality = "unknown"
	TimeQualityQuarantined TimeQuality = "quarantined"
)

// ClockExchangeWire captures the wire-serialized four timestamps (PROTOCOL.md §2).
type ClockExchangeWire struct {
	T1 time.Time `json:"t1"`
	T2 time.Time `json:"t2"`
	T3 time.Time `json:"t3"`
	T4 time.Time `json:"t4"`
}

// Sample converts the wire payload into an ExchangeSample.
func (w ClockExchangeWire) Sample() ExchangeSample {
	return ExchangeSample{T1: w.T1, T2: w.T2, T3: w.T3, T4: w.T4}
}

// ExchangeSample captures a four-timestamp two-way clock exchange (PROTOCOL.md §2).
type ExchangeSample struct {
	T1 time.Time // client send time
	T2 time.Time // server receive time
	T3 time.Time // server send time
	T4 time.Time // client receive time
}

// SampleMeasurement holds the result of evaluating a single ExchangeSample.
type SampleMeasurement struct {
	Sample        ExchangeSample
	ClockOffsetMs float64
	RTTMs         float64
	Valid         bool
	RejectReason  string
}

var (
	ErrInvalidExchangeSample = errors.New("invalid two-way clock exchange sample")
	ErrInvalidMonotonicRange = errors.New("invalid monotonic offset range")
)

func subMs(a, b time.Time) float64 {
	secDiff := a.Unix() - b.Unix()
	nsecDiff := int64(a.Nanosecond()) - int64(b.Nanosecond())
	return float64(secDiff)*1000.0 + float64(nsecDiff)/1e6
}

func addMs(t time.Time, offsetMs float64) time.Time {
	secFloat, fracMs := math.Modf(offsetMs / 1000.0)
	sec := int64(secFloat)
	nsec := int64(math.Round(fracMs * 1e9))
	return time.Unix(t.Unix()+sec, int64(t.Nanosecond())+nsec).In(t.Location())
}

// ComputeExchange validates and computes NTP-style offset and RTT from (t1, t2, t3, t4).
func ComputeExchange(s ExchangeSample, maxValidRTT time.Duration) SampleMeasurement {
	if s.T1.IsZero() || s.T2.IsZero() || s.T3.IsZero() || s.T4.IsZero() {
		return SampleMeasurement{Sample: s, Valid: false, RejectReason: "missing_timestamp"}
	}
	if s.T3.Before(s.T2) {
		return SampleMeasurement{Sample: s, Valid: false, RejectReason: "t3_before_t2"}
	}
	if s.T4.Before(s.T1) {
		return SampleMeasurement{Sample: s, Valid: false, RejectReason: "t4_before_t1"}
	}

	t2MinusT1 := subMs(s.T2, s.T1)
	t3MinusT4 := subMs(s.T3, s.T4)
	t4MinusT1 := subMs(s.T4, s.T1)
	t3MinusT2 := subMs(s.T3, s.T2)

	rttMs := t4MinusT1 - t3MinusT2
	if rttMs < 0 {
		return SampleMeasurement{Sample: s, RTTMs: rttMs, Valid: false, RejectReason: "negative_rtt"}
	}
	if maxValidRTT > 0 {
		maxMs := float64(maxValidRTT.Nanoseconds()) / 1e6
		if rttMs > maxMs {
			return SampleMeasurement{Sample: s, RTTMs: rttMs, Valid: false, RejectReason: "rtt_exceeds_max"}
		}
	}

	offsetMs := (t2MinusT1 + t3MinusT4) / 2.0
	return SampleMeasurement{
		Sample:        s,
		ClockOffsetMs: offsetMs,
		RTTMs:         rttMs,
		Valid:         true,
	}
}

// ClockConfig tunes ClockEstimator thresholds and quarantine bounds.
type ClockConfig struct {
	MaxSamples                  int
	MaxValidRTT                 time.Duration
	DriftPPM                    float64
	OffsetWarningThreshold      time.Duration
	UncertaintyWarningThreshold time.Duration
	FutureQuarantineThreshold   time.Duration
	PastQuarantineThreshold     time.Duration
	MinValidEpoch               time.Time
	MaxQuarantineSize           int
	MaxPrimaryViewSize          int
	StepResetThreshold          time.Duration
}

// DefaultClockConfig returns conservative T77 defaults aligned with PROTOCOL.md §2.
func DefaultClockConfig() ClockConfig {
	return ClockConfig{
		MaxSamples:                  8,
		MaxValidRTT:                 60 * time.Second,
		DriftPPM:                    100.0,
		OffsetWarningThreshold:      30 * time.Second,
		UncertaintyWarningThreshold: 5 * time.Second,
		FutureQuarantineThreshold:   5 * time.Minute,
		PastQuarantineThreshold:     365 * 24 * time.Hour,
		MinValidEpoch:               time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxQuarantineSize:           256,
		MaxPrimaryViewSize:          1024,
		StepResetThreshold:          2 * time.Second,
	}
}

func (c *ClockConfig) withDefaults() ClockConfig {
	def := DefaultClockConfig()
	out := *c
	if out.MaxSamples <= 0 {
		out.MaxSamples = def.MaxSamples
	}
	if out.MaxValidRTT <= 0 {
		out.MaxValidRTT = def.MaxValidRTT
	}
	if out.DriftPPM <= 0 {
		out.DriftPPM = def.DriftPPM
	}
	if out.OffsetWarningThreshold <= 0 {
		out.OffsetWarningThreshold = def.OffsetWarningThreshold
	}
	if out.UncertaintyWarningThreshold <= 0 {
		out.UncertaintyWarningThreshold = def.UncertaintyWarningThreshold
	}
	if out.FutureQuarantineThreshold <= 0 {
		out.FutureQuarantineThreshold = def.FutureQuarantineThreshold
	}
	if out.PastQuarantineThreshold <= 0 {
		out.PastQuarantineThreshold = def.PastQuarantineThreshold
	}
	if out.MinValidEpoch.IsZero() {
		out.MinValidEpoch = def.MinValidEpoch
	}
	if out.MaxQuarantineSize <= 0 {
		out.MaxQuarantineSize = def.MaxQuarantineSize
	}
	if out.MaxPrimaryViewSize <= 0 {
		out.MaxPrimaryViewSize = def.MaxPrimaryViewSize
	}
	if out.StepResetThreshold <= 0 {
		out.StepResetThreshold = def.StepResetThreshold
	}
	return out
}

// ClockEstimate represents the current estimated server-minus-client clock offset.
type ClockEstimate struct {
	HasEstimate        bool
	ClockOffsetMs      float64
	RTTMs              float64
	ClockUncertaintyMs float64
	SampleAgeMs        float64
	TimeQualityWarning bool
	Quality            TimeQuality
}

// EventTimeEvaluation captures T77 timestamp evaluation without mutating observedAt.
type EventTimeEvaluation struct {
	ObservedAt                time.Time
	ReceivedAt                time.Time
	CorrectedAt               *time.Time
	MonotonicOffsetNS         int64
	DeliveryDelayMs           float64
	ClockOffsetKnown          bool
	ClockOffsetMs             float64
	ClockUncertaintyMs        float64
	TimeQualityWarning        bool
	Quality                   TimeQuality
	CrossNodeCausalConfidence CausalConfidence
	Quarantined               bool
	QuarantineReason          string
}

// ClockEstimator tracks recent valid two-way samples and evaluates event timestamps.
type ClockEstimator struct {
	mu                     sync.Mutex
	clock                  Clock
	cfg                    ClockConfig
	samples                []SampleMeasurement
	invalidSampleCount     uint64
	quarantine             []EventTimeEvaluation
	quarantineDroppedCount uint64
	primaryView            []EventTimeEvaluation
}

// NewClockEstimator builds a ClockEstimator using the provided Clock and ClockConfig.
func NewClockEstimator(clk Clock, cfg ClockConfig) *ClockEstimator {
	if clk == nil {
		clk = RealClock{}
	}
	return &ClockEstimator{
		clock: clk,
		cfg:   cfg.withDefaults(),
	}
}

// RecordExchange validates and records a four-timestamp two-way sample.
func (e *ClockEstimator) RecordExchange(s ExchangeSample) (SampleMeasurement, error) {
	m := ComputeExchange(s, e.cfg.MaxValidRTT)

	e.mu.Lock()
	defer e.mu.Unlock()

	if !m.Valid {
		e.invalidSampleCount++
		return m, fmt.Errorf("%w: %s", ErrInvalidExchangeSample, m.RejectReason)
	}

	if len(e.samples) > 0 {
		last := e.samples[len(e.samples)-1]
		stepThreshMs := float64(e.cfg.StepResetThreshold.Milliseconds())
		if s.T4.Before(last.Sample.T4) || math.Abs(m.ClockOffsetMs-last.ClockOffsetMs) > stepThreshMs+(m.RTTMs+last.RTTMs)/2.0 {
			e.samples = nil
		}
	}

	e.samples = append(e.samples, m)
	if len(e.samples) > e.cfg.MaxSamples {
		copy(e.samples, e.samples[len(e.samples)-e.cfg.MaxSamples:])
		e.samples = e.samples[:e.cfg.MaxSamples]
	}
	return m, nil
}

// Reset discards all recorded samples and invalid-sample counters. It must be
// called when the upload target changes so a new server never inherits clock
// estimates measured against a previous server (PRD T73, T77).
func (e *ClockEstimator) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.samples = nil
	e.invalidSampleCount = 0
}

// Estimate returns the lowest-uncertainty valid clock estimate at the current clock time.
func (e *ClockEstimator) Estimate() ClockEstimate {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.estimateLocked(e.clock.Now())
}

func (e *ClockEstimator) estimateLocked(now time.Time) ClockEstimate {
	if len(e.samples) == 0 {
		return ClockEstimate{
			HasEstimate:        false,
			TimeQualityWarning: true,
			Quality:            TimeQualityUnknown,
		}
	}

	found := false
	var best SampleMeasurement
	var bestUncertaintyMs float64
	var bestAgeMs float64

	for _, s := range e.samples {
		ageMs := subMs(now, s.Sample.T4)
		if ageMs < 0 {
			continue
		}
		uncertMs := s.RTTMs/2.0 + ageMs*(e.cfg.DriftPPM/1e6)
		if !found || uncertMs < bestUncertaintyMs {
			found = true
			best = s
			bestUncertaintyMs = uncertMs
			bestAgeMs = ageMs
		}
	}

	if !found {
		return ClockEstimate{
			HasEstimate:        false,
			TimeQualityWarning: true,
			Quality:            TimeQualityUnknown,
		}
	}

	offsetThreshMs := float64(e.cfg.OffsetWarningThreshold.Milliseconds())
	uncertThreshMs := float64(e.cfg.UncertaintyWarningThreshold.Milliseconds())
	warn := math.Abs(best.ClockOffsetMs) > offsetThreshMs || bestUncertaintyMs > uncertThreshMs
	quality := TimeQualityGood
	if warn {
		quality = TimeQualityDegraded
	}

	return ClockEstimate{
		HasEstimate:        true,
		ClockOffsetMs:      best.ClockOffsetMs,
		RTTMs:              best.RTTMs,
		ClockUncertaintyMs: bestUncertaintyMs,
		SampleAgeMs:        bestAgeMs,
		TimeQualityWarning: warn,
		Quality:            quality,
	}
}

// EvaluateEventTime classifies an event timestamp without mutating observedAt.
func (e *ClockEstimator) EvaluateEventTime(observedAt, receivedAt time.Time, monotonicOffsetNS int64) EventTimeEvaluation {
	e.mu.Lock()
	defer e.mu.Unlock()

	est := e.estimateLocked(e.clock.Now())
	deliveryDelayMs := subMs(receivedAt, observedAt)

	eval := EventTimeEvaluation{
		ObservedAt:         observedAt,
		ReceivedAt:         receivedAt,
		MonotonicOffsetNS:  monotonicOffsetNS,
		DeliveryDelayMs:    deliveryDelayMs,
		ClockOffsetKnown:   est.HasEstimate,
		ClockOffsetMs:      est.ClockOffsetMs,
		ClockUncertaintyMs: est.ClockUncertaintyMs,
	}

	estimatedServerTime := observedAt
	if est.HasEstimate {
		corrected := addMs(observedAt, est.ClockOffsetMs)
		eval.CorrectedAt = &corrected
		estimatedServerTime = corrected
	}

	aheadMs := subMs(estimatedServerTime, receivedAt)
	behindMs := subMs(receivedAt, estimatedServerTime)

	futureLimitMs := float64(e.cfg.FutureQuarantineThreshold.Milliseconds())
	pastLimitMs := float64(e.cfg.PastQuarantineThreshold.Milliseconds())

	if observedAt.IsZero() || receivedAt.IsZero() {
		eval.Quarantined = true
		eval.QuarantineReason = "zero_timestamp"
	} else if aheadMs > futureLimitMs {
		eval.Quarantined = true
		eval.QuarantineReason = "far_future_beyond_offset"
	} else if (!e.cfg.MinValidEpoch.IsZero() && observedAt.Before(e.cfg.MinValidEpoch)) || behindMs > pastLimitMs {
		eval.Quarantined = true
		eval.QuarantineReason = "out_of_bounds_past"
	}

	if eval.Quarantined {
		eval.TimeQualityWarning = true
		eval.Quality = TimeQualityQuarantined
		eval.CrossNodeCausalConfidence = ConfidenceLow
		e.appendQuarantineLocked(eval)
		return eval
	}

	if !est.HasEstimate {
		eval.TimeQualityWarning = true
		eval.Quality = TimeQualityUnknown
		eval.CrossNodeCausalConfidence = ConfidenceLow
	} else if est.TimeQualityWarning {
		eval.TimeQualityWarning = true
		eval.Quality = TimeQualityDegraded
		eval.CrossNodeCausalConfidence = ConfidenceLow
	} else {
		eval.TimeQualityWarning = false
		eval.Quality = TimeQualityGood
		eval.CrossNodeCausalConfidence = ConfidenceHigh
	}

	e.appendPrimaryLocked(eval)
	return eval
}

func (e *ClockEstimator) appendQuarantineLocked(ev EventTimeEvaluation) {
	if len(e.quarantine) >= e.cfg.MaxQuarantineSize {
		copy(e.quarantine, e.quarantine[1:])
		e.quarantine[len(e.quarantine)-1] = ev
		e.quarantineDroppedCount++
		return
	}
	e.quarantine = append(e.quarantine, ev)
}

func (e *ClockEstimator) appendPrimaryLocked(ev EventTimeEvaluation) {
	if len(e.primaryView) >= e.cfg.MaxPrimaryViewSize {
		copy(e.primaryView, e.primaryView[1:])
		e.primaryView[len(e.primaryView)-1] = ev
		return
	}
	e.primaryView = append(e.primaryView, ev)
}

// QuarantinedEvents returns a snapshot of the bounded quarantine buffer.
func (e *ClockEstimator) QuarantinedEvents() []EventTimeEvaluation {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]EventTimeEvaluation, len(e.quarantine))
	copy(out, e.quarantine)
	return out
}

// PrimaryEvents returns a snapshot of events accepted into the primary view.
func (e *ClockEstimator) PrimaryEvents() []EventTimeEvaluation {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]EventTimeEvaluation, len(e.primaryView))
	copy(out, e.primaryView)
	return out
}

// QuarantineDroppedCount returns how many quarantined entries were evicted.
func (e *ClockEstimator) QuarantineDroppedCount() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.quarantineDroppedCount
}

// InvalidSampleCount returns how many invalid clock exchange samples were rejected.
func (e *ClockEstimator) InvalidSampleCount() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.invalidSampleCount
}

// SessionDuration computes intra-session duration strictly via monotonicOffsetNS deltas.
func SessionDuration(startMonotonicNS, endMonotonicNS int64) (time.Duration, error) {
	if startMonotonicNS < 0 || endMonotonicNS < 0 {
		return 0, fmt.Errorf("%w: negative monotonic offset (%d -> %d)", ErrInvalidMonotonicRange, startMonotonicNS, endMonotonicNS)
	}
	if endMonotonicNS < startMonotonicNS {
		return 0, fmt.Errorf("%w: monotonic regression (%d -> %d)", ErrInvalidMonotonicRange, startMonotonicNS, endMonotonicNS)
	}
	return time.Duration(endMonotonicNS - startMonotonicNS), nil
}
