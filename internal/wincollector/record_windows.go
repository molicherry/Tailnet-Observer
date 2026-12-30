package wincollector

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	Name      = windowsfull.CollectorServiceName
	account   = "NT SERVICE\\" + Name
	baseKey   = "SYSTEM\\CurrentControlSet\\Services\\" + Name + "\\Observer"
	healthKey = baseKey + "\\Health"
	matchKey  = baseKey + "\\Approval"
)

// Binding is supplied by the local elevated installer only. The pin covers
// both stable nodes, the tailnet and address. No writer token is stored here.
type Binding struct {
	IP         netip.Addr
	Domain     string
	Pin        [32]byte
	Generation [16]byte
}

func (b Binding) Valid() bool {
	t := windowsfull.MonitorTarget{IP: b.IP, Domain: b.Domain}
	return b.IP.Is4() && t.Valid() && b.Pin != [32]byte{} && b.Generation != [16]byte{}
}

type pulse struct {
	PID    uint32
	Health Health
}

type View struct {
	State        string `json:"state"`
	Automatic    bool   `json:"automatic"`
	LastAck      int64  `json:"lastAck,omitempty"`
	RetrySeconds int    `json:"retrySeconds,omitempty"`
}

func observed(p pulse, pid uint32, running, auto bool, now time.Time) View {
	h := p.Health
	v := View{State: Stopped, Automatic: auto}
	if !running {
		if h.Valid() && h.blocked() {
			v.State = h.State
		}
		return v
	}
	v.State = Starting
	if pid == 0 || p.PID != pid || !h.Valid() {
		return v
	}
	if now.Unix() < h.Updated || now.Unix()-h.Updated > 60 {
		v.State = Stale
		return v
	}
	v.State = h.State
	v.LastAck = h.LastAck
	v.RetrySeconds = h.RetrySeconds
	return v
}

func virtualSID() (*windows.SID, error) {
	sid, ok := windowsfull.CollectorSID()
	if !ok {
		return nil, ErrSetup
	}
	return sid, nil
}

// Each key is under the new SCM entry. Never open an existing key for
// provisioning. Set its protected ACL before storing even a public binding.
func createRecord(path, grants string, value any) (err error) {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;KA;;;SY)(A;;KA;;;BA)" + grants)
	if err != nil {
		return ErrSetup
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return ErrSetup
	}
	k, exists, err := registry.CreateKey(registry.LOCAL_MACHINE, path, registry.ALL_ACCESS|registry.WOW64_64KEY)
	if err != nil {
		return ErrSetup
	}
	defer func() { err = errors.Join(err, k.Close()) }()
	if exists || windows.SetSecurityInfo(windows.Handle(k), windows.SE_REGISTRY_KEY, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil) != nil {
		return ErrSetup
	}
	return put(k, value)
}

func provision(b Binding) error {
	sid, err := virtualSID()
	if err != nil || !b.Valid() {
		return ErrSetup
	}
	read := "(A;;KR;;;" + sid.String() + ")"
	write := "(A;;0x0002001b;;;" + sid.String() + ")" // KEY_READ | KEY_SET_VALUE, no create-subkey
	if err := createRecord(baseKey, read, b); err != nil {
		return err
	}
	if err := createRecord(matchKey, write, ""); err != nil {
		return err
	}
	return createRecord(healthKey, write+"(A;;KR;;;AU)", pulse{})
}

func put(k registry.Key, value any) error {
	data, e := json.Marshal(value)
	if e != nil || len(data) > 1024 || k.SetBinaryValue("Record", data) != nil {
		return ErrSetup
	}
	return nil
}
func setRecord(path string, value any) (err error) {
	k, e := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.SET_VALUE|registry.WOW64_64KEY)
	if e != nil {
		return ErrSetup
	}
	defer func() { err = errors.Join(err, k.Close()) }()
	return put(k, value)
}

func decodeRecord(data []byte, out any) error {
	if len(data) == 0 || len(data) > 1024 || json.Unmarshal(data, out) != nil {
		return ErrSetup
	}
	canonical, e := json.Marshal(out)
	if e != nil || !bytes.Equal(data, canonical) {
		return ErrSetup
	}
	return nil
}
func readRecord(path string, out any) (err error) {
	k, e := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if e != nil {
		return ErrSetup
	}
	defer func() { err = errors.Join(err, k.Close()) }()
	var buf [1024]byte
	n, kind, e := k.GetValue("Record", buf[:])
	if e != nil || n <= 0 || n > len(buf) || kind != registry.BINARY {
		return ErrSetup
	}
	return decodeRecord(buf[:n], out)
}

// The approval ID is only read by a local administrator in a native
// confirmation dialog. It is deliberately absent from View and Health.
func recordApplication(id string) error {
	var previous string
	if !ingest.FullCollector(id) || readRecord(matchKey, &previous) != nil || previous != "" && previous != id {
		return ErrSetup
	}
	if previous == id {
		return nil
	}
	return setRecord(matchKey, id)
}
func PendingID() (string, error) {
	if !windows.GetCurrentProcessToken().IsElevated() || Inspect().State != Pending {
		return "", ErrSetup
	}
	var value string
	if readRecord(matchKey, &value) != nil || !ingest.FullCollector(value) {
		return "", ErrSetup
	}
	return value, nil
}

// ConfirmationDetails is for the fixed native administrator dialog only.
// Keep the address, application and generation out of View and Health. If
// the service is recreated during the read, do not pair two generations.
func ConfirmationDetails(pending bool) (address, application string, err error) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return "", "", ErrSetup
	}
	switch Inspect().State {
	case Absent, Unavailable, Stopping:
		return "", "", ErrSetup
	}
	var b, again Binding
	if readRecord(baseKey, &b) != nil || !b.Valid() {
		return "", "", ErrSetup
	}
	if pending {
		application, err = PendingID()
		if err != nil || Inspect().State != Pending {
			return "", "", ErrSetup
		}
	}
	if readRecord(baseKey, &again) != nil || again != b {
		return "", "", ErrSetup
	}
	if b.Domain != "" {
		return "https://" + b.Domain + ":8080  ·  " + b.IP.String(), application, nil
	}
	return "http://" + b.IP.String() + ":8080", application, nil
}
