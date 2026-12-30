// Package linuxupdate describes local, administrator-approved switches
// between two complete, independently verified Linux Full kits.
package linuxupdate

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
)

const (
	Format     = "observer-linux-amd64-upgrade-1"
	Current    = "1.106.6"
	Legacy     = "1.106.4"
	Manifest   = "SHA256SUMS"
	Document   = "UPDATE.json"
	PublicFile = "/etc/tailnet-observer/linux-update.pub"

	// ADR-0128: the only supported transition between different systemd
	// files adds NotifyAccess=main. It never authorizes an older target.
	legacy22a        = "c9f4a774c0882671b3c554d02e8eb79e60b8ebcbb3b0bf2483bb83b2b35e71a6"
	LegacyAgentUnit  = "d163fd6d3553eaae50e50af9059d2632752306d372c1e31f7ee609abb9b8fa9c"
	CurrentAgentUnit = "fb3d483c902dcd4e93aee701e685e478c1af651aab16874c33b8258b1daa2eea"
)

var (
	ErrKit           = errors.New("unexpected Linux Full inventory or revision")
	ErrAuthorization = errors.New("Linux update approval unavailable, expired or mismatched")
	digest           = regexp.MustCompile("^[0-9a-f]{64}$")
)

func SHA(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func good(s string) bool { return digest.MatchString(s) && strings.Trim(s, "0") != "" }

// The package inventory is fixed and ordered. No path comes from a
// downloaded document, not even a file that is merely being hashed.
func Members() []string {
	return strings.Fields("bin/tailscaled bin/tailscale bin/observer-agent-full bin/observer-migrate bin/tailnet-observer " +
		"BUILD.txt licenses/LICENSE licenses/NOTICE licenses/Go-LICENSE licenses/Tailscale-LICENSE licenses/Tailscale-PATENTS licenses/tailscale.md " +
		"README.md MIGRATION.md systemd/observer-tailscaled.service systemd/observer-agent-full.service " +
		"systemd/observer-migrate-recover.service systemd/observer-migrate-recover.timer " +
		".dockerignore Dockerfile compose.yaml preflight.sh check-full.sh setup.sh client.py tailnet-observer.desktop")
}
func Digests(manifest []byte) (map[string]string, error) {
	return parseDigests(manifest, Members())
}

// SourceDigests accepts the original 22a layout only for a byte-identical
// previous inventory. Do not infer the layout from a file count or a version.
func SourceDigests(manifest []byte, core string) (map[string]string, error) {
	if core != Current && core != Legacy {
		return nil, ErrKit
	}
	if core != Legacy || len(manifest) > 8192 || SHA(manifest) != legacy22a {
		return Digests(manifest)
	}
	var names []string
	for _, p := range Members() {
		if p != "licenses/LICENSE" && p != "licenses/NOTICE" {
			names = append(names, p)
		}
	}
	return parseDigests(manifest, names)
}

func parseDigests(manifest []byte, names []string) (map[string]string, error) {
	if len(manifest) > 8192 {
		return nil, ErrKit
	}
	lines := strings.Split(string(manifest), "\n")
	if len(lines) != len(names)+1 || lines[len(names)] != "" {
		return nil, ErrKit
	}
	files := make(map[string]string, len(names))
	for i, name := range names {
		sum, file, ok := strings.Cut(lines[i], "  ")
		if !ok || name != file || !good(sum) {
			return nil, ErrKit
		}
		files[name] = sum
	}
	return files, nil
}

// Approval binds the exact source kit too. A valid signature for another
// starting configuration cannot authorize a downgrade or move to this one.
type Approval struct {
	Format   string `json:"format"`
	Sequence uint64 `json:"sequence"`
	Issued   int64  `json:"issued"`
	Expires  int64  `json:"expires"`
	FromCore string `json:"from_core"`
	ToCore   string `json:"to_core"`
	Version  string `json:"version"`
	From     string `json:"from_manifest"`
	To       string `json:"to_manifest"`
}

func validRelease(tag string) bool {
	for _, name := range []string{"preview", "beta", "stable"} {
		if _, ok := buildversion.Parts(name, tag); ok {
			return true
		}
	}
	return false
}

// Accept the old Linux marker only for 1.106.4 kits from before versioned
// builds. Starting at 1.106.6 an update must advance its own channel.
func (a Approval) Advances(info []byte) bool {
	const prefix = "\nObserver release "
	n := bytes.Count(info, []byte(prefix))
	if n == 0 {
		return a.FromCore == Legacy
	}
	if n != 1 {
		return false
	}
	_, tail, _ := bytes.Cut(info, []byte(prefix))
	version, _, ok := bytes.Cut(tail, []byte("\n"))
	return ok && buildversion.Newer(a.Version, string(version))
}

func (a Approval) Canonical() ([]byte, error) {
	if a.Format != Format || a.Sequence == 0 || a.Issued <= 0 || a.Expires <= a.Issued || a.Expires-a.Issued > int64(30*24*time.Hour/time.Second) ||
		a.FromCore != Current && a.FromCore != Legacy || a.ToCore != Current || !validRelease(a.Version) || !good(a.From) || !good(a.To) || a.From == a.To {
		return nil, ErrAuthorization
	}
	data, err := json.Marshal(a)
	if err != nil {
		return nil, ErrAuthorization
	}
	return append(data, '\n'), nil
}

func (a Approval) UpdatesAgentUnit() bool {
	return a.FromCore == Legacy && a.ToCore == Current && a.From == legacy22a
}

func (a Approval) Matches(old, next []byte) error {
	if _, err := a.Canonical(); err != nil {
		return err
	}
	from, e1 := SourceDigests(old, a.FromCore)
	to, e2 := Digests(next)
	if e1 != nil || e2 != nil || SHA(old) != a.From || SHA(next) != a.To {
		return ErrKit
	}
	for _, name := range Members() {
		if name == "systemd/observer-agent-full.service" && a.UpdatesAgentUnit() {
			if from[name] != LegacyAgentUnit || to[name] != CurrentAgentUnit {
				return ErrKit
			}
			continue
		}
		if strings.HasPrefix(name, "systemd/") && from[name] != to[name] {
			return ErrKit
		}
	}
	if from["bin/tailscaled"] == to["bin/tailscaled"] && a.FromCore != a.ToCore {
		return ErrKit
	}
	return nil
}

func Verify(public, raw, sig []byte, now time.Time, expected string) (Approval, error) {
	var a Approval
	if len(raw) > 2048 || len(sig) != ed25519.SignatureSize || len(public) > 4096 || !bytes.HasPrefix(public, []byte("-----BEGIN PUBLIC KEY-----")) || bytes.Count(public, []byte("-----BEGIN ")) != 1 {
		return a, ErrAuthorization
	}
	p, other := pem.Decode(public)
	if p == nil || p.Type != "PUBLIC KEY" || len(p.Headers) != 0 || len(bytes.TrimSpace(other)) > 0 {
		return a, ErrAuthorization
	}
	k, err := x509.ParsePKIXPublicKey(p.Bytes)
	key, ok := k.(ed25519.PublicKey)
	if err != nil || !ok || len(key) != ed25519.PublicKeySize || len(bytes.Trim(key, "\x00")) == 0 || !ed25519.Verify(key, raw, sig) || json.Unmarshal(raw, &a) != nil {
		return Approval{}, ErrAuthorization
	}
	exact, err := a.Canonical()
	if err != nil || !bytes.Equal(exact, raw) || a.Issued > now.Unix() || now.Unix() >= a.Expires || expected != a.Version {
		return Approval{}, ErrAuthorization
	}
	return a, nil
}
