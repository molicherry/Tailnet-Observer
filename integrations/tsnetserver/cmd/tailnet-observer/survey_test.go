package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
)

func TestSurveyRequiresExplicitLocalChoice(t *testing.T) {
	for _, s := range []string{
		"survey", "survey --confirm", "survey " + exampleIP,
		"survey --confirm 127.0.0.1", "survey --confirm https://example.invalid",
		"survey --confirm " + exampleIP + ":33433", "survey --confirm " + exampleIP + " " + exampleIP,
		"survey --confirm 100.64.1.1 100.64.1.2 100.64.1.3",
		"survey --confirm fd7a:115c:a1e0::1", "survey --confirm 169.254.1.1", "survey --confirm 100.100.100.100", "survey --confirm 100.115.92.3",
	} {
		if _, err := parse(strings.Fields(s)); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
	a, err := parse([]string{"survey", "--confirm", exampleIP})
	if err != nil || a.readonly() {
		t.Fatal(a, err)
	}
	before, _ := fixture()
	after, peer := fixture()
	p, err := surveyPlan(a, before, after, time.Now())
	if err != nil || !p.Valid() || len(p.Sites) != 1 || p.Sites[0].Node != string(peer.ID) || p.Sites[0].IPv4.String() != exampleIP {
		t.Fatal(p, err)
	}
	for _, mutate := range []func(){
		func() { peer.ID = "reassigned" }, func() { peer.Online = false }, func() { peer.Expired = true },
		func() { after.TUN = false }, func() { after.HaveNodeKey = false }, func() { after.CurrentTailnet.StableID = "other-network" },
		func() { after.Self.ID = "other-self" }, func() { after.Peer = nil }, func() { peer.TailscaleIPs = after.Self.TailscaleIPs },
	} {
		after, peer = fixture()
		mutate()
		if _, e := surveyPlan(a, before, after, time.Now()); e == nil {
			t.Fatal("accepted changed candidate")
		}
	}
}

func TestSurveyDisplayContainsOnlyMeasuredValues(t *testing.T) {
	r := relaysurvey.Refused("partial")
	r.Sites = []relaysurvey.Observation{
		{Position: 1, Outcome: relaysurvey.Complete, Attempts: 3, BelowResolution: 1, Samples: []time.Duration{time.Millisecond, 2 * time.Millisecond}},
		{Position: 2, Outcome: relaysurvey.Timeout, Attempts: 1, Samples: []time.Duration{}},
	}
	var out bytes.Buffer
	if e := showSurvey(&out, r); e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"候选 1", "已核实 3", "1ms", "2ms", "低于计时精度", "候选 2", "超时", "已核实 0", "单机往返 —", "未调整选路"} {
		if !strings.Contains(out.String(), s) {
			t.Fatal(s, out.String())
		}
	}
	for _, s := range []string{"0ms", "0%", "100%", exampleIP, "other-demo", "private-placeholder"} {
		if strings.Contains(out.String(), s) {
			t.Fatal(s, out.String())
		}
	}
}

func TestPairRecordsAreLocalAndUnlinkableAcrossRuns(t *testing.T) {
	const code = "0123456789abcdef0123456789abcdef"
	st, peer := fixture()
	r := relaysurvey.Refused(relaysurvey.Complete)
	r.Sites = []relaysurvey.Observation{{Position: 1, Outcome: relaysurvey.Complete, Attempts: 3, Samples: []time.Duration{2, 3, 4}}}
	emit := func(id string) relaysurvey.Comparison {
		args := []string{"survey", "--confirm"}
		if id != "" {
			args = append(args, pairFlag+id)
		}
		a, e := parse(append(args, exampleIP))
		if e != nil {
			t.Fatal(e)
		}
		p, e := surveyPlan(a, st, st, time.Now())
		if e != nil {
			t.Fatal(e)
		}
		var b bytes.Buffer
		if e = shareSurvey(&b, a, p, r); e != nil {
			t.Fatal(e)
		}
		if id == "" {
			if b.Len() != 0 {
				t.Fatal("unexpected export")
			}
			return relaysurvey.Comparison{}
		}
		for _, s := range []string{exampleIP, id, p.Network, p.Self, string(peer.ID), "private-placeholder"} {
			if strings.Contains(b.String(), s) {
				t.Fatal("raw identifier")
			}
		}
		_, record, ok := strings.Cut(b.String(), "\n")
		var v relaysurvey.Comparison
		if !ok || json.Unmarshal([]byte(record), &v) != nil || len(v.Group) != 32 || len(v.Origin) != 32 || len(v.Relays) != 1 || v.Origin == v.Relays[0] {
			t.Fatal("invalid export")
		}
		return v
	}
	emit("")
	first := emit(code)
	st.Self.ID = "second"
	second := emit(code)
	if first.Group != second.Group || first.Origin == second.Origin || first.Relays[0] != second.Relays[0] {
		t.Fatal("mismatched site")
	}
	for _, v := range []relaysurvey.Comparison{emit("1123456789abcdef0123456789abcdef"), func() relaysurvey.Comparison { st.CurrentTailnet.StableID = "other"; return emit(code) }()} {
		if v.Group == second.Group || v.Origin == second.Origin || v.Relays[0] == second.Relays[0] {
			t.Fatal("correlation outside scope")
		}
	}
	for _, bad := range []string{"", "abcd", strings.ToUpper(code), strings.Repeat("0", 32), strings.Repeat("q", 32)} {
		if _, e := parse([]string{"survey", "--confirm", pairFlag + bad, exampleIP}); e == nil {
			t.Fatal("invalid code")
		}
	}
}
