package lite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestParseStatusWhitelistsPassiveObservations(t *testing.T) {
	const raw = `{
		"BackendState": "Running",
		"AuthURL": "https://auth.invalid/login/secret",
		"AuthKey": "tskey-test-private",
		"PrivateKey": "-----BEGIN PRIVATE KEY-----dummy-----END PRIVATE KEY-----",
		"Payload": "fake-business-content",
		"User": {"1":{"LoginName":"user@example.invalid"}},
		"Self": {
			"ID": "self-id", "HostName": "workstation", "OS":"windows",
			"DNSName":"workstation.example.invalid", "PublicKey":"nodekey:test",
			"TailscaleIPs":["fd7a:115c:a1e0::1","100.64.0.1","198.18.0.1"]
		},
		"Peer": {
			"nodekey:rotated": {
				"ID":"peer-b","DNSName":"peer.example.invalid","Active":true,
				"TailscaleIPs":["100.64.0.2","192.0.2.10"],"Relay":"xyz",
				"CurAddr":"192.0.2.10:1234","TxBytes":123456,"RxBytes":123456
			},
			"nodekey:other":{"ID":"peer-a","Active":false,"Relay":"xyz"},
			"nodekey:missing":{"HostName":"no-id"},
			"nodekey:sharee":{"ID":"hidden","ShareeNode":true},
			"nodekey:shared":{"ID":"external","AltSharerUserID":42,"Active":true},
			"nodekey:self":{"ID":"self-id"},
			"nodekey:malformed":{"ID":"obs_tok_private"}
		}
	}`
	n, err := ParseStatus([]byte(raw), "tn_test")
	if err != nil {
		t.Fatal(err)
	}
	wantBinding := protocol.TailnetBinding{
		ControlURL: "https://controlplane.tailscale.com", TailnetID: "tn_test",
		NodeID: "self-id", TailnetIPv4: "100.64.0.1", TailnetIPv6: "fd7a:115c:a1e0::1",
	}
	if n.Binding != wantBinding || n.Hostname != "workstation" || n.OS != "windows" {
		t.Fatal("incorrect node identity or local device metadata")
	}
	if n.AgentMode != protocol.AgentModeLite || n.ProbeMode != protocol.ProbeModePassive ||
		n.Lifecycle != protocol.LifecycleRunning || n.Reporting != protocol.ReportingUnknown ||
		n.Capabilities != (protocol.Capabilities{CanReadPathKind: true}) {
		t.Fatal("collector advertised unsupported capabilities or reporting state")
	}
	if len(n.Peers) != 2 || n.Peers[0].PeerNodeID != "peer-a" || n.Peers[1].PeerNodeID != "peer-b" {
		t.Fatal("expected stable, sorted peer identities")
	}
	p := n.Peers[1]
	if len(p.PeerTailnetIPs) != 1 || p.PeerTailnetIPs[0] != "100.64.0.2" ||
		p.RTTMs != nil || p.TxBytesDelta != 0 || p.RxBytesDelta != 0 || p.ActiveEndpoint != "" {
		t.Fatal("expected only a Tailnet address and no fabricated metrics")
	}
	b, err := json.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"invalid", "nodekey:", "192.0.2.", "198.18.", "hidden", "obs_tok", "xyz", "secret", "tskey-", "PRIVATE KEY", "fake-business-content"} {
		if strings.Contains(string(b), private) {
			t.Fatalf("snapshot retained disallowed input %q", private)
		}
	}
}

