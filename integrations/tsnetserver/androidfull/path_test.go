package androidfull

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
)

type routeFake struct {
	*fakeCore
	policy fullpath.Snapshot
	writes []fullpath.Change
}

func (f *routeFake) paths(context.Context, string) (fullpath.Snapshot, error) { return f.policy, nil }
func (f *routeFake) setPath(_ context.Context, change fullpath.Change) error {
	f.writes = append(f.writes, change)
	return nil
}
func pathApp(t *testing.T) (*Client, *routeFake, View) {
	t.Helper()
	raw := strings.Replace(synthetic, `"ID":"offline"`, `"ID":"offline","InNetworkMap":true,"PublicKey":"public-demo-relay"`, 1)
	raw = strings.Replace(raw, `"Online":false`, `"Online":true`, 1)
	raw = strings.Replace(raw, `"ID":"srv"`, `"ID":"srv","InNetworkMap":true,"PublicKey":"public-demo-peer"`, 1)
	s, err := parseStatus([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	f := &routeFake{fakeCore: &fakeCore{s: s, f: sampleFrame()}, policy: fullpath.Snapshot{Self: s.Self, Paths: []fullpath.Path{}}}
	c := &Client{ctx: t.Context(), online: true, device: NewDevice(), root: t.TempDir(), engine: f}
	first := c.Refresh()
	if first.Plan == nil || first.State != "attach" {
		t.Fatal("missing VPN plan")
	}
	c.attached = first.Plan.ID
	return c, f, c.Refresh()
}

func TestAndroidPrivatePathWithoutReporting(t *testing.T) {
	c, f, v := pathApp(t)
	refs := c.pathMembers(f.s, true)
	peer, relay := refs["srv"], refs["offline"]
	if len(peer) != 32 || len(relay) != 32 || peer == relay || v.State != "connected" || c.monitor != nil {
		t.Fatal("missing independent path handles")
	}
	for _, p := range v.Peers {
		if p.PathKey != refs[p.id] {
			t.Fatal("unbound peer")
		}
	}
	for _, mode := range []string{"auto", "manual", "assist", "off"} {
		a := action{Session: v.Session, Kind: "path", Key: peer, Name: mode}
		if mode != "off" {
			a.Relays = []string{relay}
		}
		if perform(c, a) != nil {
			t.Error(mode)
		}
	}
	if len(f.writes) != 4 || f.writes[0].Self != f.s.Self || f.writes[0].Peer != "srv" || f.writes[0].Relays[0] != "offline" || c.monitor != nil {
		t.Fatal("unexpected request or collector change")
	}
	f.policy.Paths = []fullpath.Path{{Mode: "manual", Peer: "srv", Reason: "connecting", Updated: time.Now().Unix(), Relays: []fullpath.Candidate{{ID: "offline", State: "connecting"}}}}
	result := c.Refresh()
	data, err := json.Marshal(result)
	if err != nil || len(result.Paths) != 1 || result.Paths[0].Peer != peer || result.Paths[0].Relays[0].ID != relay || bytes.Contains(data, []byte("public-demo-")) || bytes.Contains(data, []byte(`"srv"`)) {
		t.Fatal("unresolved ID or exposed public material")
	}
}
func TestAndroidPathDecisionLocalOnly(t *testing.T) {
	c, f, _ := pathApp(t)
	loss := 100.0
	f.policy.Paths = []fullpath.Path{{Mode: "auto", Peer: "srv", Reason: "sampling", Updated: time.Now().Unix(),
		Progress: &fullpath.Progress{}, Direct: fullpath.Quality{Sent: 1, Loss: &loss}, Relays: []fullpath.Candidate{{ID: "offline", State: "connecting"}}}}
	v := c.Refresh()
	b, err := json.Marshal(v)
	if err != nil || len(v.Paths) != 1 || v.Paths[0].Hints == nil || v.Paths[0].Hints.Direct != "1 次超时 · 采样 1/6 轮" ||
		len(f.writes) != 0 || c.monitor != nil || bytes.Contains(b, []byte(`"progress":`)) || bytes.Contains(b, []byte(`"srv"`)) {
		t.Fatal("invalid local explanation or implicit change")
	}
}

func TestAndroidPrivatePathRejectsStaleOrUnsafeChoice(t *testing.T) {
	c, f, v := pathApp(t)
	refs := c.pathMembers(f.s, true)
	a := action{Session: v.Session, Kind: "path", Key: refs["srv"], Name: "manual", Relays: []string{refs["offline"]}}
	for _, test := range []struct {
		key, mode string
		relays    []string
	}{
		{"srv", "auto", a.Relays}, {a.Key, "multiple", a.Relays}, {a.Key, "manual", []string{a.Key}},
		{a.Key, "off", a.Relays}, {a.Key, "assist", nil}, {a.Key, "auto", []string{a.Relays[0], a.Relays[0]}},
		{a.Key, "auto", []string{"100.64.0.7"}},
	} {
		if perform(c, action{Session: v.Session, Kind: "path", Key: test.key, Name: test.mode, Relays: test.relays}) == nil {
			t.Error("unsafe action")
		}
	}
	c.prefs.Shield = true
	if perform(c, a) == nil {
		t.Error("blocked incoming")
	}
	c.prefs.Shield = false
	for _, p := range f.s.node.Peers {
		if p.PeerNodeID == "offline" {
			*p.Presence.Online = false
		}
	}
	if perform(c, a) == nil {
		t.Error("offline relay")
	}
	for _, p := range f.s.node.Peers {
		if p.PeerNodeID == "offline" {
			*p.Presence.Online = true
		}
	}
	o := f.s.options["offline"]
	o.PublicKey = "replaced"
	f.s.options["offline"] = o
	if perform(c, a) == nil {
		t.Error("changed map")
	}
	c.handle = "new-session"
	if perform(c, a) == nil || len(f.writes) != 0 {
		t.Error("stale session")
	}
}
