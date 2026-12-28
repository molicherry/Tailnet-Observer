package protocol

import (
	"math"
	"strings"
	"testing"
)

func TestReportedQueueHealth(t *testing.T) {
	for _, h := range []QueueHealth{{}, {Pending: 2, Discarded: 3, SampleFailures: 4}, {math.MaxUint32, math.MaxUint32, math.MaxUint32}} {
		got := ReportedQueueHealth([]string{h.HeaderValue()})
		if got == nil || *got != h {
			t.Fatalf("lost counters for %#v", h)
		}
	}
	zero := "1/0/0/0"
	for i, values := range [][]string{nil, {}, {""}, {zero, zero}, {zero + ", " + zero},
		{"0/0/0/0"}, {"2/0/0/0"}, {"1/0/0"}, {"1/0/0/0/0"}, {"1/1/2/03"},
		{"1/-1/2/0"}, {"1/+1/0/0"}, {"1/0/1/4294967296"}, {"1/0/ /1"}, {"1/0/1/0 "},
		{"1/０/0/0"}, {"1/0/1.0/3"}, {strings.Repeat("0", 10000)},
	} {
		if ReportedQueueHealth(values) != nil {
			t.Fatalf("accepted malformed health header %d", i)
		}
	}
}

func FuzzPrivateQueueHealth(f *testing.F) {
	f.Add("1/0/0/0")
	f.Add("1/4294967295/8/12")
	f.Add("1/1/2/0001")
	f.Fuzz(func(t *testing.T, raw string) {
		if h := ReportedQueueHealth([]string{raw}); h != nil && h.HeaderValue() != raw {
			t.Fatal("noncanonical queue report")
		}
	})
}
