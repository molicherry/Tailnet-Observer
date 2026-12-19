package full

import (
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
)

func TestWindowsVersionIsNotInterchangeable(t *testing.T) {
	b, frame := captureInput(time.Now().UTC(), 1)
	b.Node.OS = "windows"
	var c Cursor
	if err := c.Attach(b, frame); err != nil || !ingest.ValidBatch(b) || b.Node.AgentVersion != ingest.WindowsFullVersion || b.Node.OS != "windows" {
		t.Fatal("Windows core envelope", err)
	}
	b.Node.OS = "linux"
	if ingest.ValidBatch(b) {
		t.Fatal("Windows version on Linux")
	}
	b.Node.OS = "windows"
	b.Node.AgentVersion = ingest.FullVersion
	if ingest.ValidBatch(b) {
		t.Fatal("Linux version on Windows")
	}
	for _, os := range []string{"android", "", "unknown"} {
		b, frame = captureInput(time.Now().UTC(), 2)
		b.Node.OS = os
		if c.Attach(b, frame) == nil || b.Node.OS != os {
			t.Fatal("unsupported platform relabelled as Linux")
		}
	}
}
