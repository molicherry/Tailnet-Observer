package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
)

func TestLinuxPresetCommandsBindShownDevicesAndPolicy(t *testing.T) {
	st, peer, relay := pathFixture()
	st.Self.UserID = 3
	now := time.Now()
	refs, stamp := pathMap(st, now)
	s := fullpath.Snapshot{Self: string(st.Self.ID), Paths: []fullpath.Path{
		{Peer: string(peer.ID), Mode: "auto", Updated: now.Unix(), Reason: "connecting", Relays: []fullpath.Candidate{{ID: string(relay.ID), State: "connecting"}}},
	}}
	for _, in := range []string{"preset save " + exampleIP, "preset-window " + stamp + " " + exampleIP + " auto " + demoRelay, "preset clear", "preset-window " + stamp + " clear"} {
		a, e := parse(strings.Fields(in))
		if e != nil {
			t.Fatal(in, e)
		}
		book, id, e := presetCommand(a, st, s, now)
		if e != nil || book == nil {
			t.Fatal(in, e)
		}
		if strings.HasSuffix(in, "clear") {
			if id != "" {
				t.Fatal("clear mapped to choice")
			}
			continue
		}
		raw, e := book.Save(nil, s, id, now)
		if e != nil {
			t.Fatal(e)
		}
		list, e := book.List(raw, refs, now)
		if e != nil || len(list.Items) != 1 || list.Items[0].Peer != exampleIP || list.Items[0].Relays[0] != demoRelay {
			t.Fatal("wrong suggestion")
		}
		var out bytes.Buffer
		if showPaths(&out, &transportPanel{Presets: list}, nil) != nil || !strings.Contains(out.String(), "path "+exampleIP+" auto "+demoRelay) ||
			!strings.Contains(out.String(), "未自动应用") || strings.Contains(out.String(), string(peer.ID)) {
			t.Fatal("CLI display")
		}
	}
	for _, in := range []string{"preset save", "preset clear x", "preset save 127.0.0.1", "preset save example.invalid", "preset-window - clear", "preset-window " + stamp + " " + exampleIP + " off", "preset-window " + stamp + " " + exampleIP + " auto " + exampleIP} {
		if _, e := parse(strings.Fields(in)); e == nil {
			t.Fatal("accepted", in)
		}
	}
	for _, in := range []string{"preset-window " + strings.Repeat("0", 32) + " clear", "preset-window " + stamp + " " + exampleIP + " manual " + demoRelay} {
		a, e := parse(strings.Fields(in))
		if e != nil {
			t.Fatal(in, e)
		}
		if _, _, e := presetCommand(a, st, s, now); e == nil {
			t.Fatal("stale command")
		}
	}
}
