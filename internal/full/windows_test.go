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

func TestWindowsUpgradeAndLegacyFrames(t *testing.T) {
	for _, revision := range []string{ingest.FullRevision, ingest.WindowsFullRevision} {
		b, f := captureInput(time.Now().UTC(), 1)
		b.Node.OS, f.Revision = "windows", revision
		var c Cursor
		if !f.ValidOn("host", "windows") || c.Attach(b, f) != nil || !ingest.ValidBatch(b) || b.Node.UpstreamCommit != revision {
			t.Fatal("Windows revision lost in transit", revision)
		}
		b.Node.UpstreamCommit = ingest.EmbeddedRevision
		if ingest.ValidBatch(b) {
			t.Fatal("accepted foreign revision on Windows")
		}
	}
	b, f := captureInput(time.Now().UTC(), 1)
	f.Revision = ingest.WindowsFullRevision
	var c Cursor
	if f.Valid("host") || f.ValidOn("host", "linux") || c.Attach(b, f) != ErrCore || c.source != "" || b.Node.Core != nil {
		t.Fatal("Windows-only frame reached the Linux collector")
	}
	f.Revision = ingest.FullRevision
	if c.Attach(b, f) != nil || !ingest.ValidBatch(b) {
		t.Fatal("Linux baseline rejected")
	}
	b.Node.UpstreamCommit = ingest.WindowsFullRevision
	if ingest.ValidBatch(b) {
		t.Fatal("Windows-only revision reached Linux ingest")
	}
}
