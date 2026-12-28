package fullpath

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"
)

func measured(sent, replies int, rtt, jitter float64) Quality {
	q := Quality{Sent: sent, Replies: replies}
	if sent > 0 {
		loss := 100 * float64(sent-replies) / float64(sent)
		q.Loss = &loss
	}
	if replies > 0 {
		q.RTT = &rtt
	}
	if replies > 1 && jitter >= 0 {
		q.Jitter = &jitter
	}
	return q
}
func pendingPath() Snapshot {
	s := fixture()
	p := &s.Paths[0]
	p.Relay = ""
	p.Mode = "auto"
	p.Reason = "checking_relay"
	p.Direct = measured(10, 9, 148, 25)
	p.Relays = append(p.Relays, Candidate{ID: "second", State: "ready", Quality: measured(10, 10, 721, 165)})
	p.Progress = &Progress{Target: 1, Votes: 2, Need: 3, Slow: 4, Jumps: 3, Eligible: 1}
	return s
}
func TestLocalDecisionHints(t *testing.T) {
	s := pendingPath()
	for _, legacy := range []bool{false, true} {
		if legacy {
			s.Paths[0].Progress = nil
		}
		do := func(r *http.Request) (*http.Response, error) {
			if h := r.Header.Get("X-Observer-Decision"); (h == "1") != (r.Method == http.MethodGet) {
				t.Fatal("read negotiation leaked into change")
			}
			b, err := json.Marshal(s)
			if err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
		}
		got, err := Read(t.Context(), do, "self")
		if err != nil {
			t.Fatal(err)
		}
		rows, ok := got.Refs(map[string]string{"destination": "A", "trusted": "B", "second": "C"})
		if !ok || len(rows) != 1 {
			t.Fatal("projection")
		}
		h := rows[0].Hints
		if (h == nil) != legacy || rows[0].Progress != nil || (got.Paths[0].Progress == nil) != legacy {
			t.Fatal("wrong generation or modified snapshot")
		}
		if h != nil && (h.Direct != "1 次超时 · 4 次高延迟 · 3 次大幅波动 · 238.0 分" ||
			h.Relays[0] != "达到候选门槛 · 68.0 分 · 连续确认 2/3 轮" ||
			h.Relays[1] != "往返超 180 ms · 抖动超 30 ms · 1051.0 分" || h.Target != 1 || h.Wait != 0 || h.Votes != 2 || h.Need != 3) {
			t.Fatalf("%+v", h)
		}
		b, err := json.Marshal(rows)
		if err != nil || strings.Contains(string(b), "trusted") || strings.Contains(string(b), "progress") || strings.Contains(string(b), "eligible") {
			t.Fatal("leaked raw path evidence")
		}
		if got, err = Apply(context.Background(), do, s.Paths[0].config(s.Self)); err != nil || got.Paths[0].Progress != nil {
			t.Fatal("write consumed vote info")
		}
	}
}
func TestLocalDecisionFrameBoundaries(t *testing.T) {
	const valid = `{"target":1,"votes":2,"need":3,"wait":0,"slow":4,"jumps":3,"eligible":1}`
	var v Progress
	if json.Unmarshal([]byte(valid), &v) != nil || v != *pendingPath().Paths[0].Progress {
		t.Fatal("valid frame rejected")
	}
	for _, bad := range []string{
		`{}`, valid[:len(valid)-1] + `,"need":3}`, valid[:len(valid)-1] + `,"extra":1}`,
		strings.Replace(valid, "slow", "Slow", 1), strings.Replace(valid, `"wait":0,`, "", 1),
		strings.Replace(valid, `"wait":0`, `"wait":null`, 1), strings.Replace(valid, `"wait":0`, `"wait":-1`, 1),
		strings.Replace(valid, `"wait":0`, `"wait":21`, 1), strings.Replace(valid, `"wait":0`, `"wait":0.9`, 1),
	} {
		if json.Unmarshal([]byte(bad), &v) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for i, mutate := range []func(*Path){
		func(p *Path) { p.Mode = "assist" },
		func(p *Path) { p.Progress.Target = 3 },
		func(p *Path) { p.Relay = "trusted" },
		func(p *Path) { p.Progress.Need = 4 },
		func(p *Path) { p.Progress.Votes = 0 },
		func(p *Path) { p.Progress.Votes = 3 },
		func(p *Path) { p.Progress.Wait = 1 },
		func(p *Path) { p.Progress.Eligible = 4 },
		func(p *Path) { p.Progress.Eligible = 0 },
		func(p *Path) { p.Progress.Eligible = 3 },
		func(p *Path) { p.Progress.Jumps = 9 },
		func(p *Path) { p.Progress.Slow = 10 },
		func(p *Path) { p.Reason = "checking_direct" },
		func(p *Path) { p.Reason = "cooldown" },
		func(p *Path) { p.Reason = "manual" },
		func(p *Path) { p.Direct.RTT = new(float64); *p.Direct.RTT = math.NaN() },
		func(p *Path) { p.Direct.Loss = new(float64); *p.Direct.Loss = math.NaN() },
	} {
		s := pendingPath()
		mutate(&s.Paths[0])
		if s.valid("self", time.Now()) || s.Paths[0].hints() != nil {
			t.Errorf("bad evidence %d", i)
		}
	}
}

func TestLocalDecisionCadence(t *testing.T) {
	s := pendingPath()
	p := &s.Paths[0]
	p.Reason = "checking_direct"
	p.Relay = "trusted"
	for _, need := range []int{3, 4} {
		p.Progress = &Progress{Votes: 2, Need: need, Eligible: 1}
		p.Direct = measured(10, 10, 22, 3)
		if !s.valid("self", time.Now()) || !strings.Contains(p.hints().Direct, fmt.Sprintf("连续确认 2/%d 轮", need)) {
			t.Error("recovery pending")
		}
	}
	p.Reason = "holding"
	p.Progress = &Progress{Wait: 18, Eligible: 1}
	if !s.valid("self", time.Now()) || p.hints().Wait != 18 {
		t.Error("hold missing")
	}
	p.Reason = "cooldown"
	if s.valid("self", time.Now()) {
		t.Error("relay selected during cooldown")
	}
	p.Relay = ""
	if !s.valid("self", time.Now()) || p.hints().Wait != 18 {
		t.Error("cooldown missing")
	}
	now := time.Unix(p.Updated, 0)
	if !p.fresh(now.Add(4999*time.Millisecond)) || p.fresh(now.Add(5*time.Second)) || p.fresh(now.Add(-time.Millisecond)) {
		t.Fatal("staleness")
	}
	p.Updated -= 6
	if p.hints() != nil {
		t.Error("stale hints")
	}
}

func TestLocalDecisionMissingAndLimits(t *testing.T) {
	for _, tc := range []struct {
		q     Quality
		state string
		mask  int
		label string
	}{
		{Quality{}, "connecting", 0, "本窗口未发出探测"},
		{measured(4, 3, 23, 6), "ready", 0, "1 次超时 · 采样 4/6 轮"},
		{measured(7, 0, 0, 0), "probing", 0, "7 次超时 · 无有效回包"},
		{measured(8, 3, 23, -1), "probing", 0, "5 次超时 · 缺少相邻回包"},
		{measured(6, 6, 180, 30), "ready", 1, "达到候选门槛 · 240.0 分"},
		{measured(6, 6, 180, 30), "connecting", 1, "待确认链路可用 · 240.0 分"},
		{measured(6, 6, .01, 0), "ready", 1, "达到候选门槛 · 不足 0.1 分"},
		{measured(6, 5, 16, 0), "ready", 0, "1 次超时 · 超时率超 5% · 82.7 分"},
	} {
		g := Progress{Eligible: tc.mask}
		if got := g.describe(tc.q, 1, tc.state); got != tc.label {
			t.Errorf("got %q, want %q", got, tc.label)
		}
	}
}