func TestSelectedPathRequiresActiveUnambiguousEvidence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fields   string
		activity protocol.ActivityState
		path     protocol.PathType
	}{
		{"missing activity", `"CurAddr":"192.0.2.1:1234"`, protocol.ActivityUnknown, protocol.PathTypeUnknown},
		{"idle", `"Active":false,"CurAddr":"192.0.2.1:1234"`, protocol.ActivityIdle, protocol.PathTypeUnknown},
		{"expired", `"Active":true,"Expired":true,"CurAddr":"192.0.2.1:1234"`, protocol.ActivityUnknown, protocol.PathTypeUnknown},
		{"home DERP", `"Active":true,"Relay":"xyz"`, protocol.ActivityActive, protocol.PathTypeUnknown},
		{"direct v4", `"Active":true,"CurAddr":"192.0.2.1:1234"`, protocol.ActivityActive, protocol.PathTypeDirectIPv4},
		{"direct v6", `"Active":true,"CurAddr":"[2001:db8::1]:1234"`, protocol.ActivityActive, protocol.PathTypeDirectIPv6},
		{"peer relay", `"Active":true,"PeerRelay":"192.0.2.1:1234:vni:42"`, protocol.ActivityActive, protocol.PathTypePeerRelay},
		{"malformed relay", `"Active":true,"PeerRelay":"bad"`, protocol.ActivityActive, protocol.PathTypeUnknown},
		{"conflict", `"Active":true,"PeerRelay":"192.0.2.1:1234:vni:42","CurAddr":"192.0.2.1:1234"`, protocol.ActivityActive, protocol.PathTypeUnknown},
		{"FakeIP", `"Active":true,"CurAddr":"198.18.0.1:1234"`, protocol.ActivityActive, protocol.PathTypeUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"BackendState":"Running","Self":{"ID":"me"},"TailscaleIPs":["100.64.0.1"],"Peer":{"test":{"ID":"peer",` + tc.fields + `}}}`
			n, err := ParseStatus([]byte(raw), "tn")
			if err != nil || len(n.Peers) != 1 {
				t.Fatalf("expected one visible peer, error %v", err)
			}
			p := n.Peers[0]
			if p.Activity != tc.activity || p.PathType != tc.path || p.RTTMs != nil || p.DERPRegionID != 0 {
				t.Fatalf("incorrect peer state %v/%v", p.Activity, p.PathType)
			}
			if tc.path == protocol.PathTypeUnknown {
				if p.Observed || p.Source != protocol.SourceUnknown || p.Confidence != protocol.ConfidenceUnknown || !p.LastSeenAt.IsZero() {
					t.Fatal("unobserved path reported as known")
				}
			} else if !p.Observed || p.Source != protocol.SourceObserved || p.Confidence != protocol.ConfidenceMedium || p.LastSeenAt.IsZero() {
				t.Fatal("missing evidence for selected path")
			}
		})
	}
}

func TestParseStatusRejectsInvalidInput(t *testing.T) {
	const valid = `{"BackendState":"Running","Self":{"ID":"me","TailscaleIPs":["100.64.0.1"]}}`
	for _, raw := range []string{
		`{"AuthURL":"secret"`, valid + valid,
		`{"BackendState":"NeedsLogin","AuthURL":"secret"}`,
		`{"BackendState":"Running","Self":null}`,
		`{"BackendState":"Running","Self":{"NodeID":42,"TailscaleIPs":["100.64.0.1"]}}`,
		strings.Replace(valid, "100.64.0.1", "198.18.0.1", 1),
		strings.Replace(valid, "me", "tskey-secret", 1),
		strings.Replace(valid, `"ID":"me"`, `"ID":"me","Expired":true`, 1),
		strings.TrimSuffix(valid, "}") + `,"Peer":{"a":{"ID":"same"},"b":{"ID":"same"}}}`,
	} {
		_, err := ParseStatus([]byte(raw), "tn")
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid status must fail without echoing input")
		}
	}
	for _, id := range []string{"", " ", "https://example.invalid", "obs_tok_private", strings.Repeat("a", 129)} {
		if _, err := ParseStatus([]byte(valid), id); !errors.Is(err, protocol.ErrInvalidTailnetBinding) {
			t.Fatalf("expected invalid binding, got %v", err)
		}
	}
	raw := strings.Replace(valid, `"ID":"me"`, `"ID":"me","HostName":"tskey-private","OS":"obs_tok_private"`, 1)
	n, err := ParseStatus([]byte(raw), "tn")
	if err != nil || n.Hostname != "" || n.OS != "" {
		t.Fatal("untrusted optional labels should be omitted")
	}
}

func TestCollectCancellationAndOutputLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Collect(ctx, "tn"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	oversize := make([]byte, protocol.MaxUncompressedBatchBytes+1)
	if _, err := ParseStatus(oversize, "tn"); !errors.Is(err, protocol.ErrPayloadTooLarge) {
		t.Fatalf("oversize status error %v", err)
	}
	var out statusOutput
	if _, err := out.Write(oversize[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := out.Write(oversize[1:]); !errors.Is(err, protocol.ErrPayloadTooLarge) || !out.overflow || len(out.raw) != 1 {
		t.Fatalf("stdout bound not enforced, got %v", err)
	}
}

// Run the test executable as a synthetic CLI. This exercises the real
// process boundary without consulting the host's VPN or requiring a shell.
func TestMain(m *testing.M) {
	if mode := os.Getenv("OBSERVER_TEST_STATUS_CLI"); mode != "" {
		if len(os.Args) != 3 || os.Args[1] != "status" || os.Args[2] != "--json" {
			os.Exit(2)
		}
		if mode == "fail" {
			fmt.Fprintln(os.Stderr, "tskey-test-private")
			os.Exit(1)
		}
		fmt.Print(`{"BackendState":"Running","Self":{"ID":"fake-node","TailscaleIPs":["100.64.0.1"]}}`)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestCollectFixedCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("ProgramFiles", dir)
	ctx := t.Context()
	if _, err := Collect(ctx, "tn"); err == nil {
		t.Fatal("missing CLI must be reported")
	}
	if _, err := Collect(ctx, " "); !errors.Is(err, protocol.ErrInvalidTailnetBinding) {
		t.Fatal("malformed namespace must be rejected before CLI lookup")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OBSERVER_TEST_STATUS_CLI", "success")
	raw, err := readStatus(ctx, self)
	if err != nil {
		t.Fatal(err)
	}
	n, err := ParseStatus(raw, "tn")
	if err != nil || n.Binding.NodeID != "fake-node" {
		t.Fatalf("expected synthetic CLI status, got %v", err)
	}
	t.Setenv("OBSERVER_TEST_STATUS_CLI", "fail")
	if _, err := readStatus(ctx, self); err == nil || strings.Contains(err.Error(), "tskey-") {
		t.Fatal("CLI failure must not expose stderr")
	}
}
