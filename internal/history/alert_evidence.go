package history

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"time"
)

// AlertEvidence contains measurements only. The observer never treats a
// missing value as a healthy sample. No session or transport key escapes.
type AlertEvidence struct {
	Chain                                         string
	At, StableFrom, SwitchFrom, LossFrom, RTTFrom time.Time
	Path                                          Kind
	Switches                                      int
	Missing, Positions                            int64
	BaselineUS, MinUS, MaxUS                      int64
}

// AlertWindow reads one single-generation suffix ending at the *exact*
// displayed capture. A change requires a matching independent journal entry.
// Cut the suffix at every unknown boundary, not just at a counter reset.
func AlertWindow(ctx context.Context, samples []Sample, at, now time.Time, change func(Sample, Sample) bool) (*AlertEvidence, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := len(samples)
	if n < 2 || n > DiagnosticFrames || at.IsZero() || at.After(now) || now.Sub(at) >= Lifetime || !samples[n-1].At.Equal(at) {
		return nil, nil
	}
	for i := 1; i < n; i++ {
		if !samples[i].At.After(samples[i-1].At) {
			return nil, nil
		}
	}
	known := func(s Sample) bool {
		return liveEvidence(s, now) && s.Observed.Equal(s.At) && (s.Kind.direct() || s.Kind.relay())
	}
	last := samples[n-1]
	if !known(last) {
		return nil, nil
	}
	// A rolling suffix may maintain an alarm only within the same capture
	// generation. Never retain the underlying identifiers in the incident.
	chain := sha256.Sum256([]byte(fmt.Sprintf("observer/continuity/v1/%q/%q/%q/%d", last.Session, last.Boot, last.CoreSource, last.Counters.Generation)))
	out := &AlertEvidence{At: at, Path: last.Kind, Chain: fmt.Sprintf("%x", chain)}
	measured, stable, lossOK, rttOK := 0, true, true, last.Kind.direct()
	var points []uint32
	for i := n - 1; i > 0; i-- {
		a, b := samples[i-1], samples[i]
		if !known(a) {
			break
		}
		if _, ok := continuous(a, b); !ok {
			break
		}
		switched := a.Kind != b.Kind
		if switched && (b.Counters.Changes != 1 || change == nil || !change(a, b)) || !switched && b.Counters.Changes != 0 || !carried(a, b, b.Kind) {
			break
		}
		t, err := LatestTraffic(ctx, a, b)
		if err != nil {
			return nil, err
		}
		if t == nil {
			break
		}
		if switched {
			out.Switches++
			stable = false
		}
		measured++
		out.SwitchFrom = a.At
		if stable {
			out.StableFrom = a.At
		}
		p := b.Counters.Passive
		if !stable || t.RxPackets == 0 || t.RxBytes == 0 || p == nil || !p.Valid() || !p.EndsAt(b.OffsetNS) || p.Limited || p.SinceNS != a.OffsetNS {
			lossOK, rttOK = false, false
		}
		if measured <= 3 && lossOK {
			if p.Positions <= p.Missing {
				lossOK = false
			} else {
				out.Positions += int64(p.Positions)
				out.Missing += int64(p.Missing)
				if measured == 3 && out.Positions >= 100 {
					out.LossFrom = a.At
				}
			}
		}
		if rttOK {
			if len(p.RTTUS) == 0 || Kind(p.Path) != last.Kind {
				rttOK = false
				continue
			}
			// Walk backwards in time. The baseline never includes any of the
			// three samples being tested. Do not bridge missing samples.
			for j := len(p.RTTUS) - 1; j >= 0; j-- {
				points = append(points, p.RTTUS[j])
			}
			out.RTTFrom = a.At
		}
	}
	if measured == 0 {
		return nil, nil
	}
	if measured < 3 || at.Sub(out.SwitchFrom) < 30*time.Second {
		out.SwitchFrom = time.Time{}
	}
	if len(points) >= 3 {
		out.MinUS, out.MaxUS = int64(slices.Min(points[:3])), int64(slices.Max(points[:3]))
		if prior := points[3:]; len(prior) >= 12 {
			slices.Sort(prior)
			out.BaselineUS = int64(prior[(len(prior)*95+99)/100-1])
		}
	} else {
		out.RTTFrom = time.Time{}
	}
	return out, nil
}
