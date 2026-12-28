package fullpath

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// Progress is returned only by the local Full read endpoint on explicit
// opt-in. It is never a command and is not included in a monitoring event.
type Progress struct {
	Target   int `json:"target"`
	Votes    int `json:"votes"`
	Need     int `json:"need"`
	Wait     int `json:"wait"`
	Slow     int `json:"slow"`
	Jumps    int `json:"jumps"`
	Eligible int `json:"eligible"`
}

// Zero is meaningful for every field. Reject missing, duplicate, null,
// extra and case-folded keys before treating a zero as an observation.
func (g *Progress) UnmarshalJSON(data []byte) error {
	var v Progress
	keys := map[string]*int{"target": &v.Target, "votes": &v.Votes, "need": &v.Need, "wait": &v.Wait, "slow": &v.Slow, "jumps": &v.Jumps, "eligible": &v.Eligible}
	d := json.NewDecoder(bytes.NewReader(data))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return ErrUnavailable
	}
	for d.More() {
		t, err := d.Token()
		name, ok := t.(string)
		dest := keys[name]
		var n *int
		if err != nil || !ok || dest == nil || d.Decode(&n) != nil || n == nil || *n < 0 || *n > 20 {
			return ErrUnavailable
		}
		*dest = *n
		delete(keys, name)
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') || len(keys) != 0 || d.Decode(new(any)) != io.EOF {
		return ErrUnavailable
	}
	*g = v
	return nil
}

func (p Path) fresh(now time.Time) bool {
	age := now.Sub(time.Unix(p.Updated, 0))
	return age >= 0 && age < 5*time.Second
}

func (g Progress) valid(p Path) bool {
	if p.Mode != "auto" || g.Slow < 0 || g.Slow > p.Direct.Replies || g.Jumps < 0 || g.Jumps > max(0, p.Direct.Replies-1) ||
		g.Jumps > 0 && p.Direct.Jitter == nil || g.Eligible < 0 || g.Eligible >= 1<<len(p.Relays) {
		return false
	}
	for i, r := range p.Relays {
		if g.Eligible&(1<<i) != 0 && (!r.Quality.valid() || !r.Quality.inRange()) {
			return false
		}
	}
	if p.Reason == "checking_relay" || p.Reason == "checking_direct" {
		if g.Wait != 0 || g.Votes < 1 || g.Votes >= g.Need {
			return false
		}
		if p.Reason == "checking_direct" {
			return g.Target == 0 && (g.Need == 3 || g.Need == 4) && p.Relay != "" && p.Direct.comparable()
		}
		return g.Need == 3 && g.Target > 0 && g.Target <= len(p.Relays) && g.Eligible&(1<<(g.Target-1)) != 0 && p.Relays[g.Target-1].ID != p.Relay
	}
	if g.Target != 0 || g.Need != 0 || g.Votes != 0 {
		return false
	}
	switch p.Reason {
	case "cooldown", "holding":
		return g.Wait >= 1 && g.Wait <= 20 && (p.Reason == "holding") == (p.Relay != "")
	case "native_preferred", "relay_unavailable", "direct_unknown", "sampling", "no_advantage", "session_changed", "better_relay", "relaying", "direct_recovered", "direct_better":
		return g.Wait == 0
	}
	return false
}

func (q Quality) comparable() bool {
	return q.Sent >= 6 && q.RTT != nil && q.Jitter != nil && q.Loss != nil
}

func (q Quality) inRange() bool {
	return q.comparable() && *q.Loss <= 5 && *q.RTT <= 180 && *q.Jitter <= 30
}

// View contains only the resolved client-local handles and a bounded
// explanation from the same snapshot. No raw LocalAPI strings in hints.
type View struct {
	Path
	Hints *Hints `json:"hints,omitempty"`
}

type Hints struct {
	Direct string   `json:"direct"`
	Relays []string `json:"relays"`
	Wait   int      `json:"wait"`
	Target int      `json:"target"`
	Votes  int      `json:"votes"`
	Need   int      `json:"need"`
}

func (p Path) hints() *Hints {
	g := p.Progress
	if g == nil || !p.fresh(time.Now()) || !p.Direct.valid() || !g.valid(p) {
		return nil
	}
	h := &Hints{Wait: g.Wait, Target: g.Target, Votes: g.Votes, Need: g.Need}
	h.Direct = g.describe(p.Direct, 0, "")
	for i, r := range p.Relays {
		if !r.Quality.valid() {
			return nil
		}
		h.Relays = append(h.Relays, g.describe(r.Quality, i+1, r.State))
	}
	return h
}

// This explains the measured window, not a prediction. In particular the
// state of the session can change between a vote and publication.
func (g Progress) describe(q Quality, lane int, state string) string {
	var items []string
	if q.Sent == 0 {
		return "本窗口未发出探测"
	}
	if q.Replies < q.Sent {
		items = append(items, fmt.Sprintf("%d 次超时", q.Sent-q.Replies))
	}
	if q.Sent < 6 {
		items = append(items, fmt.Sprintf("采样 %d/6 轮", q.Sent))
		return strings.Join(items, " · ")
	}
	if !q.comparable() {
		if q.Replies == 0 {
			items = append(items, "无有效回包")
		} else {
			items = append(items, "缺少相邻回包")
		}
	} else if lane == 0 {
		if g.Slow > 0 {
			items = append(items, fmt.Sprintf("%d 次高延迟", g.Slow))
		}
		if g.Jumps > 0 {
			items = append(items, fmt.Sprintf("%d 次大幅波动", g.Jumps))
		}
	} else {
		if *q.RTT > 180 {
			items = append(items, "往返超 180 ms")
		}
		if *q.Jitter > 30 {
			items = append(items, "抖动超 30 ms")
		}
		if *q.Loss > 5 {
			items = append(items, "超时率超 5%")
		}
		if q.inRange() {
			if g.Eligible&(1<<(lane-1)) != 0 && state == "ready" {
				items = append(items, "达到候选门槛")
			} else {
				items = append(items, "待确认链路可用")
			}
		}
	}
	if q.comparable() {
		score := *q.RTT + 2*(*q.Jitter) + 4*(*q.Loss)
		if score > 0 && score < 0.1 {
			items = append(items, "不足 0.1 分")
		} else {
			items = append(items, fmt.Sprintf("%.1f 分", score))
		}
	}
	if g.Need > 0 && lane == g.Target {
		items = append(items, fmt.Sprintf("连续确认 %d/%d 轮", g.Votes, g.Need))
	}
	return strings.Join(items, " · ")
}
