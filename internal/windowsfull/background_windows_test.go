package windowsfull

import (
	"context"
	"testing"

	"golang.org/x/sys/windows"
)

func TestFeedRequiresOwnVirtualAccountInServiceSession(t *testing.T) {
	sid := func(s string) *windows.SID {
		t.Helper()
		v, err := windows.StringToSid(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	const fixture = "S-1-5-80-1-2-3-4-5"
	account, same := sid(fixture), sid(fixture)
	other, system := sid("S-1-5-80-1-2-3-4-6"), sid("S-1-5-18")
	if !collectorRole(true, 0, account, same) {
		t.Fatal("matching service rejected")
	}
	if collectorRole(false, 0, account, same) || collectorRole(true, 1, account, same) ||
		collectorRole(true, 0, account, other) || collectorRole(true, 0, system, system) ||
		collectorRole(true, 0, nil, same) || collectorRole(true, 0, account, nil) {
		t.Fatal("foreign service, interactive logon or missing identity accepted")
	}
}

func TestFeedCannotUseDesktopOrCanceledIdentity(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, ctx := range []context.Context{t.Context(), canceled} {
		if feed, ok := VerifyCollectorFeed(ctx); ok || feed != (CollectorFeed{}) || feed.OwnsPipe(ctx, 0) {
			t.Fatal("test process was treated as an installed collector")
		}
	}
	if target := metadataInstallation(canceled, "example.exe", 1); target != (Installation{}) {
		t.Fatal("canceled proof produced an installation")
	}
	if (CollectorFeed{core: Installation{pid: 1}}).OwnsPipe(t.Context(), 0) {
		t.Fatal("non-service proof accepted")
	}
}
