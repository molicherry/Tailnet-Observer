package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/fullpath"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type presetStore interface {
	read(string) ([]byte, error)
	write(string, []byte) error
}

// Only store canonical, bounded local fingerprints. DPAPI is bound to the
// current Windows account, never the computer-wide scope of the VPN service.
const presetRegistry = `Software\Tailnet Observer\PathPresets`

type userPresets struct {
	scope         string
	sealed, plain []byte
}

func protectPresets(key string, data []byte, seal bool) ([]byte, error) {
	if len(key) != 64 || len(data) == 0 || len(data) > 16<<10 {
		return nil, errControl
	}
	salt := []byte("Tailnet Observer/PathPresets/v1/" + key)
	entropy := windows.DataBlob{Size: uint32(len(salt)), Data: &salt[0]}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil || out.Data == nil {
		return nil, errControl
	}
	buf := unsafe.Slice(out.Data, out.Size)
	result := bytes.Clone(buf)
	clear(buf)
	if _, err := windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data)))); err != nil {
		clear(result)
		return nil, errControl
	}
	return result, nil
}
func (p *userPresets) read(scope string) ([]byte, error) {
	if len(scope) != 64 {
		return nil, errControl
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, presetRegistry, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		*p = userPresets{}
		return nil, nil
	}
	if err != nil {
		return nil, errControl
	}
	buf := make([]byte, 16<<10)
	n, typ, err := k.GetValue(scope, buf)
	if k.Close() != nil {
		return nil, errControl
	}
	if errors.Is(err, registry.ErrNotExist) {
		*p = userPresets{}
		return nil, nil
	}
	if err != nil || typ != registry.BINARY || n <= 0 || n > len(buf) {
		return nil, errControl
	}
	if p.scope == scope && bytes.Equal(p.sealed, buf[:n]) {
		return bytes.Clone(p.plain), nil
	}
	plain, err := protectPresets(scope, buf[:n], false)
	if err != nil || len(plain) > fullpath.PresetLimit {
		return nil, errControl
	}
	*p = userPresets{scope: scope, sealed: buf[:n], plain: plain}
	return bytes.Clone(plain), nil
}
func (p *userPresets) write(scope string, data []byte) error {
	if len(data) > fullpath.PresetLimit {
		return errControl
	}
	sealed, err := protectPresets(scope, data, true)
	if err != nil {
		return errControl
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, presetRegistry, registry.SET_VALUE)
	if err != nil {
		return errControl
	}
	err = k.SetBinaryValue(scope, sealed)
	if k.Close() != nil || err != nil {
		return errControl
	}
	*p = userPresets{}
	check, err := p.read(scope)
	if err != nil || !bytes.Equal(data, check) {
		return errControl
	}
	return nil
}

func desktopBook(s controlState) *fullpath.Book {
	if s.owner == 0 || s.user == "" || s.profile == "" || !s.prefs.want || s.prefs.shields || s.state != "Running" {
		return nil
	}
	members := make([]fullpath.Member, 0, len(s.pathPeers))
	for _, m := range s.pathPeers {
		if m.pub.IsZero() {
			continue
		}
		members = append(members, fullpath.Member{Node: m.id, IP: m.ip, Name: m.name, Key: m.pub.String(), Online: m.online})
	}
	return fullpath.NewBook(s.surveyNetwork, string(s.node), "p"+string(s.profile)+"-u"+strconv.FormatUint(uint64(s.owner), 10), members)
}
func (d *Desktop) listPresets(s controlState, refs map[string]string) *fullpath.Presets {
	if d.pathPresets == nil {
		return nil
	}
	b := desktopBook(s)
	if b == nil {
		return nil
	}
	raw, err := d.pathPresets.read(b.StorageID())
	if err != nil {
		return nil
	}
	v, err := b.List(raw, refs, time.Now())
	if err != nil {
		return nil
	}
	return v
}

func (d *Desktop) editPresets(ctx context.Context, o *observation, raw string) string {
	b := desktopBook(o.state)
	if b == nil || d.pathPresets == nil || o.path == nil {
		return "unavailable"
	}
	key := b.StorageID()
	old, err := d.pathPresets.read(key)
	if err != nil {
		return "path-store-error"
	}
	erase := raw == "path:clear"
	var proposed []byte
	var peer pathMember
	message := "清除本机当前账号和网络的全部选路预设？现有连接和选路设置保持不变。"
	if erase {
		if old == nil {
			return "unavailable"
		}
		proposed, err = b.Empty()
	} else {
		var ok bool
		peer, ok = o.path.byHandle[strings.TrimPrefix(raw, "path:save:")]
		if !ok || !peer.online {
			return "unavailable"
		}
		active, ok := o.path.snapshot.Choice(peer.id)
		if !ok {
			return "refresh"
		}
		var labels []string
		for _, id := range active.Relays {
			for _, m := range o.path.byHandle {
				if m.online && m.id == id {
					labels = append(labels, m.name)
				}
			}
		}
		if len(labels) != len(active.Relays) {
			return "refresh"
		}
		mode := map[string]string{"manual": "手动指定", "auto": "自动择优", "assist": "配合对端"}[active.Mode]
		message = "将 " + peer.name + " 的本轮设置保存到本机？\n\n" + mode + " · " + strings.Join(labels, "、") + "\n保留 30 天。下次只填入选择，仍需确认才会应用。"
		proposed, err = b.Save(old, o.path.snapshot, peer.id, time.Now())
	}
	if err != nil {
		return "path-store-error"
	}
	ok, err := d.actions.confirm(ctx, message)
	if err != nil {
		return "unavailable"
	}
	if !ok {
		return "cancelled"
	}
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	current, api, err := d.actions.read(check)
	fresh := desktopBook(current)
	if err != nil || fresh.StorageID() != key || !current.same(o.state) || !slices.Equal(current.pathPeers, o.state.pathPeers) {
		return "refresh"
	}
	if !erase {
		connector, ok := api.(pathAPI)
		if !ok {
			return "unavailable"
		}
		state, err := connector.readPaths(check, string(current.node))
		if err != nil || !state.SameChoice(o.path.snapshot, peer.id) {
			return "refresh"
		}
		proposed, err = fresh.Save(old, state, peer.id, time.Now())
		if err != nil {
			return "refresh"
		}
	}
	prior, err := d.pathPresets.read(key)
	if err != nil || !bytes.Equal(prior, old) || check.Err() != nil || time.Since(o.at) > observationLifetime {
		return "refresh"
	}
	if d.pathPresets.write(key, proposed) != nil {
		return "path-store-error"
	}
	if erase {
		return "path-cleared"
	}
	return "path-saved"
}
