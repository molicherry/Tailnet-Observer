package derp

import (
	"math"
	"testing"
)

func TestRelayCheckWindow(t *testing.T) {
	for _, tc := range []struct {
		seen, checked, now int64
		want               bool
	}{
		{100, 100, 100, true}, {100, 100, 144, true}, {100, 100, 145, false},
		{100, 56, 100, true}, {100, 55, 100, false}, {100, 56, 101, false},
		{100, 105, 100, true}, {100, 106, 100, false}, {100, 106, 110, false},
		{97, 100, 142, false}, {101, 100, 100, false}, {100, 0, 100, false},
		{0, 1, 1, false}, {0, 0, 0, false}, {1, math.MaxInt64, 2, false},
		{math.MaxInt64, math.MaxInt64, math.MaxInt64, true},
	} {
		n := Node{Seen: tc.seen, Report: Report{Checked: tc.checked}}
		if got := n.Current(tc.now); got != tc.want {
			t.Errorf("Current(%+v) = %v", tc, got)
		}
	}
}
