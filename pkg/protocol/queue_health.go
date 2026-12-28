package protocol

import (
	"strconv"
	"strings"
)

// QueueHealthHeader is optional per-attempt metadata on verified private
// telemetry requests. It never changes the durable batch or its identity.
const QueueHealthHeader = "X-Observer-Queue-Health"

// QueueHealth describes the sending process, not the VPN or its packet loss.
// Pending excludes the current upload. Discarded and SampleFailures count
// committed outbox decisions since the collector started for this target.
type QueueHealth struct {
	Pending        uint32 `json:"pending"`
	Discarded      uint32 `json:"discarded"`
	SampleFailures uint32 `json:"sample_failures"`
}

func (h QueueHealth) HeaderValue() string {
	return "1/" + strconv.FormatUint(uint64(h.Pending), 10) + "/" + strconv.FormatUint(uint64(h.Discarded), 10) + "/" + strconv.FormatUint(uint64(h.SampleFailures), 10)
}

// ReportedQueueHealth distinguishes a measured zero from absent evidence.
// Reject repeated, noncanonical or extended headers without echoing input.
func ReportedQueueHealth(values []string) *QueueHealth {
	if len(values) != 1 || len(values[0]) < 7 || len(values[0]) > 34 {
		return nil
	}
	fields := strings.Split(values[0], "/")
	if len(fields) != 4 || fields[0] != "1" {
		return nil
	}
	var h QueueHealth
	for i, dst := range []*uint32{&h.Pending, &h.Discarded, &h.SampleFailures} {
		n, err := strconv.ParseUint(fields[i+1], 10, 32)
		if err != nil {
			return nil
		}
		*dst = uint32(n)
	}
	if h.HeaderValue() != values[0] {
		return nil
	}
	return &h
}
