package history

import (
	"testing"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func TestPassiveWeightsAndBoundaries(t *testing.T) {
	var s passiveSummary
	s.add(&protocol.PassiveInterval{
		Positions: 100, Missing: 1, Path: protocol.PathTypeDirectIPv4,
		RTTUS: []uint32{3000, 7000, 3000},
	}, 0)
	s.add(&protocol.PassiveInterval{
		SinceNS: 1, Positions: 900, Path: protocol.PathTypeDirectIPv4,
		RTTUS: []uint32{900000, 900000}, Limited: true,
	}, 1)
	s.add(&protocol.PassiveInterval{
		SinceNS: 2, Path: protocol.PathTypePeerRelay, RTTUS: []uint32{10},
	}, 2)
	s.add(&protocol.PassiveInterval{
		SinceNS: 3, Path: protocol.PathTypePeerRelay, RTTUS: []uint32{20},
	}, 3)
	s.add(&protocol.PassiveInterval{SinceNS: 2, Positions: 100, Missing: 99}, 4)
	s.add(&protocol.PassiveInterval{SinceNS: 4, Positions: 100, Missing: 101}, 4)
	p := s.finish()
	if p == nil || p.Intervals != 4 || p.Positions != 1000 || p.Missing != 1 || p.LossPercent == nil || *p.LossPercent != 0.1 ||
		!p.Limited || len(p.Paths) != 2 {
		t.Fatalf("unexpected weighted loss or unobserved path: %+v", p)
	}
	direct, relay := p.Paths[0], p.Paths[1]
	if direct.Path != protocol.PathTypeDirectIPv4 || direct.Count != 5 || direct.P50 != 7 || direct.P95 != 900 || direct.P99 != 900 ||
		direct.Jitter == nil || *direct.Jitter != 8.0/3 {
		t.Fatalf("percentile error or bridged two heartbeat runs: %+v", direct)
	}
	if relay.Path != protocol.PathTypePeerRelay || relay.Count != 2 || relay.P50 != 0.01 || relay.Jitter != nil {
		t.Fatal("inferred jitter across observations")
	}
}

func TestPassiveNoFalseZeros(t *testing.T) {
	if LatestPassive(nil, 0) != nil || LatestPassive(&protocol.PassiveInterval{}, 0) != nil {
		t.Fatal("invented observations")
	}
	one := LatestPassive(&protocol.PassiveInterval{Path: protocol.PathTypeDirectIPv6, RTTUS: []uint32{9000}}, 0)
	if one == nil || one.LossPercent != nil || len(one.Paths) != 1 || one.Paths[0].Jitter != nil {
		t.Fatal("inferred jitter from one response or loss without evidence")
	}
	zero := LatestPassive(&protocol.PassiveInterval{Positions: 7, Path: protocol.PathTypeDirectIPv6, RTTUS: []uint32{8000, 8000}}, 0)
	if zero == nil || zero.LossPercent == nil || *zero.LossPercent != 0 || len(zero.Paths) != 1 || zero.Paths[0].Jitter == nil || *zero.Paths[0].Jitter != 0 {
		t.Fatal("missing measured zero")
	}
}
