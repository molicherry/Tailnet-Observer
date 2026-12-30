package storage

import "testing"

func TestDeliveryFrameRelation(t *testing.T) {
	first := deliveryFrame{at: 1, received: 1, offset: 1, sequence: 1, session: "session-one", boot: "boot-one"}
	for _, tt := range []struct {
		name, want string
		change     func(*deliveryFrame)
	}{
		{"advance", "advanced", func(*deliveryFrame) {}},
		{"missing session", "unknown", func(f *deliveryFrame) { f.session = "" }},
		{"missing boot", "unknown", func(f *deliveryFrame) { f.boot = "" }},
		{"session", "session", func(f *deliveryFrame) { f.session = "session-two"; f.sequence = 1 }},
		{"boot", "session", func(f *deliveryFrame) { f.boot = "boot-two"; f.offset = 0 }},
		{"gap", "gap", func(f *deliveryFrame) { f.gap = true }},
		{"same sample", "unordered", func(f *deliveryFrame) { f.at = first.at }},
		{"server clock", "unordered", func(f *deliveryFrame) { f.received = first.received - 1 }},
		{"monotonic", "unordered", func(f *deliveryFrame) { f.offset = first.offset }},
		{"sequence", "unordered", func(f *deliveryFrame) { f.sequence = first.sequence }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			next := deliveryFrame{at: 2, received: 2, offset: 2, sequence: 2, session: first.session, boot: first.boot}
			tt.change(&next)
			if got := next.relationTo(first); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}
