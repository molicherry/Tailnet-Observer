package sessionecho

import (
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
	"strings"
	"testing"
)

func TestBinding(t *testing.T) {
	boot := strings.Repeat("a", 36)
	ns := protocol.NamespaceBinding{TailnetID: "lab", LocalNodeID: "self", ServerNodeID: "receiver", InstanceID: "trial"}
	agent := "fc-" + strings.Repeat("b", 32)
	record := Bind(boot, ns, agent, "peer")
	if !Valid(record) || !MatchesDevice(record, boot, "lab", "self", "peer") || strings.Contains(record, "peer") {
		t.Fatal("missing binding")
	}
	for _, bad := range []string{"", record[:Size-1], record + "0", strings.ToUpper(record), strings.Repeat("x", Size)} {
		if Valid(bad) {
			t.Fatal("bad format")
		}
	}
	for _, peer := range []string{"", "self", "receiver", "invalid id"} {
		if Bind(boot, ns, agent, peer) != "" {
			t.Fatal("unsafe selection")
		}
	}
	other := ns
	other.InstanceID = "other"
	if MatchesDevice(record, boot, "lab", "self", "diff") || MatchesDevice(record, strings.Repeat("b", 36), "lab", "self", "peer") ||
		MatchesDevice(record, boot, "lab", "diff", "peer") || MatchesDevice(record, boot, "other", "self", "peer") ||
		Bind(boot, other, agent, "peer") == record || Bind(boot, ns, "fc-"+strings.Repeat("c", 32), "peer") == record ||
		Bind(boot, ns, "lc-"+strings.Repeat("b", 32), "peer") != "" {
		t.Fatal("binding reused")
	}
}
