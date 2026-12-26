package windowsfull

import (
	"bytes"
	"io"

	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// TOV1–6 retain the corresponding TOF request body and opt in to a
// version-bearing receipt. TOF clients must only ever receive the old K.
func VersionedMonitorRequest(h MonitorHello, target MonitorTarget) ([]byte, error) {
	p, err := MonitorRequest(h, target)
	if err != nil {
		return nil, err
	}
	p[2] = 'V'
	return p, nil
}

func ReadMonitorSession(r io.Reader) (MonitorHello, MonitorTarget, bool, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return MonitorHello{}, MonitorTarget{}, false, errMonitorFrame
	}
	versions := string(prefix[:3]) == "TOV"
	if versions {
		prefix[2] = 'F'
	}
	h, target, err := ReadMonitorRequest(io.MultiReader(bytes.NewReader(prefix[:]), r))
	return h, target, versions && err == nil, err
}

// MonitorReceipt carries exactly one ACK. No partial or ambiguous version
// is a receipt. Zero padding keeps it disjoint from the numeric echo stream.
const MonitorReceipt byte = 'V'
const ReceiptSize = 1 + protocol.MaxObserverVersionBytes

func ReceiptFrame(version string) []byte {
	if version == "" {
		return []byte{MonitorAcknowledged}
	}
	if !protocol.ValidObserverVersion(version) {
		return []byte{MonitorUnavailable}
	}
	b := make([]byte, ReceiptSize)
	b[0] = MonitorReceipt
	copy(b[1:], version)
	return b
}

func ReceiptVersion(frame [ReceiptSize]byte) (string, bool) {
	v := string(bytes.TrimRight(frame[1:], "\x00"))
	return v, frame[0] == MonitorReceipt && protocol.ValidObserverVersion(v)
}
