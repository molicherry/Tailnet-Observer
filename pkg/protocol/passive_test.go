package protocol

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPassiveWireRejectsInvalidEvidence(t *testing.T) {
	for _, raw := range []string{
		`{"positions":10,"missing":1}`,
		`{"since_ns":3,"positions":10}`,
		`{"since_ns":0,"positions":1,"missing":2}`,
		`{"since_ns":0,"positions":1,"missing":0,"peer":"unsafe"}`,
		`{"since_ns":1,"positions":1,"missing":0,"rtt_us":[0],"path":"direct_ipv4"}`,
		`{"since_ns":0,"positions":0,"missing":0}`,
		`{"since_ns":0,"positions":0,"missing":0,"rtt_us":[1],"path":"derp"}`,
	} {
		var p PassiveInterval
		if json.Unmarshal([]byte(raw), &p) == nil {
			t.Fatal("invalid interval accepted", raw)
		}
	}

	for _, fields := range []string{
		`"since_ns":-1,"positions":10,"missing":1`,
		`"since_ns":1,"positions":4294967296,"missing":1`,
		`"since_ns":1,"positions":10,"missing":null`,
		`"since_ns":1,"positions":10,"missing":1,"limited":true`,
		`"since_ns":1,"positions":10,"missing":1,"path":"peer_relay"`,
		`"since_ns":1,"positions":10,"missing":1,"rtt_us":[10000001],"path":"direct_ipv6"`,
		`"since_ns":1,"positions":10,"missing":1,"rtt_us":[` + strings.Repeat("1,", MaxPassiveRTT) + `1],"path":"direct_ipv4"`,
		`"since_ns":1,"positions":10,"missing":1` + strings.Repeat(" ", 2048),
	} {
		p := PassiveInterval{Positions: 99}
		if json.Unmarshal([]byte("{"+fields+"}"), &p) == nil || p.Positions != 99 {
			t.Fatal("malformed or excessive evidence accepted")
		}
	}
}

func TestPassiveIntervalBoundariesAndWire(t *testing.T) {
	for _, p := range []PassiveInterval{
		{Positions: 50},
		{SinceNS: 1, Positions: math.MaxUint32, Missing: math.MaxUint32},
		{Path: PathTypeDirectIPv6, RTTUS: []uint32{1, 10000000}},
		{Path: PathTypeDirectIPv4, RTTUS: []uint32{13228}, Limited: true},
		{Path: PathTypePeerRelay, RTTUS: []uint32{5000, 5000}, Positions: 1},
	} {
		if !p.Valid() || p.EndsAt(p.SinceNS) || p.EndsAt(p.SinceNS-1) || p.EndsAt(p.SinceNS+int64(time.Minute)) ||
			!p.EndsAt(p.SinceNS+int64(time.Minute)-1) {
			t.Fatalf("interval bounds %+v", p)
		}
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var decoded PassiveInterval
		if json.Unmarshal(raw, &decoded) != nil || !reflect.DeepEqual(decoded, p) {
			t.Fatal("passive round trip failed")
		}
	}
	if ValidHeartbeats(PathTypeDirectIPv4, nil) || (PassiveInterval{SinceNS: -1}).EndsAt(1) {
		t.Fatal("invalid baseline")
	}
}

func TestPassiveOmittedForLegacyReaders(t *testing.T) {
	for _, v := range []any{CorePeer{}, BatchAck{}} {
		raw, err := json.Marshal(v)
		if err != nil || bytes.Contains(raw, []byte("passive")) {
			t.Fatal("legacy shape changed")
		}
	}
	var ack BatchAck
	if json.Unmarshal([]byte(`{"report_seconds":30}`), &ack) != nil || ack.PassiveV1 {
		t.Fatal("legacy receipt enabled extension")
	}
	if json.Unmarshal([]byte(`{"passive_v1":true}`), &ack) != nil || !ack.PassiveV1 {
		t.Fatal("current receipt not recognized")
	}
}
