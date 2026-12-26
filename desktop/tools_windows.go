package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/drive"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

// Separate, opt-in transport. The refresh and VPN controls cannot enumerate
// accounts, receive files, put shares or change the file server address.
type toolTransport struct{ inner http.RoundTripper }

var (
	profileIDPattern = regexp.MustCompile("^[0-9a-f]{4}$")
	peerIDPattern    = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
)

func safeProfileID(id ipn.ProfileID) bool { return profileIDPattern.MatchString(string(id)) }
func safePeerID(id string) bool           { return ingest.ValidID(id) && peerIDPattern.MatchString(id) }

func toolPath(method string, u *url.URL) bool {
	if u == nil || u.Scheme != "http" || u.Host != apitype.LocalAPIHost || u.User != nil || u.Opaque != "" || u.Fragment != "" || u.ForceQuery || u.RawPath != "" {
		return false
	}
	switch method + " " + u.RequestURI() {
	case "GET /localapi/v0/profiles/current", "GET /localapi/v0/profiles/",
		"GET /localapi/v0/file-targets", "GET /localapi/v0/files/?waitsec=0",
		"GET /localapi/v0/drive/shares", "PUT /localapi/v0/drive/shares",
		"DELETE /localapi/v0/drive/shares", "PUT /localapi/v0/drive/fileserver-address":
		return true
	}
	if u.RawQuery != "" {
		return false
	}
	if v, ok := strings.CutPrefix(u.Path, "/localapi/v0/profiles/"); ok {
		return method == "POST" && safeProfileID(ipn.ProfileID(v))
	}
	if v, ok := strings.CutPrefix(u.Path, "/localapi/v0/files/"); ok {
		return (method == "GET" || method == "DELETE") && safeFileName(v)
	}
	if v, ok := strings.CutPrefix(u.Path, "/localapi/v0/file-put/"); ok {
		id, name, has := strings.Cut(v, "/")
		return method == "PUT" && has && safePeerID(id) && safeFileName(name)
	}
	return false
}

func (t toolTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !toolPath(req.Method, req.URL) || req.Host != "" && req.Host != apitype.LocalAPIHost ||
		req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || req.Context().Err() != nil {
		if req.Body != nil {
			return nil, errors.Join(errControl, req.Body.Close())
		}
		return nil, errControl
	}
	sending := req.Method == http.MethodPut && strings.HasPrefix(req.URL.Path, "/localapi/v0/file-put/")
	if sending && req.ContentLength == 0 && req.Body != nil {
		if req.Body.Close() != nil {
			return nil, errControl
		}
		req = req.Clone(req.Context())
		req.Body = http.NoBody
	}
	res, err := t.inner.RoundTrip(req)
	if err != nil {
		return nil, errControl
	}
	// Do not forward redirects or private LocalAPI error messages to the UI.
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, errors.Join(errControl, res.Body.Close())
	}
	// PushFile in the pinned client ignores receipt read errors and leaves
	// its body open. Require a complete, bounded response on this transport.
	if sending {
		n, readErr := io.Copy(io.Discard, io.LimitReader(res.Body, (64<<10)+1))
		if closeErr := res.Body.Close(); readErr != nil || closeErr != nil || n > 64<<10 || res.ContentLength > 0 && n != res.ContentLength || req.Context().Err() != nil {
			return nil, errControl
		}
		res.Body = http.NoBody
		res.ContentLength = 0
		return res, nil
	}
	if !strings.HasPrefix(req.URL.Path, "/localapi/v0/files/") || req.URL.RawQuery != "" || req.Method != "GET" {
		if res.ContentLength > 4<<20 {
			return nil, errors.Join(errControl, res.Body.Close())
		}
		res.Body = &limitedToolBody{ReadCloser: res.Body, left: 4 << 20}
	}
	return res, nil
}

type limitedToolBody struct {
	io.ReadCloser
	left int
}

func (r *limitedToolBody) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p[:min(len(p), r.left+1)])
	if n > r.left {
		return 0, errControl
	}
	r.left -= n
	return n, err
}

type toolAPI interface {
	ProfileStatus(context.Context) (ipn.LoginProfile, []ipn.LoginProfile, error)
	SwitchProfile(context.Context, ipn.ProfileID) error
	FileTargets(context.Context) ([]apitype.FileTarget, error)
	PushFile(context.Context, tailcfg.StableNodeID, int64, string, io.Reader) error
	WaitingFiles(context.Context) ([]apitype.WaitingFile, error)
	GetWaitingFile(context.Context, string) (io.ReadCloser, int64, error)
	DeleteWaitingFile(context.Context, string) error
	DriveShareList(context.Context) ([]*drive.Share, error)
	DriveShareSet(context.Context, *drive.Share) error
	DriveShareRemove(context.Context, string) error
	DriveSetServerAddr(context.Context, string) error
}

