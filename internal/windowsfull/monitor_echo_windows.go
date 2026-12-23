package windowsfull

import (
	"encoding/binary"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
)

// TOF4 receives only MonitorEcho. TOF6 also receives MonitorSecondEcho
// for the second chosen peer. Both frames are fixed-size and contain no
// names, identifiers or error strings.
const MonitorEcho byte = 'Q'
const MonitorSecondEcho byte = 'q'
const EchoFrameSize = 1 + 1 + 8 + 4

type EchoResult struct {
	At      time.Time
	Outcome string
	RTT     time.Duration
}

var echoOutcomes = [...]string{ingest.ProbeReceived, ingest.ProbeTimeout, ingest.ProbeUnavailable, ingest.ProbeCanceled}

func (s EchoResult) valid() bool {
	year := s.At.UTC().Year()
	return year >= 2000 && year <= 9999 && (s.Outcome == ingest.ProbeReceived && s.RTT > 0 && s.RTT <= 3*time.Second ||
		s.Outcome != ingest.ProbeReceived && s.RTT == 0)
}

func (s EchoResult) Frame() ([]byte, bool) {
	if !s.valid() {
		return nil, false
	}
	for i, value := range echoOutcomes {
		if s.Outcome == value {
			p := make([]byte, EchoFrameSize)
			p[0], p[1] = MonitorEcho, byte(i+1)
			binary.BigEndian.PutUint64(p[2:10], uint64(s.At.UnixMilli()))
			binary.BigEndian.PutUint32(p[10:], uint32(s.RTT))
			return p, true
		}
	}
	return nil, false
}

func ReadEchoFrame(p []byte) (EchoResult, bool) {
	if len(p) != EchoFrameSize || p[0] != MonitorEcho || p[1] < 1 || int(p[1]) > len(echoOutcomes) {
		return EchoResult{}, false
	}
	v := EchoResult{
		At:      time.UnixMilli(int64(binary.BigEndian.Uint64(p[2:10]))).UTC(),
		Outcome: echoOutcomes[p[1]-1],
		RTT:     time.Duration(binary.BigEndian.Uint32(p[10:])),
	}
	if !v.valid() {
		return EchoResult{}, false
	}
	return v, true
}
