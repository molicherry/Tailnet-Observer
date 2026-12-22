package lite

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestMachineNamesAndIndependentNodeStatus(t *testing.T) {
	const raw = `{
		"BackendState":"Running","MagicDNSSuffix":"old.invalid",
		"CurrentTailnet":{"MagicDNSSuffix":"group.invalid","MagicDNSEnabled":false},
		"Self":{"ID":"self","Online":true,"HostName":"OS-Name","DNSName":"desk-1.group.invalid.","TailscaleIPs":["100.64.0.1"]},
		"Peer":{
			"a":{"ID":"a","HostName":"lab","DNSName":"lab-2.GROUP.INVALID.","Online":false,"Expired":true,"Active":true,"CurAddr":"192.0.2.5:1234"},
			"b":{"ID":"b","HostName":"lab","DNSName":"lab-3.group.invalid","Online":true,"Active":false,"KeyExpiry":"2099-03-01T02:00:00+02:00"},
			"c":{"ID":"c","HostName":"lab","Online":true,"Active":true,"KeyExpiry":"2001-01-01T00:00:00Z"},
			"d":{"ID":"d","HostName":"lab","Active":false},
			"e":{"ID":"e","DNSName":"tskey-private.group.invalid.","HostName":"TSKEY-private","Online":false},
			"f":{"ID":"f","DNSName":"hidden.group.invalid.","ShareeNode":true,"Online":true}
		}
	}`
	n, err := ParseStatus([]byte(raw), "tn")
	if err != nil || !ingest.ValidSnapshot(n) || len(n.Peers) != 5 {
		t.Fatal("missing or invalid snapshot")
	}
	if n.Presence.MachineName != "desk-1" || n.Hostname != "OS-Name" || n.Presence.Online == nil || !*n.Presence.Online {
		t.Fatal("renamed machine was not preserved separately from the OS name")
	}
	a, b, c, d, e := n.Peers[0], n.Peers[1], n.Peers[2], n.Peers[3], n.Peers[4]
	if a.Presence.MachineName != "lab-2" || a.Presence.Online == nil || *a.Presence.Online || !a.Presence.KeyExpired ||
		!a.Presence.KeyExpiry.IsZero() || a.Observed || a.Activity != protocol.ActivityUnknown {
		t.Fatal("offline and expired can coexist without a known expiry time or path")
	}
	if b.Presence.MachineName != "lab-3" || b.Presence.Online == nil || !*b.Presence.Online || b.Presence.KeyExpired ||
		b.Presence.KeyExpiry != time.Date(2099, 3, 1, 0, 0, 0, 0, time.UTC) || b.Activity != protocol.ActivityIdle {
		t.Fatal("an idle peer can be online with a future expiry")
	}
	if !c.Presence.KeyExpired || c.Presence.Online == nil || !*c.Presence.Online || c.Activity != protocol.ActivityUnknown ||
		c.Presence.MachineName != "lab" || d.Presence.MachineName != "lab" || d.Presence.Online != nil || d.Presence.KeyExpired {
		t.Fatal("inferred connectivity from expiry, activity or a shared name")
	}
	if e.Presence.MachineName != "" || e.Presence.Online == nil || *e.Presence.Online {
		t.Fatal("invalid labels must not erase explicit offline evidence")
	}
	body, err := json.Marshal(n)
	if err != nil || !strings.Contains(string(body), `"online":false`) {
		t.Fatal("explicit offline missing on wire")
	}
	for _, forbidden := range []string{"invalid", "hidden", "private", "192.0.2", "peer_dns_name"} {
		if strings.Contains(string(body), forbidden) {
			t.Fatalf("leaked %s", forbidden)
		}
	}
	legacy, err := ParseStatus([]byte(strings.Replace(raw, `"CurrentTailnet":{"MagicDNSSuffix":"group.invalid","MagicDNSEnabled":false}`, `"CurrentTailnet":null`, 1)), "tn")
	if err != nil || legacy.Presence.MachineName != "OS-Name" {
		t.Fatal("unrelated suffix must use safe host fallback")
	}
}

func TestPresenceBoundaries(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ dns, host, suffix, want string }{
		{"desk.network.invalid.", "old", "network.invalid.", "desk"},
		{"desk", "old", "", "desk"},
		{"desk.network.invalid.", "valid", "", "valid"},
		{"deep.desk.network.invalid.", "fallback", "network.invalid", "fallback"},
		{"desk.other.invalid.", "base", "network.invalid", "base"},
		{"desk.evilnetwork.invalid.", "-unsafe", "network.invalid", ""},
		{"bad..", "contains spaces", "", ""},
		{"", "persistent.example.invalid", "", ""},
		{"", strings.Repeat("a", 64), "", ""},
		{"", "obs_tok_private", "", ""},
		{"192.0.2.1", "desk", "network.invalid", "desk"},
	} {
		p := peer{DNSName: tc.dns, HostName: tc.host, KeyExpiry: now}
		got := p.presence(tc.suffix, now)
		if got.MachineName != tc.want || got.Online != nil || !got.KeyExpired {
			t.Errorf("unexpected name or status for %q", tc.dns)
		}
	}
}
