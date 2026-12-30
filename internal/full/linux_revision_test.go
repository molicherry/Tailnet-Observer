package full

import (
	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"testing"
	"time"
)

func TestLinuxSharedRevisionRequiresPlatformProfile(t *testing.T) {
	for _, pair := range []struct {
		rev, profile string
		pass         bool
	}{
		{ingest.FullRevision, "", true}, {ingest.LinuxFullRevision, ingest.LinuxFullVersion, true},
		{ingest.FullRevision, ingest.LinuxFullVersion, false}, {ingest.LinuxFullRevision, "", false},
		{ingest.LinuxFullRevision, ingest.WindowsFullVersion, false}, {ingest.EmbeddedRevision, ingest.LinuxFullVersion, false},
	} {
		b, f := captureInput(time.Now().UTC(), 1)
		f.Revision, f.LinuxProfile = pair.rev, pair.profile
		var c Cursor
		if f.Valid("host") != pair.pass || (c.Attach(b, f) == nil) != pair.pass {
			t.Fatal("linux projection", pair)
		}
		if !pair.pass {
			if b.Node.Core != nil || c.source != "" {
				t.Fatal("unverified input modified state")
			}
			continue
		}
		want := ingest.FullVersion
		if pair.profile != "" {
			want = ingest.LinuxFullVersion
			for _, platform := range []string{"windows", "android", "other"} {
				if f.ValidOn("host", platform) {
					t.Fatalf("linux profile on %s", platform)
				}
			}
		}
		if !ingest.ValidBatch(b) || b.Node.AgentVersion != want || b.Node.UpstreamCommit != pair.rev {
			t.Fatal("wrong writer profile")
		}
		for _, other := range []string{ingest.LinuxFullVersion, ingest.FullVersion, ingest.WindowsFullVersion, ingest.AndroidFullVersion} {
			if other == want {
				continue
			}
			b.Node.AgentVersion = other
			if ingest.ValidBatch(b) {
				t.Fatal("relabelled Linux writer accepted", other)
			}
		}
	}
}
