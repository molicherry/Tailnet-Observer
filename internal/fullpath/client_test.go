package fullpath

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func fixture() Snapshot {
	now := time.Now().Unix()
	loss, rtt, jitter := 0., 62., 3.
	q := Quality{Sent: 8, Replies: 8, Loss: &loss, RTT: &rtt, Jitter: &jitter}
	return Snapshot{Self: "self", Paths: []Path{{Peer: "destination", Mode: "manual", Relay: "trusted", Reason: "manual", Updated: now, Relays: []Candidate{{ID: "trusted", State: "ready", Quality: q}}}}}
}
func TestLocalPathAPI(t *testing.T) {
	s := fixture()
	change := s.Paths[0].config(s.Self)
	var called int
	do := func(r *http.Request) (*http.Response, error) {
		called++
		if r.URL.String() != endpoint || r.Method == http.MethodPost != IsWrite(r) {
			t.Fatal("not a typed local request")
		}
		if r.Method == http.MethodPost {
			var c Change
			if json.NewDecoder(r.Body).Decode(&c) != nil || !c.Valid() || called == 2 && !s.Matches(c) || called == 3 && c.Mode != "off" {
				t.Fatal("wrong change")
			}
		}
		b, err := json.Marshal(s)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
	}
	if got, err := Read(t.Context(), do, "self"); err != nil || !got.Matches(change) {
		t.Fatal("read failed")
	}
	if _, err := Apply(t.Context(), do, change); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(t.Context(), do, Change{"self", "destination", "off", nil}); err == nil {
		t.Fatal("accepted unchanged setting")
	}
	if _, err := Read(t.Context(), do, "another"); err == nil {
		t.Fatal("accepted wrong identity")
	}
	ref := map[string]string{"trusted": "b", "destination": "a"}
	paths, ok := s.Refs(ref)
	if !ok || paths[0].Relay != "b" || paths[0].Peer != "a" || paths[0].Relays[0].ID != "b" || !s.Matches(change) {
		t.Fatal("incomplete or destructive projection")
	}
	delete(ref, "trusted")
	if _, ok := s.Refs(ref); ok {
		t.Fatal("leaked unresolved IDs")
	}
	for _, bad := range []Change{
		{"x", "x", "manual", []string{"a"}}, {"x", "y", "manual", nil}, {"x", "y", "manual", []string{"a", "b"}},
		{"x", "y", "auto", []string{"x"}}, {"x", "y", "assist", []string{"y"}}, {"x", "y", "auto", []string{"r", "r"}},
		{"x", "y", "auto", []string{"a", "b", "c", "d"}}, {"x", "y", "off", []string{"a"}}, {"x", "y", "manual", []string{"http://invalid.example"}},
		{"x", "y", "enable", []string{"a"}},
	} {
		if _, err := Apply(t.Context(), do, bad); err == nil || called != 4 {
			t.Fatal("sent malformed change")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Apply(ctx, do, change); err == nil || called != 4 {
		t.Fatal("sent cancelled change")
	}
}
func TestRejectUnexpectedReplies(t *testing.T) {
	for _, bad := range []func(*Snapshot){
		func(s *Snapshot) { s.Paths[0].Mode = "other" },
		func(s *Snapshot) { s.Paths[0].Relay = "other" },
		func(s *Snapshot) { s.Paths[0].Relays[0].State = "off" },
		func(s *Snapshot) { s.Paths[0].Direct.Sent = 3 },
		func(s *Snapshot) { s.Paths[0].Updated -= 60 },
		func(s *Snapshot) { s.Paths[0].Relays[0].Quality.Replies-- },
		func(s *Snapshot) { s.Paths[0].Reason = "unknown" },
		func(s *Snapshot) { s.Paths = append(s.Paths, s.Paths[0]) },
		func(s *Snapshot) {
			p := s.Paths[0]
			p.Peer = "trusted"
			p.Relay = ""
			p.Relays = []Candidate{{ID: "other", State: "probing"}}
			s.Paths = append(s.Paths, p)
		},
	} {
		s := fixture()
		bad(&s)
		if s.valid("self", time.Now()) {
			t.Fatal("accepted invalid path snapshot")
		}
	}
	for _, raw := range []string{`{"self":"self","paths":[],"other":1}`, `{"self":"self","paths":[]} {}`, strings.Repeat("x", maxBytes+1)} {
		_, err := Read(t.Context(), func(r *http.Request) (*http.Response, error) {
			return &http.Response{Request: r, Body: io.NopCloser(strings.NewReader(raw)), StatusCode: 200}, nil
		}, "self")
		if !errors.Is(err, ErrUnavailable) {
			t.Fatal("accepted malformed response")
		}
	}
}