func toolClient(s windowsfull.Installation) *local.Client {
	tr := toolTransport{&http.Transport{DialContext: dialInstalled(s), DisableKeepAlives: true}}
	return &local.Client{Transport: tr, UseSocketOnly: true, OmitAuth: true}
}

type localTools struct {
	api        func(windowsfull.Installation) toolAPI
	choose     func(context.Context, choiceRequest) (int, error)
	pick       func(context.Context, string, bool) (string, error)
	shareName  func(context.Context, string) (string, error)
	detail     func(context.Context, localShare) error
	transfer   func(context.Context, string, int64, func(context.Context, func(int64)) string) string
	foreground func(context.Context) bool
}

func nativeTools() *localTools {
	return &localTools{
		api:    func(s windowsfull.Installation) toolAPI { return toolClient(s) },
		choose: chooseLocal, pick: pickFileSystem, shareName: askShareName, transfer: showTransfer,
		detail: func(ctx context.Context, item localShare) error {
			owner, err := activeWindow(ctx)
			if err != nil {
				return errControl
			}
			_, err = (&localReview{ctx: ctx, detail: &item}).show(owner)
			return err
		},
		foreground: func(ctx context.Context) bool {
			_, err := activeWindow(ctx)
			return err == nil && !windows.GetCurrentProcessToken().IsElevated()
		},
	}
}

type toolRun struct {
	d   *Desktop
	ctx context.Context
	o   *observation
	ui  *localTools
	api toolAPI
}

func (d *Desktop) runTool(ctx context.Context, o *observation, action string) string {
	ui := d.actions.tools
	if ui == nil || ui.api == nil || ui.foreground == nil || !ui.foreground(ctx) {
		return "tool-window"
	}
	x := toolRun{d: d, ctx: ctx, o: o, ui: ui, api: ui.api(o.state.service)}
	if x.api == nil || !x.fresh() {
		return "refresh"
	}
	switch action {
	case "file-send":
		return x.sendFile()
	case "file-receive":
		return x.receiveFile()
	case "account-switch":
		return x.switchAccount()
	case "drive-list", "drive-share", "drive-unshare", "drive-start", "drive-stop":
		return x.driveAction(action)
	default:
		return "unavailable"
	}
}
func (x toolRun) read(ctx context.Context) (controlState, bool) {
	check, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	s, api, err := x.d.actions.read(check)
	return s, err == nil && api != nil && check.Err() == nil && s.owner == x.o.state.owner && s.same(x.o.state)
}
func (x toolRun) fresh() bool {
	if x.ctx.Err() != nil || time.Since(x.o.at) > observationLifetime || !x.ui.foreground(x.ctx) {
		return false
	}
	_, ok := x.read(x.ctx)
	return ok && time.Since(x.o.at) <= observationLifetime && x.ui.foreground(x.ctx)
}
func (x toolRun) confirm(text string) string {
	if !x.ui.foreground(x.ctx) || x.d.actions.confirm == nil {
		return "tool-window"
	}
	ok, err := x.d.actions.confirm(x.ctx, text)
	if err != nil {
		return "tool-window"
	}
	if !ok {
		return "cancelled"
	}
	if !x.fresh() {
		return "refresh"
	}
	return ""
}
func (x toolRun) pickOne(q choiceRequest) (int, string) {
	if len(q.items) == 0 || len(q.items) > 512 || x.ui.choose == nil || !x.ui.foreground(x.ctx) {
		return -1, "tool-window"
	}
	i, err := x.ui.choose(x.ctx, q)
	if err != nil || i < -1 || i >= len(q.items) {
		return -1, "tool-window"
	}
	if i < 0 {
		return -1, "cancelled"
	}
	return i, ""
}

// Native confirmation text must not admit layout controls, directional
// overrides, fake headings or extra lines supplied by remote metadata.
func visibleText(v string, limit int) bool {
	return len(v) > 0 && len(v) <= limit && utf8.ValidString(v) && strings.TrimSpace(v) == v &&
		!strings.ContainsAny(v, "？「」") && strings.IndexFunc(v, func(c rune) bool { return !unicode.IsPrint(c) || unicode.Is(unicode.Cf, c) }) < 0
}

type accountOption struct {
	id            ipn.ProfileID
	node          tailcfg.StableNodeID
	name, network string
}

