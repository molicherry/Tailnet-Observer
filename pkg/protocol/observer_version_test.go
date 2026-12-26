package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestObserverVersionIsBoundedDisplayMetadata(t *testing.T) {
	for _, v := range []string{"24e", "105c", "v0.2.7", "v1.2.3-alpha.4", "v2.0.3-beta.1", "v1.2.3-rc.9999"} {
		if ReportedVersion([]string{v}) != v || ReportedVersion([]string{v, v}) != "" {
			t.Fatalf("bad single-value decision for %s", v)
		}
	}
	for _, v := range []string{"", "24e\n", " 24e", "24e, 24f", "024f", "v1.0.1+build", "v01.0.0", "v2.0.0-rc.0", "host", strings.Repeat("1", 48)} {
		if ValidObserverVersion(v) || ReportedVersion([]string{v}) != "" {
			t.Fatal("accepted an invalid or ambiguous version")
		}
	}
	var ack BatchAck
	if err := json.Unmarshal([]byte(`{"server_version":"24e","ServerVersion":"24e","RelaysV1":true}`), &ack); err != nil || ack.ServerVersion != "" || ack.RelaysV1 {
		t.Fatal("a JSON response body cannot substitute private capability headers")
	}
}

func TestRelayNamesScopedToObservedPath(t *testing.T) {
	for _, tc := range []struct {
		path  PathType
		name  string
		valid bool
	}{
		{PathTypeDirectIPv4, "", true}, {PathTypeDERP, "lab/lab-2", true}, {PathTypeDERP, "3d", true},
		{PathTypePeerRelay, "hop-1", true}, {PathTypePeerRelay, "lab/hop", false},
		{PathTypeDirectIPv6, "hop", false}, {PathTypeUnknown, "hop", false}, {PathTypeMixed, "node", false},
		{PathTypeDERP, "lab/hop.invalid", false}, {PathTypeDERP, "test@lab", false},
		{PathTypeDERP, "lab/tskey-test", false}, {PathTypeDERP, "10.0.0.1", false},
		{PathTypeDERP, "/a", false}, {PathTypeDERP, "zone/", false}, {PathTypeDERP, "a/b/c", false},
		{PathTypeDERP, strings.Repeat("z", 17) + "/node", false}, {PathTypePeerRelay, strings.Repeat("a", 64), false},
	} {
		if tc.path.ValidRelayName(tc.name) != tc.valid {
			t.Errorf("bad relay name decision for %s %q", tc.path, tc.name)
		}
	}
}
