package lite

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestDoctorAllowlist(t *testing.T) {
	for raw, want := range map[string]string{
		"not-json":                      "invalid_status",
		`{}`:                            "invalid_status",
		`{"BackendState":"Stopped"}`:    "not_running",
		`{"BackendState":"NeedsLogin"}`: "login_required",
		`{"BackendState":"Running","Self":{"Expired":true}}`: "login_required",
		`{"BackendState":"Running"}`:                         "missing_identity",
		`{"BackendState":"Running","Self":{"ID":"hidden"}}`:  "no_tailnet_address",
	} {
		if r := assessStatus([]byte(raw)); r.State != want || r.Visible != nil {
			t.Fatalf("unexpected report %+v", r)
		}
	}
	raw := []byte(`{"BackendState":"Running","AuthURL":"https://hidden.invalid","CurrentTailnet":{"MagicDNSEnabled":false},"Self":{"ID":"hidden","TailscaleIPs":["100.64.0.1"]},"Peer":{"hidden":{"ID":"hidden-peer","Expired":true},"other":{"ID":"other-node","Active":true,"Relay":"hidden"},"private":{"ID":"share","ShareeNode":true}}}`)
	r := assessStatus(raw)
	b, err := json.Marshal(r)
	if err != nil || r.State != "ready" || !r.IPv4 || r.IPv6 || r.MagicDNS == nil || *r.MagicDNS || *r.Visible != 2 || *r.Active != 1 || *r.Observed != 0 || *r.Expired != 1 || strings.Contains(string(b), "hidden") || strings.Contains(string(b), "100.64.") {
		t.Fatalf("unexpected local assessment %+v", r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if Doctor(ctx).State != "canceled" {
		t.Fatal("ignored cancellation")
	}
}
