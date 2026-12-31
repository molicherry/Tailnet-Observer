package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/migrationcheck"
)

const (
	legacyFullVersion = "1.106.4-observer-full"
	fullVersion       = "1.106.6-observer-full"
)

// Same service template in both pinned v1.106.4 and v1.106.6 sources.
// A modified unit may select a different state backend when restarted.
func stockUnit(data []byte) bool {
	return hash(data) == "b975caad21103ab3086998b56e0003181e7473819921226bb22d243a4df7e7f6"
}

func decodeJournal(raw []byte) (transaction, error) {
	var t transaction
	if len(raw) > 8192 || json.Unmarshal(raw, &t) != nil || (t.Schema != schema && t.Schema != linuxPreserveSchema) || !t.valid() {
		return transaction{}, errInvalid
	}
	// Require the exact canonical encoding. Unknown, duplicate, missing
	// or conflicting fields must never authorize any service transition.
	canonical, err := json.Marshal(t)
	if err != nil || !bytes.Equal(raw, canonical) {
		return transaction{}, errInvalid
	}
	return t, nil
}

var (
	errVersion = errors.New("unsupported version, refusing an unknown build or a downgrade")
	errFormat  = errors.New("expected a registered, unsealed local file store, cannot migrate this format")
	errCustom  = errors.New("custom daemon settings, network roles or a nonstandard client require a separate migration plan")
)

// The same-device Windows trial narrows this range further. Never silently
// offer a downgrade, an unstable track or a vendor build.
func nativeVersion(v string) bool {
	return nativeVersionFor(runtime.GOOS, v) || (runtime.GOOS == "linux" && currentLinuxRelease(v))
}

func nativeVersionFor(platform, v string) bool {
	return migrationcheck.NativeVersionFor(platform, v)
}

// The pinned upstream file store uses an outer map of opaque JSON strings.
// Inspect only the container. Never decode a profile or unseal any value.
type opaque bool

func (o *opaque) UnmarshalJSON(b []byte) error {
	if len(b) < 2 || b[0] != '"' {
		return errFormat
	}
	*o = len(b) > 2
	return nil
}

func fileStore(data []byte) bool {
	return validFileStore(data, false)
}

func validFileStore(data []byte, requireProfiles bool) bool {
	decoder := json.NewDecoder(bytes.NewReader(data))
	tok, e := decoder.Token()
	if e != nil || tok != json.Delim('{') {
		return false
	}
	keys := map[string]opaque{}
	for decoder.More() {
		tok, e = decoder.Token()
		k, ok := tok.(string)
		if !ok || e != nil || k == "" {
			return false
		}
		if _, duplicate := keys[k]; duplicate {
			return false
		}
		var value opaque
		if decoder.Decode(&value) != nil {
			return false
		}
		keys[k] = value
	}
	tok, e = decoder.Token()
	if e != nil || tok != json.Delim('}') || len(bytes.TrimSpace(data[decoder.InputOffset():])) != 0 {
		return false
	}
	machine := bool(keys["_machinekey"])
	_, key := keys["key"]
	_, nonce := keys["nonce"]
	_, sealed := keys["data"]
	return machine && !key && !nonce && !sealed && (!requireProfiles || bool(keys["_profiles"]))
}

type localStatus = migrationcheck.Status
type preferences = migrationcheck.Preferences
type opaqueEntry = migrationcheck.OpaqueEntry

func identify(st localStatus, p preferences, kernel []netip.Addr, now time.Time) (identity, error) {
	issues := migrationcheck.CheckStatus(st, now) | migrationcheck.CheckPreferences(p)
	if issues&migrationcheck.SessionIssues != 0 {
		return identity{}, errIdentity
	}
	if issues&migrationcheck.RoleIssues != 0 {
		return identity{}, errCustom
	}
	if migrationcheck.CheckAddresses(st.TailscaleIPs, kernel) != 0 {
		return identity{}, errIdentity
	}
	return identity{
		Node: hash([]byte(st.Self.ID)), Network: hash([]byte(st.CurrentTailnet.StableID)),
		Policy: policy{DNS: p.CorpDNS, Routes: p.RouteAll, SSH: p.RunSSH, Shields: p.ShieldsUp, MagicDNS: st.CurrentTailnet.MagicDNSEnabled},
	}, nil
}

// Require the standard package arguments, not just a process called
// tailscaled. Never return raw arguments or the defaults file to the caller.
func defaultPort(data []byte) (string, error) {
	port := ""
	flags := false
	for line := range bytes.Lines(data) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		switch {
		case bytes.HasPrefix(line, []byte("PORT=")) && port == "":
			port = string(line[len("PORT="):])
			if len(port) >= 2 && port[0] == '"' && port[len(port)-1] == '"' {
				port = port[1 : len(port)-1]
			}
			n, err := strconv.ParseUint(port, 10, 16)
			if err != nil || strconv.FormatUint(n, 10) != port {
				return "", errCustom
			}
		case bytes.Equal(line, []byte(`FLAGS=""`)) && !flags:
			flags = true
		default:
			return "", errCustom
		}
	}
	if !flags || port == "" {
		return "", errCustom
	}
	return port, nil
}

func expectedArgs(full bool, port string) []byte {
	args := []string{oldBinary, "--state=" + oldState, "--socket=" + socketPath, "--port=" + port}
	if full {
		args = []string{fullBinary, "--tun=tailscale0", "--statedir=" + newDir, "--socket=" + socketPath, "--port=0"}
	}
	return []byte(strings.Join(args, "\x00") + "\x00")
}
