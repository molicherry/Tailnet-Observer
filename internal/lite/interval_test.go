package lite

import (
	"context"
	"testing"
	"time"
)

func TestPrivateIntervalRequiresCurrentSuccessfulReceipt(t *testing.T) {
	for _, seconds := range []int{-10, 0, 1, 10, 15, 17, 30, 300} {
		d := deliveryResult{private: true, reportSeconds: seconds}
		old := 15 * time.Second
		want := old
		if seconds == 10 || seconds == 30 {
			want = time.Duration(seconds) * time.Second
		}
		if got := nextInterval(old, d); got != want {
			t.Fatalf("interval %d gave %s", seconds, got)
		}
		d.private = false
		if nextInterval(old, d) != old {
			t.Fatal("public receipt changed sampling")
		}
		d.private = true
		d.err = context.Canceled
		if nextInterval(old, d) != old {
			t.Fatal("failed receipt changed sampling")
		}
	}
}
