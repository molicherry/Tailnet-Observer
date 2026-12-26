package androidfull

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/internal/enroll"
	"github.com/molicherry/Tailnet-Observer/internal/lite"
)

func TestExplicitGrantRenewalDoesNotAdoptOldQueue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "credential")
	initial, fresh, renewed, err := openGrant(nil, os.ErrNotExist, true)
	if err != nil || !fresh || renewed || len(initial) != 32 {
		t.Fatal("invalid initial grant")
	}
	old := bytes.Clone(initial)
	restored, fresh, renewed, err := openGrant(initial, nil, false)
	if err != nil || fresh || renewed || !bytes.Equal(old, restored) {
		t.Fatal("existing grant lost")
	}
	target, err := targetFor(fakeStatus(t), "100.64.0.1")
	if err != nil {
		t.Fatal(err)
	}
	_, ns := target.namespace(string(old))
	legacy := grantQueue(dir, ns, false)
	if legacy != filepath.Join(dir, "pending.sqlite") {
		t.Fatal("legacy queue moved")
	}
	if _, _, _, err := openGrant([]byte(retiredCredential), nil, false); !errors.Is(err, enroll.ErrDenied) {
		t.Fatal("re-issued without an explicit user action")
	}
	seen := map[string]bool{legacy: true}
	for range 2 {
		key, fresh, renewed, err := openGrant([]byte(retiredCredential), nil, true)
		if err != nil || !fresh || !renewed || bytes.Equal(key, old) {
			t.Fatal("no fresh credential after explicit request")
		}
		if err := storeGrant(path, key, true); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		decoded, fresh, renewed, err := openGrant(raw, err, false)
		if err != nil || fresh || !renewed || !bytes.Equal(decoded, key) {
			t.Fatal("new credential cannot resume")
		}
		_, newNS := target.namespace(string(decoded))
		next := grantQueue(dir, newNS, renewed)
		if seen[next] || filepath.Dir(next) != dir {
			t.Fatal("reused another grant's outbox")
		}
		seen[next] = true
	}
	for _, raw := range [][]byte{nil, []byte("reissued-v1:"), make([]byte, 31), make([]byte, 33), make([]byte, len(renewedCredential)+32)} {
		if _, _, _, err := openGrant(raw, nil, true); err == nil {
			t.Fatal("replaced corrupt credential")
		}
	}
	if _, _, _, err := openGrant(nil, os.ErrPermission, true); err == nil {
		t.Fatal("replaced unreadable credential")
	}
}

func TestRejectionStopsSamplingAndAutomaticReporting(t *testing.T) {
	for _, tc := range []struct {
		cause error
		state string
	}{
		{enroll.ErrDenied, "denied"}, {lite.ErrAuthorizationRejected, "denied"}, {lite.ErrDeliveryRejected, "rejected"},
	} {
		root := t.TempDir()
		s := fakeStatus(t)
		target, err := targetFor(s, "100.64.0.1")
		if err != nil {
			t.Fatal(err)
		}
		m := &monitor{target: target, sampling: &sampling{focus: []string{"another"}}}
		m.sampling.permit(true)
		dir := filepath.Join(root, target.key())
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "credential")
		key, _, _, err := openGrant(nil, os.ErrNotExist, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := storeGrant(path, key, false); err != nil {
			t.Fatal(err)
		}
		enabled := filepath.Join(root, "enabled.json")
		if err := atomicFile(enabled, []byte("{}")); err != nil {
			t.Fatal(err)
		}
		state := m.rejected(root, tc.cause)
		if state != tc.state || m.sampling.ready.Load() {
			t.Fatal("still sampling after refusal", state)
		}
		if _, err := os.Stat(enabled); !os.IsNotExist(err) {
			t.Fatal("still set to auto-report")
		}
		raw, err := os.ReadFile(path)
		if err != nil || (state == "denied" && string(raw) != retiredCredential) || (state == "rejected" && !bytes.Equal(key, raw)) {
			t.Fatal("incorrectly classified grant")
		}
		m.current.Store(&Report{State: state})
		c := &Client{session: s.identity, monitor: m, attached: 1, plan: Plan{ID: 1}}
		var v View
		c.probeView(s, &v)
		if len(v.Probes) != 0 || c.selectProbes(s, action{Kind: "passive"}) == nil {
			t.Fatal("stale action restarted a rejected session")
		}
	}
}
