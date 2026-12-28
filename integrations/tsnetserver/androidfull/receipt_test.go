package androidfull

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAndroidLocalReceiptGeneration(t *testing.T) {
	var wg sync.WaitGroup
	runs := make(chan uint64, 32)
	for range cap(runs) {
		wg.Go(func() { runs <- newReport("test").MonitorRun })
	}
	wg.Wait()
	close(runs)
	seen := map[uint64]bool{}
	for id := range runs {
		if id == 0 || seen[id] {
			t.Fatal("reused local run")
		}
		seen[id] = true
	}
	first := newReport("same")
	at := time.Unix(100, 0)
	first.acknowledge("1.2.3", at)
	m := new(monitor)
	saved := first
	m.current.Store(&saved)
	first.acknowledge("1.2.3", at)
	if got := m.view(); got.Receipts != 1 || got.LastAck != at.UnixMilli() || got.Server != "1.2.3" || first.Receipts != 2 || got.MonitorRun != first.MonitorRun {
		t.Fatal("overwrote a receipt snapshot or lost an ack")
	}
	next := newReport(first.Address)
	if next.MonitorRun == first.MonitorRun || next.Receipts != 0 || next.LastAck != 0 || next.Server != "" {
		t.Fatal("new run inherited evidence")
	}
	b, err := json.Marshal((*monitor)(nil).view())
	if err != nil || strings.Contains(string(b), "MonitorRun") || strings.Contains(string(b), "Receipts") {
		t.Fatal("inactive generation")
	}
}
