package windowsfull

import (
	"errors"
	"io"
	"net/netip"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

// MonitorTarget exists only in native code and on the inherited input pipe.
// Domain selects Scheme C and never participates in name resolution.
type MonitorTarget struct {
	Focus       string
	EchoResults bool
	IP          netip.Addr
	Domain      string
	Renew       bool
}

const (
	// MonitorApplication precedes the 16 public bytes of an fc- request ID.
	// It can be shown in a native verification dialog, never in diagnostics.
	MonitorApplication byte = 'R'
	MonitorUnverified  byte = 'I'
	MonitorBusy        byte = 'L'
	MonitorTimedOut    byte = 'T'
	MonitorOffline     byte = 'O'
	MonitorStorage     byte = 'S'
	MonitorPollDelayed byte = 'W'
)

func (t MonitorTarget) Valid() bool {
	// A focus request may only resume the already approved writer. A new
	// enrollment can never inherit an active measurement policy.
	if t.Focus != "" {
		return t == (MonitorTarget{Focus: t.Focus, EchoResults: t.EchoResults}) && ingest.ValidID(t.Focus)
	}
	if t.EchoResults || !protocol.IsTailnetIP(t.IP) || t.IP.Is4In6() {
		return false
	}
	if t.Domain == "" {
		return t.IP.Is4()
	}
	if len(t.Domain) > 253 || strings.ToLower(t.Domain) != t.Domain ||
		t.Domain == "ts.net" || strings.HasSuffix(t.Domain, ".ts.net") {
		return false
	}
	labels := strings.Split(t.Domain, ".")
	if len(labels) < 2 || strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return false
	}
	for _, label := range labels {
		if !protocol.ValidMachineName(label) {
			return false
		}
	}
	return true
}

// ParseMonitorTarget deliberately accepts only two address forms. Pasting
// the root URL of a private dashboard is equivalent to entering its IPv4.
// An HTTPS URL always needs a separate, explicit private dial address.
func ParseMonitorTarget(address, pin string) (MonitorTarget, bool) {
	address, pin = strings.Trim(address, " "), strings.Trim(pin, " ")
	if len(address) > 280 || len(pin) > 45 {
		return MonitorTarget{}, false
	}
	address = strings.TrimSuffix(address, "/")
	address = strings.TrimSuffix(address, ":8080")
	var t MonitorTarget
	if domain, secure := strings.CutPrefix(address, "https://"); secure {
		if domain == "" || pin == "" {
			return MonitorTarget{}, false
		}
		t.Domain = domain
	} else {
		if pin != "" {
			return MonitorTarget{}, false
		}
		pin = strings.TrimPrefix(address, "http://")
	}
	ip, err := netip.ParseAddr(pin)
	if err != nil || ip.Is4In6() {
		return MonitorTarget{}, false
	}
	t.IP = ip
	if !t.Valid() {
		return MonitorTarget{}, false
	}
	return t, true
}

var errMonitorFrame = errors.New("invalid private monitor request")

// TOF1 is the original resume-only binding. TOF2 adds one fixed-size
// extension. TOF3 resumes one local focus and TOF4 also requests a local
// preview of its results. IP length and zero padding are checked for one wire
// representation for each request. No path, secret, port or command.
const monitorExtension = 3 + 16 + 253

func MonitorRequest(hello MonitorHello, target MonitorTarget) ([]byte, error) {
	if string(hello[:4]) != "TOF1" {
		return nil, errMonitorFrame
	}
	if target == (MonitorTarget{}) {
		return hello[:], nil
	}
	if !target.Valid() {
		return nil, errMonitorFrame
	}
	if target.Focus != "" {
		hello[3] = '3'
		if target.EchoResults {
			hello[3] = '4'
		}
		return append(append(hello[:], byte(len(target.Focus))), target.Focus...), nil
	}
	frame := make([]byte, len(hello)+monitorExtension)
	copy(frame, hello[:])
	frame[3] = '2'
	body := frame[len(hello):]
	if target.Renew {
		body[0] = 1
	}
	body[1], body[2] = byte(len(target.IP.AsSlice())), byte(len(target.Domain))
	copy(body[3:19], target.IP.AsSlice())
	copy(body[19:], target.Domain)
	return frame, nil
}

func ReadMonitorRequest(input io.Reader) (MonitorHello, MonitorTarget, error) {
	var hello MonitorHello
	var t MonitorTarget
	if _, err := io.ReadFull(input, hello[:]); err != nil {
		return MonitorHello{}, t, errMonitorFrame
	}
	switch string(hello[:4]) {
	case "TOF1":
		return hello, t, nil
	case "TOF2":
		hello[3] = '1'
	case "TOF3", "TOF4":
		t.EchoResults = hello[3] == '4'
		hello[3] = '1'
		var n [1]byte
		if _, err := io.ReadFull(input, n[:]); err != nil || n[0] == 0 || n[0] > 128 {
			return MonitorHello{}, t, errMonitorFrame
		}
		b := make([]byte, int(n[0]))
		if _, err := io.ReadFull(input, b); err != nil {
			return MonitorHello{}, t, errMonitorFrame
		}
		t.Focus = string(b)
		if !t.Valid() {
			return MonitorHello{}, MonitorTarget{}, errMonitorFrame
		}
		return hello, t, nil
	default:
		return MonitorHello{}, t, errMonitorFrame
	}
	var b [monitorExtension]byte
	if _, err := io.ReadFull(input, b[:]); err != nil || b[0] > 1 ||
		(b[1] != 4 && b[1] != 16) || b[2] > 253 {
		return MonitorHello{}, t, errMonitorFrame
	}
	ipEnd, nameEnd := 3+int(b[1]), 19+int(b[2])
	for _, padding := range [][]byte{b[ipEnd:19], b[nameEnd:]} {
		for _, v := range padding {
			if v != 0 {
				return MonitorHello{}, t, errMonitorFrame
			}
		}
	}
	t.IP, _ = netip.AddrFromSlice(b[3:ipEnd])
	t.Domain, t.Renew = string(b[19:nameEnd]), b[0] == 1
	if !t.Valid() {
		return MonitorHello{}, MonitorTarget{}, errMonitorFrame
	}
	return hello, t, nil
}
