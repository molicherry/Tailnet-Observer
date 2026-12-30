package androidfull

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
)

type testPathStore struct {
	*routeFake
	values map[string][]byte
	fail   bool
}

func (f *testPathStore) loadPresets(path string) ([]byte, error) {
	if f.fail {
		return nil, os.ErrPermission
	}
	if f.values[path] == nil {
		return nil, os.ErrNotExist
	}
	return bytes.Clone(f.values[path]), nil
}
func (f *testPathStore) savePresets(path string, data []byte) error {
	if f.fail {
		return os.ErrPermission
	}
	f.values[path] = bytes.Clone(data)
	return nil
}

func TestAndroidPresetRebindsWithoutChangingProfileOrPath(t *testing.T) {
	c, f, v := pathApp(t)
	store := &testPathStore{routeFake: f, values: map[string][]byte{}}
	c.engine = store
	refs := c.pathMembers(f.s, true)
	f.policy.Paths = []fullpath.Path{{Peer: "srv", Mode: "manual", Reason: "connecting", Updated: time.Now().Unix(),
		Relays: []fullpath.Candidate{{ID: "offline", State: "connecting"}}}}
	a := action{Session: v.Session, Kind: "savePath", Name: "manual", Key: refs["srv"], Relays: []string{refs["offline"]}}
	for _, change := range []func(*action){
		func(b *action) { b.Enabled = true }, func(b *action) { b.Name = "auto" }, func(b *action) { b.Key = "srv" },
		func(b *action) { b.Relays = nil }, func(b *action) { b.Relays = []string{"offline"} }, func(b *action) { b.Session = "old" },
		func(b *action) { b.Kind = "clearPaths" },
	} {
		unsafe := a
		change(&unsafe)
		if perform(c, unsafe) == nil || len(store.values) > 0 {
			t.Fatal("stale or synthetic preset")
		}
	}
	if err := perform(c, a); err != nil || len(store.values) != 1 {
		t.Fatalf("failed save %v", err)
	}
	for k, data := range store.values {
		if !localPreferenceName.MatchString(filepath.Base(k)) || bytes.Contains(data, []byte("offline")) || bytes.Contains(data, []byte("public-demo")) {
			t.Fatal("stored addressable peer")
		}
	}
	f.policy.Paths = []fullpath.Path{}
	c.handle = "fresh-session"
	v = c.Refresh()
	refs = c.pathMembers(f.s, true)
	if len(v.Paths) != 0 || v.Presets == nil || len(v.Presets.Items) != 1 || v.Presets.Items[0].Peer != refs["srv"] || refs["srv"] == a.Key ||
		v.Presets.Items[0].Relays[0] != refs["offline"] || len(f.writes) > 0 || c.monitor != nil {
		t.Fatal("preset restored as live configuration")
	}
	b, e := json.Marshal(v.Presets)
	if e != nil || bytes.Contains(b, []byte("public-demo")) || bytes.Contains(b, []byte("100.64.")) || strings.Contains(string(b), a.Key) {
		t.Fatal("raw or stale reference")
	}
	opt := f.s.options["offline"]
	opt.PublicKey = "new-public-key"
	f.s.options["offline"] = opt
	v = c.Refresh()
	if v.Presets == nil || v.Presets.Hidden != 1 || len(v.Presets.Items) != 0 {
		t.Fatal("member drift displayed")
	}
	store.fail = true
	if next := c.Refresh(); next.Presets != nil || next.State != "connected" {
		t.Fatal("optional storage disabled connection")
	}
	store.fail = false
	if perform(c, action{Session: c.handle, Kind: "clearPaths"}) != nil || len(f.writes) != 0 {
		t.Fatal("forget changed current path")
	}
	v = c.Refresh()
	if v.Presets == nil || v.Presets.Hidden != 0 || len(v.Presets.Items) != 0 {
		t.Fatal("preset not cleared")
	}
}
