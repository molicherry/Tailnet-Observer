package ingest

import (
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestCollectorIdentity(t *testing.T) {
	primary := protocol.NamespaceBinding{ServerNodeID: "srv", LocalNodeID: "primary", TailnetID: "network", InstanceID: "one", ServerURL: "http://100.64.0.3:8080", Channel: protocol.TransportModeSchemeATailnetHTTP}
	digest := sha256.Sum256([]byte("synthetic-credential"))
	id, ns := CollectorIdentity(primary, "new", digest)
	if !ValidCollectorID(id) || !ValidID(ns.InstanceID) || ns.LocalNodeID != "new" || id == ns.InstanceID {
		t.Fatal("invalid derived identity")
	}
	if again, binding := CollectorIdentity(ns, "new", digest); again != id || binding != ns {
		t.Fatal("identity depends on primary collector")
	}
	for _, change := range []func(*protocol.NamespaceBinding){
		func(n *protocol.NamespaceBinding) { n.TailnetID = "different" },
		func(n *protocol.NamespaceBinding) { n.ServerURL = "http://100.64.0.4:8080" },
		func(n *protocol.NamespaceBinding) { n.ServerNodeID = "changed" },
		func(n *protocol.NamespaceBinding) { n.Channel = protocol.TransportModeSchemeCPublicDomainHTTPS },
		func(n *protocol.NamespaceBinding) { n.LocalNodeID = "different" },
	} {
		c := ns
		change(&c)
		next, binding := CollectorIdentity(c, c.LocalNodeID, digest)
		if next == id || binding.InstanceID == ns.InstanceID || CollectorProof(c, c.LocalNodeID, "challenge") == CollectorProof(ns, "new", "challenge") {
			t.Fatal("not target-bound")
		}
	}
	if alt, binding := CollectorIdentity(ns, "new", sha256.Sum256([]byte("rotation"))); alt == id || binding.InstanceID == ns.InstanceID {
		t.Fatal("rotation reused state")
	}
	if CollectorProof(ns, "new", "a") == CollectorProof(ns, "new", "b") {
		t.Fatal("challenge ignored")
	}
	for _, bad := range []string{id + "/", strings.ToUpper(id), id[:len(id)-1], ns.InstanceID} {
		if ValidCollectorID(bad) {
			t.Fatal("bad ID accepted")
		}
	}
}
