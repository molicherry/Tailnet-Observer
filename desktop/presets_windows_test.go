package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"tailscale.com/ipn"
	"tailscale.com/types/key"
)

type examplePresets struct {
	data   []byte
	writes int
	fail   bool
}

func (s *examplePresets) read(string) ([]byte, error) { return bytes.Clone(s.data), nil }
func (s *examplePresets) write(_ string, data []byte) error {
	if s.fail {
		return errControl
	}
	s.writes++
	s.data = bytes.Clone(data)
	return nil
}
func TestDesktopSavePresetDoesNotChangeCore(t *testing.T) {
	for _, tc := range []struct{ reason, want string }{
		{"ok", "path-saved"}, {"clear", "path-cleared"}, {"cancel", "cancelled"}, {"drift", "refresh"}, {"changed", "refresh"}, {"bad-handle", "unavailable"}, {"stale", "refresh"}, {"io", "path-store-error"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			d, local, rev := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
			f := &pathFixture{fakeLocal: local, paths: fullpath.Snapshot{Self: string(local.state.node), Paths: []fullpath.Path{
				{Peer: "private-peer", Mode: "auto", Reason: "waiting_peer", Updated: time.Now().Unix(), Relays: []fullpath.Candidate{{ID: "private-relay", State: "waiting_peer"}}},
			}}}
			f.state.user = "local-user"
			f.state.owner = 22
			f.state.surveyNetwork = "test-network"
			f.state.pathPeers = []pathMember{
				{id: "private-peer", name: "sample", pub: key.NewNode().Public(), ip: netip.MustParseAddr("100.64.0.1"), online: true},
				{id: "private-relay", name: "trusted", pub: key.NewNode().Public(), ip: netip.MustParseAddr("100.64.0.2"), online: true},
			}
			f.state.transport = &f.paths
			d.last.state = f.state
			f.state.pathPeers = slices.Clone(f.state.pathPeers)
			d.actions.read = func(context.Context) (controlState, controlAPI, error) { return f.state, f, nil }
			storage := &examplePresets{}
			d.pathPresets = storage
			panel := d.pathPanel(d.last, nil)
			if panel == nil || panel.Presets == nil || len(panel.Presets.Items) != 0 {
				t.Fatal("empty panel unavailable")
			}
			act := "path:save:" + panel.Devices[0].Key
			switch tc.reason {
			case "clear":
				b := desktopBook(f.state)
				raw, e := b.Save(nil, f.paths, "private-peer", time.Now())
				if e != nil {
					t.Fatal(e)
				}
				storage.data = raw
				act = "path:clear"
			case "cancel":
				f.reject = true
			case "drift":
				f.atPrompt = func() { f.state.pathPeers[1].pub = key.NewNode().Public() }
			case "changed":
				f.changed = true
			case "bad-handle":
				act = "path:save:private-peer"
			case "stale":
				rev = "old"
			case "io":
				storage.fail = true
			}
			if got := d.Control(act, rev); got != tc.want || f.writesPath != 0 {
				t.Fatalf("%s, writes=%d", got, f.writesPath)
			}
			if tc.reason != "ok" && tc.reason != "clear" {
				if storage.writes != 0 {
					t.Fatal("unconfirmed update")
				}
				return
			}
			ob := &observation{state: f.state}
			p := d.pathPanel(ob, nil)
			if storage.writes != 1 || p == nil || p.Presets == nil {
				t.Fatal("missing prefill")
			}
			if tc.reason == "clear" {
				if len(p.Presets.Items) != 0 {
					t.Fatal("still saved")
				}
				return
			}
			if len(p.Presets.Items) != 1 || p.Presets.Items[0].Peer != p.Devices[0].Key || p.Presets.Items[0].Relays[0] != p.Devices[1].Key {
				t.Fatal("wrong prefill")
			}
			raw, e := json.Marshal(p)
			if e != nil || bytes.Contains(raw, []byte("private-")) || bytes.Contains(raw, []byte("test-network")) || bytes.Contains(raw, []byte("100.64.")) {
				t.Fatal("exposed binding")
			}
		})
	}
}
func TestPathPresetsBoundToCurrentUserAndScope(t *testing.T) {
	key := strings.Repeat("a", 64)
	raw := []byte("example private draft")
	box, err := protectPresets(key, raw, true)
	if err != nil || bytes.Contains(box, raw) {
		t.Fatal("user sealing failed")
	}
	v, err := protectPresets(key, box, false)
	if err != nil || !bytes.Equal(v, raw) {
		t.Fatal("round trip failed")
	}
	if _, e := protectPresets(strings.Repeat("b", 64), box, false); e == nil {
		t.Fatal("wrong scope")
	}
	box[len(box)/2] ^= 1
	if _, e := protectPresets(key, box, false); e == nil {
		t.Fatal("corruption")
	}
}
