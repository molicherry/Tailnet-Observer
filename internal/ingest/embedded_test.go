package ingest

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestEmbeddedDirectTokenScope(t *testing.T) {
	for _, tc := range []struct {
		origin, pin string
		mode        protocol.TransportMode
	}{
		{"http://100.64.0.10:8080", "100.64.0.10", protocol.TransportModeSchemeATailnetHTTP},
		{"https://observer.example.com:8443", "fd7a:115c:a1e0::1", protocol.TransportModeSchemeCPublicDomainHTTPS},
	} {
		ns := protocol.NamespaceBinding{ServerURL: tc.origin, Channel: tc.mode, TailnetID: "network", ServerNodeID: "server"}
		token, issued, err := IssueEmbedded(ns, tc.pin, "source")
		if err != nil {
			t.Fatal(err)
		}
		for _, addr := range []string{tc.pin, ""} {
			bound, err := BindEmbedded(token, tc.origin, "server", addr, "source")
			if err != nil || issued != bound || WriterMode(bound.Agent) != protocol.AgentModeEmbedded || bound.Address != tc.pin || !CoreCollector(bound.Agent) || FullCollector(bound.Agent) {
				t.Fatal("invalid issuer roundtrip", err)
			}
		}
		raw, err := json.Marshal(issued)
		if err != nil || strings.Contains(string(raw), issued.Bearer.Value()) || strings.Contains(protocol.RedactSecrets(token.Value()), token.Value()) {
			t.Fatal("credential not redacted")
		}
		digest := sha256.Sum256([]byte(issued.Bearer.Value()))
		for _, full := range []bool{true, false} {
			a, n := WriterIdentity(ns, "source", digest, full)
			if issued.Agent == a || issued.Namespace.Key() == n.Key() || WriterProof(ns, "source", "nonce", full) == ProofForMode(ns, "source", "nonce", protocol.AgentModeEmbedded) {
				t.Fatal("shared mode domain")
			}
		}
		tampered := token.Value()
		pos := len(tampered) - 6
		replace := "x"
		if tampered[pos] == 'x' {
			replace = "y"
		}
		for _, bad := range []struct {
			v                          protocol.SecretString
			origin, server, addr, node string
		}{
			{token, "https://other.example.com", "server", tc.pin, "source"},
			{token, tc.origin, "other", tc.pin, "source"},
			{token, tc.origin, "server", "100.64.0.11", "source"},
			{token, tc.origin, "server", tc.pin, "other"},
			{token, tc.origin, "server", tc.pin, "server"},
			{protocol.NewSecretString(tampered[:pos] + replace + tampered[pos+1:]), tc.origin, "server", tc.pin, "source"},
			{protocol.NewSecretString("tskey-synthetic-key"), tc.origin, "server", tc.pin, "source"},
			{protocol.NewSecretString(tampered + "\n"), tc.origin, "server", tc.pin, "source"},
		} {
			g, err := BindEmbedded(bad.v, bad.origin, bad.server, bad.addr, bad.node)
			if err == nil || g.Bearer.IsSet() || strings.Contains(err.Error(), bad.v.Value()) {
				t.Fatal("accepted mismatched route or disclosed token")
			}
		}
		rotated, newGrant, err := IssueEmbedded(ns, tc.pin, "source")
		if err != nil || rotated == token || newGrant.Agent == issued.Agent || newGrant.Namespace.Key() == issued.Namespace.Key() {
			t.Fatal("credential rotation inherited queue")
		}
	}
}