func accountOptions(ctx context.Context, api toolAPI, s controlState) (accountOption, []accountOption, bool) {
	var empty accountOption
	current, all, err := api.ProfileStatus(ctx)
	if err != nil || len(all) > 512 || s.user == "" || current.ID != s.profile || current.NodeID != s.node ||
		current.LocalUserID != s.user || !official(current.ControlURL) || ctx.Err() != nil {
		return empty, nil, false
	}
	seen := make(map[ipn.ProfileID]bool)
	var active accountOption
	var options []accountOption
	for _, p := range all {
		if seen[p.ID] {
			return empty, nil, false
		}
		seen[p.ID] = true
		if p.LocalUserID != s.user || !official(p.ControlURL) || !safeProfileID(p.ID) || !safePeerID(string(p.NodeID)) {
			continue
		}
		name := p.UserProfile.LoginName
		if name == "" {
			name = p.Name
		}
		network := p.NetworkProfile.DisplayNameOrDefault()
		if network == "" {
			network = p.NetworkProfile.MagicDNSName
		}
		if network == "" {
			network = "网络名称未提供"
		}
		if !visibleText(name, 160) || !visibleText(network, 140) {
			continue
		}
		choice := accountOption{p.ID, p.NodeID, name, network}
		if p.ID == s.profile {
			if p.NodeID != s.node || current.UserProfile.LoginName != p.UserProfile.LoginName || current.Name != p.Name ||
				current.NetworkProfile != p.NetworkProfile {
				return empty, nil, false
			}
			active = choice
		} else if p.NodeID != s.node {
			options = append(options, choice)
		}
	}
	if active.id == "" {
		return empty, nil, false
	}
	// Never present indistinguishable accounts as selectable.
	allNames := map[string]int{}
	for _, o := range append(slices.Clone(options), active) {
		allNames[strings.ToLower(o.name+"\n"+o.network)]++
	}
	for _, count := range allNames {
		if count > 1 {
			return empty, nil, false
		}
	}
	return active, options, true
}

func (x toolRun) switchAccount() string {
	current, options, ok := accountOptions(x.ctx, x.api, x.o.state)
	if !ok {
		return "profile-unavailable"
	}
	if len(options) == 0 {
		return "profile-empty"
	}
	request := choiceRequest{title: "切换 Tailscale 账号", intro: "当前账号  ·  " + current.name, accept: "下一步"}
	for _, p := range options {
		request.items = append(request.items, choiceItem{p.name, p.network})
	}
	i, reason := x.pickOne(request)
	if reason != "" {
		return reason
	}
	target := options[i]
	if reason = x.confirm("切换到「" + target.name + "」？\n\n所属网络  " + target.network + "\n\n将停止本窗口的采集与共享，切换 VPN 可能断开远程桌面。新账号需单独核对监控授权。"); reason != "" {
		return reason
	}
	check := func() bool {
		owner, candidates, ok := accountOptions(x.ctx, x.api, x.o.state)
		return ok && owner == current && slices.Contains(candidates, target) && x.fresh()
	}
	if !check() {
		return "refresh"
	}
	if m := x.d.monitor; m != nil {
		m.mu.Lock()
		child := m.child
		m.mu.Unlock()
		if child != x.o.monitor || child != nil && !sameOwner(child.owner, x.o.state) {
			return "refresh"
		}
		if child != nil {
			if !m.halt(child) {
				return "refresh"
			}
			select {
			case <-child.done:
			case <-time.After(10 * time.Second):
				return "profile-busy"
			case <-x.ctx.Done():
				return "profile-busy"
			}
			m.mu.Lock()
			drained := m.child == nil && m.status.State == "stopped"
			m.mu.Unlock()
			if !drained {
				return "profile-busy"
			}
		}
	}
	if !x.d.stopSharing() {
		return "profile-busy"
	}
	if !check() {
		return "profile-halted"
	}
	x.d.previous = nil
	x.d.trail = linkHistory{}
	ctx, cancel := context.WithTimeout(x.ctx, 15*time.Second)
	defer cancel()
	if x.api.SwitchProfile(ctx, target.id) != nil {
		return "profile-unknown"
	}
	// Only trust a fresh view, on the same service and OS user. Never
	// replay SwitchProfile or automatically launch a previous writer.
	for ctx.Err() == nil {
		s, api, err := x.d.actions.read(ctx)
		if err == nil && api != nil && s.service == x.o.state.service && s.user == x.o.state.user && s.profile == target.id && s.node == target.node {
			now, _, ok := accountOptions(ctx, x.api, s)
			if ok && now == target && ctx.Err() == nil {
				return "profile-changed"
			}
			return "profile-unknown"
		}
		if err == nil && (s.service != x.o.state.service || s.user != x.o.state.user || s.profile != current.id && s.profile != target.id) {
			return "profile-unknown"
		}
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
		}
	}
	return "profile-unknown"
}
