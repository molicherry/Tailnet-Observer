package windowsfull

import (
	"bytes"
	"net/netip"
	"slices"
	"testing"
)

func TestSurveyGrantIsCanonicalAndDisjoint(t *testing.T) {
	sites := []SurveySite{
		{Peer: "first", Address: netip.MustParseAddr("100.64.22.2"), Witness: [32]byte{1}},
		{Peer: "second", Address: netip.MustParseAddr("100.64.22.3"), Witness: [32]byte{2}},
	}
	g := SurveyGrant{Binding: MonitorHello{'T', 'O', 'F', '1', 7}, Network: "example-network"}
	for n := 1; n <= len(sites); n++ {
		g.Sites = sites[:n]
		p, e := g.Frame()
		if e != nil || len(p) != SurveyGrantSize {
			t.Fatal(e)
		}
		out, e := ReadSurveyGrant(bytes.NewReader(p))
		if e != nil || out.Binding != g.Binding || out.Network != g.Network || !slices.Equal(out.Sites, g.Sites) {
			t.Fatal("changed grant")
		}
		if _, e := ReadPacketGrant(bytes.NewReader(p)); e == nil {
			t.Fatal("wire confusion with packet grant")
		}
		if _, _, _, e := ReadMonitorSession(bytes.NewReader(p)); e == nil {
			t.Fatal("opened monitor")
		}
		for i := range p {
			if _, e := ReadSurveyGrant(bytes.NewReader(p[:i])); e == nil {
				t.Fatal("truncation", i)
			}
		}
		for _, mutate := range []func([]byte){
			func(b []byte) { copy(b, "TOQ1") }, func(b []byte) { copy(b, "TOF1") }, func(b []byte) { copy(b, "TOS2") },
			func(b []byte) { clear(b[4:36]) }, func(b []byte) { clear(b[36:164]) }, func(b []byte) { b[36] = '.' },
			func(b []byte) { b[164] = 0 }, func(b []byte) { b[164] = 3 }, func(b []byte) { b[164] = 3 - byte(n) },
			func(b []byte) { b[surveyHeader+10] = 'X' }, func(b []byte) { b[surveyHeader+128] = 127 },
			func(b []byte) { clear(b[surveyHeader+132 : surveyHeader+surveySiteSize]) },
		} {
			raw := bytes.Clone(p)
			mutate(raw)
			if _, e := ReadSurveyGrant(bytes.NewReader(raw)); e == nil {
				t.Fatal("corrupt frame")
			}
		}
	}
	for _, f := range []func(*SurveyGrant){
		func(v *SurveyGrant) { v.Sites = nil }, func(v *SurveyGrant) { v.Sites = append(v.Sites, v.Sites[0]) },
		func(v *SurveyGrant) { v.Sites[1].Address = v.Sites[0].Address }, func(v *SurveyGrant) { v.Sites[1].Peer = v.Sites[0].Peer },
		func(v *SurveyGrant) { v.Sites[1].Witness = v.Sites[0].Witness }, func(v *SurveyGrant) { v.Sites[0].Address = netip.MustParseAddr("::ffff:100.64.1.2") },
		func(v *SurveyGrant) { v.Sites[1].Address = netip.MustParseAddr("198.18.0.1") }, func(v *SurveyGrant) { v.Binding[3] = '2' },
	} {
		copyGrant := g
		copyGrant.Sites = slices.Clone(g.Sites)
		f(&copyGrant)
		if _, err := copyGrant.Frame(); err == nil {
			t.Fatal("bad grant")
		}
	}
}
