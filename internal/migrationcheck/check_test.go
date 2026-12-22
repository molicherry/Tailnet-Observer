package migrationcheck

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestPinnedVersions(t *testing.T) {
	for _, tc := range []struct {
		stamp          string
		linux, windows bool
	}{
		{"1.104.7", true, true},
		{"1.106.4-tabcdef0-g123abcd", true, true},
		{"1.106.5", false, true},
		{"1.106.6-tabcd123", false, true},
		{"1.106.6-1-tabcd123-gabcde12", false, false},
		{"1.106.7", false, false},
		{"1.105.9", false, false},
		{"1.100.0-dev", false, false},
		{"1.106.04", false, false},
		{"1.106.4\n", false, false},
		{"", false, false},
	} {
		if NativeVersionFor("windows", tc.stamp) != tc.windows || NativeVersionFor("linux", tc.stamp) != tc.linux {
			t.Fatal("changed migration acceptance", tc.stamp)
		}
	}
}

func TestSessionEvidence(t *testing.T) {
	when := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	if CheckStatus(Status{}, when) != Backend|Tunnel|Map|Node|Network || CheckPreferences(Preferences{}) != Login|Filter {
		t.Fatal("missing evidence")
	}
	var s Status
	if err := json.Unmarshal([]byte(`{"BackendState":"Running","TUN":true,"Self":{"ID":"test-node","InNetworkMap":true},"CurrentTailnet":{"StableID":"test-net"}}`), &s); err != nil {
		t.Fatal(err)
	}
	if CheckStatus(s, when) != 0 {
		t.Fatal("valid status")
	}
	s.Self.KeyExpiry = &when
	if CheckStatus(s, when) != Expired || CheckStatus(s, when.Add(-time.Nanosecond)) != 0 {
		t.Fatal("expiry boundary")
	}
	s.Self.Expired, s.Self.KeyExpiry = true, nil
	s.Self.ID, s.CurrentTailnet.StableID = "", "not valid"
	if CheckStatus(s, when) != Expired|Node|Network {
		t.Fatal("invalid identity or explicit expiry")
	}
}

func TestPreferenceIssuesAreIndependent(t *testing.T) {
	var p Preferences
	const raw = `{"ControlURL":"https://controller.example.invalid","ExitNodeIP":"marker","ExitNodeAllowLANAccess":true,"OperatorUser":"marker","RunWebClient":true,"RemoteConfig":true,"AdvertiseRoutes":["marker"],"AdvertiseTags":["marker"],"AdvertiseServices":[1],"DriveShares":[{"private":"marker"}],"AppConnector":{"Advertise":true},"RelayServerPort":0}`
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	if CheckPreferences(p) != RoleIssues|Control|Login {
		t.Fatal("not all unsupported settings were represented")
	}
	b, err := json.Marshal(p.DriveShares)
	if err != nil || strings.Contains(string(b), "marker") {
		t.Fatal("opaque item retained content")
	}
	p = Preferences{WantRunning: true, NetfilterMode: 2, ForceDaemon: false}
	if CheckPreferences(p) != 0 {
		t.Fatal("unexpected role")
	}
	p.AutoExitNode, p.NoSNAT, p.LoggedOut = "marker", true, true
	if CheckPreferences(p) != Login|Exit|Filter {
		t.Fatal("incomplete preference mask")
	}
}

func TestAddressEvidence(t *testing.T) {
	v4 := netip.MustParseAddr("100.64.0.23")
	v6 := netip.MustParseAddr("fd7a:115c:a1e0::23")
	both := []netip.Addr{v4, v6}
	for _, tc := range []struct {
		assigned, seen []netip.Addr
		want           Issues
	}{
		{nil, both, NoAddress},
		{both, nil, MissingIPv4 | MissingIPv6},
		{both, both[1:], MissingIPv4},
		{both, both[:1], MissingIPv6},
		{both, []netip.Addr{v6, v4}, 0},
		{both[:1], both, 0},
		{both[1:], both, 0},
		{[]netip.Addr{netip.Addr{}, netip.MustParseAddr("192.0.2.7"), v6}, both[:1], InvalidAddress | MissingIPv6},
	} {
		if got := CheckAddresses(tc.assigned, tc.seen); got != tc.want {
			t.Fatalf("got %d, expected %d", got, tc.want)
		}
	}
}
