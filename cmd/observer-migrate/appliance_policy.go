package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	bbRoot     = "/opt/observer-busybox"
	bbOperator = bbRoot + "/observer-migrate"
	bbAgent    = bbRoot + "/observer-agent-full"
	bbControl  = "/var/lib/observer-busybox"
	bbWriters  = "/var/lib/observer-busybox-writers"
	bbUser     = "observer-full"
	bbStock    = "/usr/local/bin/tailscaled"
	bbStockPID = "/run/tailscaled.pid"
	bbInit     = "/etc/init.d"
	bbService  = "S98tailscale"
	bbPort     = "--port=41641"
	bbWatch    = "supervise"
)

var (
	errBBGuard    = errors.New("independent BusyBox watchdog is not ready, use the recovery console")
	errBBBoot     = errors.New("unsupported or changed BusyBox startup policy, no startup file will be overwritten")
	errBBWriter   = errors.New("check the dedicated observer-full account, target, approval and private writer directory")
	errBBPlatform = errors.New("use the installed ARM64 operator on the verified BusyBox host as local root")
	errBBConsole  = errors.New("a private independent terminal and the current run ID are required")
	errBBStart    = errors.New("the expected Full daemon did not start with its private state")
)

func bbSupports(version string, preserve bool) bool {
	if currentLinuxRelease(version) {
		return true
	}
	return !preserve && nativeVersionFor("linux", version) &&
		(version == "1.106.4" || strings.HasPrefix(version, "1.106.4-t"))
}

func bbStockTarget(link string) bool {
	switch link {
	case "tailscale", "../init.d/tailscale", bbInit + "/tailscale":
		return true
	}
	return false
}

// A new transaction always gets a new writer root, including after a rollback.
// Only public pairing parameters are accepted. No shell, token or auth key.
func bbJoinTarget(a []string) bool {
	if (len(a) != 3 && len(a) != 5) || !ingest.ValidID(a[1]) || !ingest.ValidID(a[2]) {
		return false
	}
	ip, err := netip.ParseAddr(a[0])
	if err != nil || !protocol.IsTailnetIP(ip) || ip.Is4In6() || ip.String() != a[0] {
		return false
	}
	if len(a) == 3 {
		return ip.Is4()
	}
	d := a[4]
	if a[3] != "--https" || len(d) > 253 || d != strings.ToLower(d) || d == "ts.net" || strings.HasSuffix(d, ".ts.net") {
		return false
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 || strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return false
	}
	for _, label := range labels {
		if !ingest.ValidHost(label) {
			return false
		}
	}
	return true
}

type bbAccount struct{ uid, gid uint32 }

func bbNumber(s string) (uint32, bool) {
	v, e := strconv.ParseUint(s, 10, 32)
	return uint32(v), e == nil && v > 0 && v < 65534 && strconv.FormatUint(v, 10) == s
}

// Read only local account records. A duplicate UID, shared group, interactive
// shell or extra group membership is a deployment error, never a root fallback.
func bbAccountFor(passwd, groups []byte) (bbAccount, error) {
	var a bbAccount
	for line := range bytes.Lines(passwd) {
		f := bytes.Split(bytes.TrimSuffix(line, []byte{'\n'}), []byte{':'})
		if string(f[0]) != bbUser {
			continue
		}
		if a.uid != 0 || len(f) != 7 || (string(f[6]) != "/bin/false" && string(f[6]) != "/sbin/nologin" && string(f[6]) != "/usr/sbin/nologin") {
			return bbAccount{}, errBBWriter
		}
		uid, x := bbNumber(string(f[2]))
		gid, y := bbNumber(string(f[3]))
		if !x || !y {
			return bbAccount{}, errBBWriter
		}
		a = bbAccount{uid, gid}
	}
	if a.uid == 0 {
		return a, errBBWriter
	}
	for line := range bytes.Lines(passwd) {
		f := bytes.Split(line, []byte{':'})
		if len(f) < 4 || string(f[0]) == bbUser {
			continue
		}
		if u, _ := strconv.ParseUint(string(f[2]), 10, 32); u == uint64(a.uid) {
			return bbAccount{}, errBBWriter
		}
		if g, _ := strconv.ParseUint(string(f[3]), 10, 32); g == uint64(a.gid) {
			return bbAccount{}, errBBWriter
		}
	}
	found := false
	for line := range bytes.Lines(groups) {
		f := bytes.Split(bytes.TrimSuffix(line, []byte{'\n'}), []byte{':'})
		if len(f) != 4 {
			continue
		}
		g, _ := strconv.ParseUint(string(f[2]), 10, 32)
		if string(f[0]) == bbUser || g == uint64(a.gid) {
			if found || g != uint64(a.gid) || string(f[0]) != bbUser || len(f[3]) > 0 && string(f[3]) != bbUser {
				return bbAccount{}, errBBWriter
			}
			found = true
		} else {
			for _, member := range bytes.Split(f[3], []byte{','}) {
				if string(member) == bbUser {
					return bbAccount{}, errBBWriter
				}
			}
		}
	}
	if !found {
		return bbAccount{}, errBBWriter
	}
	return a, nil
}

// Do not turn slow control-plane convergence, an unreachable receiver or
// a failed writer into a VPN rollback. Only repeated *absent core* starts
// exhaust the boot recovery budget. A healthy interval replenishes it.
type bbFailures struct {
	attempts int
	next, up time.Time
}

func (b *bbFailures) healthy(now time.Time) {
	if b.up.IsZero() {
		b.up = now
	}
	if now.Sub(b.up) >= time.Minute {
		*b = bbFailures{up: b.up}
	}
}

func (b *bbFailures) absent(now time.Time) (start, exhausted bool) {
	b.up = time.Time{}
	if now.Before(b.next) {
		return false, false
	}
	if b.attempts >= maxAttempts {
		return false, true
	}
	b.next = now.Add(time.Duration(1<<b.attempts) * 5 * time.Second)
	b.attempts++
	return true, false
}

func bbMatch(t transaction, id identity) bool {
	return t.Candidate != "" && id.Node == t.Candidate && id.Network == t.Original.Identity.Network &&
		id.Policy == t.Original.Identity.Policy && id.Addresses == t.Original.Identity.Addresses && id.Device == t.Original.Identity.Device
}

// This dispatch deliberately handles both a live watch and the first
// post-boot tick. In particular an uncommitted reboot NEVER starts Full.
func bbDispatch(ctx context.Context, m machine, t *transaction, run string, committedStep func() error) (done bool, err error) {
	if !t.valid() || t.ID != run {
		return true, errInvalid
	}
	switch t.Phase {
	case restored, rescue:
		return true, nil
	case committed:
		err = committedStep()
	default:
		err = execute(ctx, m, t, command{action: "watch"})
	}
	return t.Phase == restored || t.Phase == rescue, err
}
