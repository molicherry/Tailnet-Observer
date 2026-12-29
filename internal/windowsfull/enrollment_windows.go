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
	Discover    bool
	Receiver    [32]byte
	Startup     MonitorStartup
	Focus       string
	SecondFocus string
	EchoResults bool
	IP          netip.Addr
	Domain      string
	Renew       bool
}

// MonitorStartup is a private, fixed-size request between the desktop and
// its verified collector. Account binds a Windows user and Tailscale profile.
// Only the collector can resolve Grant to an exact selected writer.
type MonitorStartup struct {
	Mode    byte
	Account [32]byte
	Grant   [32]byte
}

const (
	StartupQuery byte = iota + 1
	StartupEnable
	StartupDisable
	StartupResume
)

// Preference replies contain a fixed status and an opaque grant digest.
// They are consumed by the native process, never by the WebView.
const (
	StartupAsk byte = '?'
	StartupOn  byte = '+'
	StartupOff byte = '-'
)

func (s MonitorStartup) Valid() bool {
	return s.Mode >= StartupQuery && s.Mode <= StartupResume && s.Account != [32]byte{} &&
		(s.Mode == StartupQuery) == (s.Grant == [32]byte{})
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
	if t.Discover {
		return t == (MonitorTarget{Discover: true})
	}
	if t.Receiver != [32]byte{} {
		return t == (MonitorTarget{IP: t.IP, Receiver: t.Receiver}) && t.IP.Is4() && protocol.IsTailnetIP(t.IP)
	}
	if t.Startup != (MonitorStartup{}) {
		return t == (MonitorTarget{Startup: t.Startup}) && t.Startup.Valid()
	}
	// A focus request may only resume the already approved writer. A new
	// enrollment can never inherit an active measurement policy.
	if t.Focus != "" || t.SecondFocus != "" {
		return t == (MonitorTarget{Focus: t.Focus, SecondFocus: t.SecondFocus, EchoResults: t.EchoResults}) &&
			ingest.ValidID(t.Focus) && (t.SecondFocus == "" ||
			t.EchoResults && t.SecondFocus != t.Focus && ingest.ValidID(t.SecondFocus))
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
// representation for each request. TOF5 carries a local preference operation
// or a passive resume. It never permits an address, renewal or focus.
// TOF6 carries exactly two explicitly chosen local targets with previews.
// TOF7 is read-only discovery. TOF8 carries a selected IPv4 and its
// network/node binding only. It cannot request a renewal or active probe.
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
	if target.Discover {
		hello[3] = '7'
		return hello[:], nil
	}
	if target.Receiver != [32]byte{} {
		hello[3] = '8'
		frame := append(hello[:], target.IP.AsSlice()...)
		return append(frame, target.Receiver[:]...), nil
	}
	if s := target.Startup; s.Mode != 0 {
		hello[3] = '5'
		frame := append(hello[:], s.Mode)
		frame = append(frame, s.Account[:]...)
		return append(frame, s.Grant[:]...), nil
	}
	if target.Focus != "" {
		if target.SecondFocus != "" {
			hello[3] = '6'
			frame := append(append(hello[:], byte(len(target.Focus))), target.Focus...)
			return append(append(frame, byte(len(target.SecondFocus))), target.SecondFocus...), nil
		}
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
	case "TOF7":
		hello[3] = '1'
		return hello, MonitorTarget{Discover: true}, nil
	case "TOF8":
		var ip [4]byte
		hello[3] = '1'
		if _, err := io.ReadFull(input, ip[:]); err != nil {
			return MonitorHello{}, MonitorTarget{}, errMonitorFrame
		}
		t.IP = netip.AddrFrom4(ip)
		if _, err := io.ReadFull(input, t.Receiver[:]); err != nil || t.Receiver == [32]byte{} || !t.Valid() {
			return MonitorHello{}, MonitorTarget{}, errMonitorFrame
		}
		return hello, t, nil
	case "TOF5":
		hello[3] = '1'
		var b [65]byte
		if _, err := io.ReadFull(input, b[:]); err != nil {
			return MonitorHello{}, MonitorTarget{}, errMonitorFrame
		}
		t.Startup.Mode = b[0]
		copy(t.Startup.Account[:], b[1:33])
		copy(t.Startup.Grant[:], b[33:])
		if !t.Valid() {
			return MonitorHello{}, MonitorTarget{}, errMonitorFrame
		}
		return hello, t, nil
	case "TOF3", "TOF4", "TOF6":
		pair := hello[3] == '6'
		t.EchoResults = hello[3] != '3'
		hello[3] = '1'
		readFocus := func(dst *string) bool {
			var n [1]byte
			if _, err := io.ReadFull(input, n[:]); err != nil || n[0] == 0 || n[0] > 128 {
				return false
			}
			b := make([]byte, int(n[0]))
			if _, err := io.ReadFull(input, b); err != nil {
				return false
			}
			*dst = string(b)
			return true
		}
		if !readFocus(&t.Focus) || pair && !readFocus(&t.SecondFocus) || !t.Valid() {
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
