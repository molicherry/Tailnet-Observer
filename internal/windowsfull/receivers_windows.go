package windowsfull

import (
	"github.com/molicherry/Tailnet-Observer/internal/receivers"
	"net/netip"
	"slices"
)

type ReceiverPeer = receivers.Peer
type ReceiverOption = receivers.Option

func ReceiverPin(tailnet, local, remote string, ip netip.Addr) [32]byte {
	return receivers.Pin(tailnet, local, remote, ip)
}

func receiverHint(label string) bool { return receivers.Hint(label) }

func ReceiverOptions(tailnet, local string, peers []ReceiverPeer) []ReceiverOption {
	return receivers.Options(tailnet, local, peers)
}

const (
	ReceiverLimit     = receivers.Limit
	ReceiverFrameSize = 2 + 32*ReceiverLimit
)

// Response to a single, short-lived discovery worker. No addresses, labels,
// account identifiers or credentials cross the output pipe.
type ReceiverResult struct {
	Existing bool
	Verified [][32]byte
}

func (r ReceiverResult) Frame() ([]byte, error) {
	if len(r.Verified) > ReceiverLimit || r.Existing && len(r.Verified) != 0 {
		return nil, errMonitorFrame
	}
	b := make([]byte, ReceiverFrameSize)
	b[0], b[1] = 'r', byte(len(r.Verified))
	if r.Existing {
		b[1] = 0xff
	}
	for i, pin := range r.Verified {
		if pin == [32]byte{} || slices.Contains(r.Verified[:i], pin) {
			return nil, errMonitorFrame
		}
		copy(b[2+i*32:], pin[:])
	}
	return b, nil
}

func ReadReceivers(b []byte) (ReceiverResult, error) {
	var r ReceiverResult
	if len(b) != ReceiverFrameSize || b[0] != 'r' {
		return r, errMonitorFrame
	}
	if b[1] == 0xff {
		r.Existing = true
	} else if b[1] <= ReceiverLimit {
		for i := 0; i < int(b[1]); i++ {
			r.Verified = append(r.Verified, [32]byte(b[2+i*32:]))
		}
	} else {
		return r, errMonitorFrame
	}
	expected, err := r.Frame()
	if err != nil || !slices.Equal(b, expected) {
		return ReceiverResult{}, errMonitorFrame
	}
	return r, nil
}
