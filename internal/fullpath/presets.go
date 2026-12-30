package fullpath

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const (
	PresetLimit    = 8 << 10
	PresetLifetime = 30 * 24 * time.Hour
)

// A member comes from a local verified map, never a settings file. Key is
// the public node key, used transiently to invalidate reassigned devices.
type Member struct {
	Node, Key, Name string
	IP              netip.Addr
	Online          bool
}

// Book contains no transport or command. Its only output for a UI is
// a prefilled draft using handles supplied by the current local client.
type Book struct {
	self, scope string
	byID        map[string]string
	byPin       map[string]string
}

func fingerprint(parts ...string) string {
	sum := sha256.Sum256([]byte("observer-full/path-choice-v1\x00" + strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func NewBook(network, self, account string, members []Member) *Book {
	if !ingest.ValidID(network) || !ingest.ValidID(self) || !ingest.ValidID(account) || len(members) > ingest.MaxCorePeers {
		return nil
	}
	b := &Book{self: self, scope: fingerprint("owner", network, self, account), byID: map[string]string{}, byPin: map[string]string{}}
	ids, names, ips, keys := map[string]int{}, map[string]int{}, map[netip.Addr]int{}, map[string]int{}
	for _, m := range members {
		ids[m.Node]++
		names[strings.ToLower(m.Name)]++
		ips[m.IP.Unmap()]++
		keys[m.Key]++
	}
	for _, m := range members {
		if !m.Online || !ingest.ValidID(m.Node) || m.Node == self || len(m.Key) == 0 || len(m.Key) > 256 || strings.ContainsRune(m.Key, 0) ||
			!ingest.ValidHost(m.Name) || !m.IP.Is4() || !protocol.IsTailnetIP(m.IP) || ids[m.Node] != 1 || names[strings.ToLower(m.Name)] != 1 || ips[m.IP] != 1 || keys[m.Key] != 1 {
			continue
		}
		pin := fingerprint("member", b.scope, m.Node, m.Key, m.Name, m.IP.String())
		b.byPin[pin] = m.Node
		b.byID[m.Node] = pin
	}
	return b
}

func (b *Book) StorageID() string {
	if b == nil {
		return ""
	}
	return b.scope
}

type presetRecord struct {
	Mode   string   `json:"mode"`
	Peer   string   `json:"peer"`
	Relays []string `json:"relays"`
	Saved  int64    `json:"saved"`
}
type presetFile struct {
	Version int            `json:"version"`
	Scope   string         `json:"scope"`
	Records []presetRecord `json:"records"`
}

type Preset struct {
	Mode   string   `json:"mode"`
	Peer   string   `json:"peer"`
	Relays []string `json:"relays"`
}
type Presets struct {
	Items  []Preset `json:"items"`
	Hidden int      `json:"hidden"`
}

func (b *Book) empty() presetFile {
	return presetFile{Version: 1, Scope: b.scope, Records: []presetRecord{}}
}
func (b *Book) Empty() ([]byte, error) {
	if b == nil {
		return nil, ErrUnavailable
	}
	return json.Marshal(b.empty())
}

func validDigest(v string) bool {
	if len(v) != sha256.Size*2 || v != strings.ToLower(v) {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}
func (b *Book) decode(raw []byte, now time.Time) (presetFile, error) {
	var f presetFile
	if b == nil || now.IsZero() || now.Unix() <= 0 {
		return f, ErrUnavailable
	}
	if raw == nil {
		return b.empty(), nil
	}
	if len(raw) > PresetLimit || json.Unmarshal(raw, &f) != nil || f.Version != 1 || f.Scope != b.scope || f.Records == nil || len(f.Records) > MaxPeers {
		return presetFile{}, ErrUnavailable
	}
	// Canonical bytes exclude extra fields, duplicates and permissive JSON
	// aliasing. File integrity by itself never grants path authority.
	if encoded, err := json.Marshal(f); err != nil || !bytes.Equal(raw, encoded) {
		return presetFile{}, ErrUnavailable
	}
	seen := map[string]bool{}
	for _, r := range f.Records {
		c := Change{Self: b.scope, Peer: r.Peer, Mode: r.Mode, Relays: r.Relays}
		if !validDigest(r.Peer) || seen[r.Peer] || r.Mode == "off" || !c.Valid() || r.Saved <= 0 || r.Saved > now.Unix() {
			return presetFile{}, ErrUnavailable
		}
		seen[r.Peer] = true
		for _, v := range r.Relays {
			if !validDigest(v) {
				return presetFile{}, ErrUnavailable
			}
		}
	}
	return f, nil
}
func (r presetRecord) expired(now time.Time) bool {
	return now.Unix()-r.Saved >= int64(PresetLifetime/time.Second)
}

// Save reads a verified current choice, not a request from the UI. A new
// choice for the same peer replaces only its preset. No silent evictions.
func (b *Book) Save(raw []byte, s Snapshot, peer string, now time.Time) ([]byte, error) {
	f, err := b.decode(raw, now)
	if err != nil || !s.valid(b.self, now) || b.byID[peer] == "" {
		return nil, ErrUnavailable
	}
	i := slices.IndexFunc(s.Paths, func(p Path) bool { return p.Peer == peer })
	if i < 0 || !s.Paths[i].fresh(now) {
		return nil, ErrUnavailable
	}
	p := s.Paths[i]
	r := presetRecord{Peer: b.byID[peer], Mode: p.Mode, Saved: now.Unix()}
	for _, relay := range p.Relays {
		if b.byID[relay.ID] == "" {
			return nil, ErrUnavailable
		}
		r.Relays = append(r.Relays, b.byID[relay.ID])
	}
	f.Records = slices.DeleteFunc(f.Records, func(existing presetRecord) bool { return existing.Peer == r.Peer || existing.expired(now) })
	if len(f.Records) >= MaxPeers {
		return nil, ErrUnavailable
	}
	f.Records = append(f.Records, r)
	out, err := json.Marshal(f)
	if err != nil || len(out) > PresetLimit {
		return nil, ErrUnavailable
	}
	return out, nil
}

// List cannot apply a preset. Missing, duplicate or expired bindings never
// produce even a partial preset (in particular, never a smaller trust list).
func (b *Book) List(raw []byte, refs map[string]string, now time.Time) (*Presets, error) {
	f, err := b.decode(raw, now)
	if err != nil {
		return nil, err
	}
	unique := map[string]int{}
	for _, v := range refs {
		unique[v]++
	}
	resolve := func(pin string) string {
		node := b.byPin[pin]
		v := refs[node]
		if node == "" || v == "" || v == node || unique[v] != 1 {
			return ""
		}
		return v
	}
	result := &Presets{Items: []Preset{}}
	for _, r := range f.Records {
		item := Preset{Mode: r.Mode, Peer: resolve(r.Peer)}
		for _, pin := range r.Relays {
			item.Relays = append(item.Relays, resolve(pin))
		}
		if item.Peer == "" || slices.Contains(item.Relays, "") || r.expired(now) {
			result.Hidden++
			continue
		}
		result.Items = append(result.Items, item)
	}
	return result, nil
}
