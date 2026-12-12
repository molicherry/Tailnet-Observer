package g07isolation

import (
	"time"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// Clock provides injectable time for deterministic clock and aging tests (T77).
type Clock = protocol.Clock

// RealClock returns wall-clock time from the standard library.
type RealClock = protocol.RealClock

// FakeClock is a thread-safe deterministic clock for unit tests.
type FakeClock = protocol.FakeClock

// NewFakeClock initializes a FakeClock at the given instant.
func NewFakeClock(initial time.Time) *FakeClock {
	return protocol.NewFakeClock(initial)
}

// CausalConfidence represents cross-node causal ordering confidence.
type CausalConfidence = protocol.CausalConfidence

const (
	ConfidenceHigh    = protocol.ConfidenceHigh
	ConfidenceMedium  = protocol.ConfidenceMedium
	ConfidenceLow     = protocol.ConfidenceLow
	ConfidenceUnknown = protocol.ConfidenceUnknown
)

// TimeQuality summarizes event timestamp quality after T77 evaluation.
type TimeQuality = protocol.TimeQuality

const (
	TimeQualityGood        = protocol.TimeQualityGood
	TimeQualityDegraded    = protocol.TimeQualityDegraded
	TimeQualityUnknown     = protocol.TimeQualityUnknown
	TimeQualityQuarantined = protocol.TimeQualityQuarantined
)

// ExchangeSample captures a four-timestamp two-way clock exchange (PROTOCOL.md §2).
type ExchangeSample = protocol.ExchangeSample

// SampleMeasurement holds the result of evaluating a single ExchangeSample.
type SampleMeasurement = protocol.SampleMeasurement

var (
	ErrInvalidExchangeSample = protocol.ErrInvalidExchangeSample
	ErrInvalidMonotonicRange = protocol.ErrInvalidMonotonicRange
)

// ComputeExchange validates and computes NTP-style offset and RTT from (t1, t2, t3, t4).
func ComputeExchange(s ExchangeSample, maxValidRTT time.Duration) SampleMeasurement {
	return protocol.ComputeExchange(s, maxValidRTT)
}

// ClockConfig tunes ClockEstimator thresholds and quarantine bounds.
type ClockConfig = protocol.ClockConfig

// DefaultClockConfig returns conservative Phase 0 T77 defaults aligned with PROTOCOL.md §2.
func DefaultClockConfig() ClockConfig {
	return protocol.DefaultClockConfig()
}

// ClockEstimate represents the current estimated server-minus-client clock offset.
type ClockEstimate = protocol.ClockEstimate

// EventTimeEvaluation captures T77 timestamp evaluation without mutating observedAt.
type EventTimeEvaluation = protocol.EventTimeEvaluation

// ClockEstimator tracks recent valid two-way samples and evaluates event timestamps.
type ClockEstimator = protocol.ClockEstimator

// NewClockEstimator builds a ClockEstimator using the provided Clock and ClockConfig.
func NewClockEstimator(clk Clock, cfg ClockConfig) *ClockEstimator {
	return protocol.NewClockEstimator(clk, cfg)
}

// SessionDuration computes intra-session duration strictly via monotonicOffsetNS deltas.
func SessionDuration(startMonotonicNS, endMonotonicNS int64) (time.Duration, error) {
	return protocol.SessionDuration(startMonotonicNS, endMonotonicNS)
}
