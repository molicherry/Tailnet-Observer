package roundtrip

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"tailscale.com/ipn"
	"tailscale.com/ipn/store"
	"tailscale.com/types/logger"
	"tailscale.com/types/persist"
)

const file = "observer-synthetic-state.json"
const profile = "profile-0001"

func openFixture(t *testing.T) ipn.StateStore {
	t.Helper()
	s, err := store.NewFileStore(logger.Discard, file)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func metadata(t *testing.T) map[ipn.StateKey][]byte {
	t.Helper()
	profiles, err := json.Marshal(map[ipn.ProfileID]ipn.LoginProfile{
		"0001": {ID: "0001", Key: profile, NodeID: "synthetic-device", Name: "test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return map[ipn.StateKey][]byte{
		ipn.MachineKeyStateKey:     []byte("opaque-placeholder"),
		ipn.CurrentProfileStateKey: []byte(profile),
		ipn.ServerModeStartKey:     []byte(profile),
		ipn.KnownProfilesStateKey:  profiles,
		"unrelated-synthetic-key":  {1, 2, 3},
	}
}

func TestSeed(t *testing.T) {
	if _, err := os.Lstat(file); !os.IsNotExist(err) {
		t.Fatal("expected empty temporary directory")
	}
	s := openFixture(t)
	for k, value := range metadata(t) {
		if err := s.WriteState(k, value); err != nil {
			t.Fatal(err)
		}
	}
	p := ipn.NewPrefs()
	p.WantRunning, p.ForceDaemon, p.RouteAll = true, true, true
	p.Persist = &persist.Persist{NodeID: "synthetic-device"}
	if err := s.WriteState(profile, p.ToBytes()); err != nil {
		t.Fatal(err)
	}
}

func step(t *testing.T, from, to string) {
	t.Helper()
	s := openFixture(t)
	for k, want := range metadata(t) {
		got, err := s.ReadState(k)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal("metadata mismatch")
		}
	}
	b, err := s.ReadState(profile)
	p := new(ipn.Prefs)
	if err != nil || ipn.PrefsFromBytes(b, p) != nil || !p.ForceDaemon || !p.WantRunning || !p.RouteAll ||
		!p.CorpDNS || p.LoggedOut || p.Persist == nil || p.Persist.NodeID != "synthetic-device" || p.ProfileName != from {
		t.Fatal("preferences failed round trip")
	}
	if to != "" {
		p.ProfileName = to
		if err := s.WriteState(profile, p.ToBytes()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCandidate(t *testing.T) { step(t, "", "candidate") }
func TestRestore(t *testing.T)   { step(t, "candidate", "restored") }
func TestReadBack(t *testing.T)  { step(t, "restored", "") }
