package protocol

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestPrivateClockReceiptHeader(t *testing.T) {
	now := time.Date(2026, 3, 15, 12, 0, 1, 101, time.UTC)
	r := ClockReceipt{1, now, now.Add(34 * time.Millisecond)}
	short := r.HeaderValue()
	for _, receipt := range []ClockReceipt{r, {math.MaxInt64, now, now.Add(ClockReceiptLifetime)}} {
		v := receipt.HeaderValue()
		if got := ReportedClockReceipt([]string{v}); got == nil || *got != receipt {
			t.Fatal("clock receipt did not roundtrip")
		}
	}
	for _, receipt := range []ClockReceipt{{0, now, now}, {math.MaxInt64 + 1, now, now}, {1, time.Time{}, now}, {1, now, now.Add(-1)}, {1, now, now.Add(ClockReceiptLifetime + 1)}, {1, now, time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)}} {
		if receipt.HeaderValue() != "" {
			t.Fatal("unencodable clock receipt accepted")
		}
	}
	for i, values := range [][]string{
		nil, {""}, {short, short}, {short + " "}, {" " + short}, {short + "/1"}, {"2" + short[1:]},
		{"1/+1" + short[3:]}, {"1/01" + short[3:]}, {"1/0" + short[3:]},
		{"1/1/9999999999999999999/9999999999999999999"},
		{"1/1/1700000000000000000/9999999999999999999"},
		{"1/1/1700000000000000001/1700000000000000000"},
		{"1/1/1700000000000000000/1700000090000000001"},
		{strings.Repeat("1", 100000)},
	} {
		if ReportedClockReceipt(values) != nil {
			t.Fatalf("accepted malformed clock receipt %d", i)
		}
	}
}

func FuzzPrivateClockReceipt(f *testing.F) {
	for _, s := range []string{"1/1/1700000000000000000/1700000004000000000", "1/001/1700000000000000000/1700000004000000000", "0"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, value string) {
		if r := ReportedClockReceipt([]string{value}); r != nil && r.HeaderValue() != value {
			t.Fatal("noncanonical clock receipt")
		}
	})
}
