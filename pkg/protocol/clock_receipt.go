package protocol

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// ClockReceiptHeader completes a previous private exchange on a later request.
// Server-side timestamps never come from this header.
const ClockReceiptHeader = "X-Observer-Clock-Receipt"
const ClockReceiptLifetime = 90 * time.Second

type ClockReceipt struct {
	Sequence uint64
	T1, T4   time.Time
}

// HeaderValue returns an empty string when the exchange cannot be encoded.
func (r ClockReceipt) HeaderValue() string {
	if r.Sequence == 0 || r.Sequence > math.MaxInt64 || r.T1.Before(DefaultClockConfig().MinValidEpoch) ||
		r.T4.Before(r.T1) || r.T4.After(time.Unix(0, math.MaxInt64)) || r.T4.Sub(r.T1) > ClockReceiptLifetime {
		return ""
	}
	return "1/" + strconv.FormatUint(r.Sequence, 10) + "/" + strconv.FormatInt(r.T1.UnixNano(), 10) + "/" + strconv.FormatInt(r.T4.UnixNano(), 10)
}

func ReportedClockReceipt(values []string) *ClockReceipt {
	// 1/1/ plus two 19-digit epoch times separated by a slash.
	if len(values) != 1 || len(values[0]) < 43 || len(values[0]) > 61 {
		return nil
	}
	parts := strings.Split(values[0], "/")
	if len(parts) != 4 || parts[0] != "1" {
		return nil
	}
	seq, err := strconv.ParseUint(parts[1], 10, 63)
	if err != nil {
		return nil
	}
	sent, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return nil
	}
	received, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return nil
	}
	r := &ClockReceipt{Sequence: seq, T1: time.Unix(0, sent).UTC(), T4: time.Unix(0, received).UTC()}
	if r.HeaderValue() != values[0] {
		return nil
	}
	return r
}
