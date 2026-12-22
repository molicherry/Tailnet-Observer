package main

import (
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

// The child and its focus are immutable for this run. Access is serialized
// by desktopMonitor.mu. A view receives only a copy, never this backing array.
type echoWindow struct {
	frame  [windowsfull.EchoFrameSize]byte
	pos    int
	values []windowsfull.EchoResult
}

type EchoView struct {
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"`
	RTTMs   float64   `json:"rttMs,omitempty"`
}

func (w *echoWindow) accept(b byte, state *MonitorView, now time.Time) bool {
	w.frame[w.pos] = b
	w.pos++
	if w.pos < len(w.frame) {
		return true
	}
	w.pos = 0
	s, ok := windowsfull.ReadEchoFrame(w.frame[:])
	if !ok {
		return false
	}
	// State changes may overtake these optional samples. A stale frame
	// cannot authorize a writer, undo a denial, or invalidate a receipt.
	if state.Registration != "approved" || (state.State != "running" && state.State != "delayed" && state.State != "gap") ||
		s.At.After(now) || now.Sub(s.At) >= time.Hour ||
		len(w.values) > 0 && !s.At.After(w.values[len(w.values)-1].At) {
		return true
	}
	const limit = 12
	if len(w.values) == limit {
		w.values = w.values[:copy(w.values, w.values[1:])]
	}
	w.values = append(w.values, s)
	return true
}

func (w *echoWindow) snapshot(now time.Time) []EchoView {
	var out []EchoView
	for _, s := range w.values {
		if !s.At.After(now) && now.Sub(s.At) < time.Hour {
			out = append(out, EchoView{At: s.At, Outcome: s.Outcome, RTTMs: float64(s.RTT) / float64(time.Millisecond)})
		}
	}
	return out
}
