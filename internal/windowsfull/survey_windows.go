package windowsfull

import (
	"bytes"
	"io"
	"net/netip"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/relaysurvey"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// SurveyGrant is only for one local, explicitly selected measurement. No
// pairing code, DNS, port, credentials or routing instruction can be encoded.
type SurveyGrant struct {
	Binding MonitorHello
	Network string
	Sites   []SurveySite
}

type SurveySite struct {
	Peer    string
	Address netip.Addr
	Witness [32]byte
}

const (
	surveyHeader    = 36 + 128 + 1
	surveySiteSize  = 128 + 4 + 32
	SurveyGrantSize = surveyHeader + relaysurvey.MaxSites*surveySiteSize
)

func (g SurveyGrant) Frame() ([]byte, error) {
	if string(g.Binding[:4]) != "TOF1" || [32]byte(g.Binding[4:]) == [32]byte{} || !ingest.ValidID(g.Network) || len(g.Sites) < 1 || len(g.Sites) > relaysurvey.MaxSites {
		return nil, errMonitorFrame
	}
	p := make([]byte, SurveyGrantSize)
	copy(p, g.Binding[:])
	copy(p, "TOS1")
	copy(p[36:164], g.Network)
	p[164] = byte(len(g.Sites))
	for i, s := range g.Sites {
		if !ingest.ValidID(s.Peer) || !s.Address.Is4() || !protocol.IsTailnetIP(s.Address) || s.Witness == [32]byte{} {
			return nil, errMonitorFrame
		}
		for _, prev := range g.Sites[:i] {
			if s.Address == prev.Address || s.Peer == prev.Peer || s.Witness == prev.Witness {
				return nil, errMonitorFrame
			}
		}
		b := p[surveyHeader+i*surveySiteSize:][:surveySiteSize]
		copy(b[:128], s.Peer)
		ip := s.Address.As4()
		copy(b[128:132], ip[:])
		copy(b[132:], s.Witness[:])
	}
	return p, nil
}

func ReadSurveyGrant(in io.Reader) (SurveyGrant, error) {
	var p [SurveyGrantSize]byte
	if _, err := io.ReadFull(in, p[:]); err != nil || string(p[:4]) != "TOS1" || p[164] == 0 || p[164] > relaysurvey.MaxSites {
		return SurveyGrant{}, errMonitorFrame
	}
	g := SurveyGrant{Network: string(bytes.TrimRight(p[36:164], "\x00")), Sites: make([]SurveySite, int(p[164]))}
	copy(g.Binding[:], p[:36])
	copy(g.Binding[:], "TOF1")
	for i := range g.Sites {
		b := p[surveyHeader+i*surveySiteSize:][:surveySiteSize]
		g.Sites[i] = SurveySite{Peer: string(bytes.TrimRight(b[:128], "\x00")), Address: netip.AddrFrom4([4]byte(b[128:132])), Witness: [32]byte(b[132:])}
	}
	canonical, err := g.Frame()
	if err != nil || !bytes.Equal(p[:], canonical) {
		return SurveyGrant{}, errMonitorFrame
	}
	return g, nil
}
