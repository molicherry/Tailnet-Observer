package androidfull

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"testing"
	"time"
)

type person struct {
	*fakeCore
	dropped    []byte
	sent       []byte
	failDelete bool
	deleted    atomic.Bool
	block      chan struct{}
	profile    string
}

func (p *person) listProfiles(context.Context) ([]loginChoice, error) {
	return []loginChoice{{"original", "second", "user A", true}, {"candidate", "next", "user B", false}}, nil
}
func (p *person) switchTo(ctx context.Context, id string) error { p.profile = id; return ctx.Err() }
func (p *person) files() filesAPI                               { return p }
func (p *person) WaitingFiles(context.Context) ([]apitype.WaitingFile, error) {
	return []apitype.WaitingFile{{Name: "sample.txt", Size: int64(len(p.dropped))}, {Name: "../unsafe", Size: 7}}, nil
}
func (p *person) FileTargets(context.Context) ([]apitype.FileTarget, error) {
	return []apitype.FileTarget{{Node: &tailcfg.Node{StableID: "srv", User: 37}, PeerAPIURL: "http://100.64.0.1:8081"}}, nil
}
func (p *person) PushFile(ctx context.Context, id tailcfg.StableNodeID, n int64, name string, r io.Reader) error {
	if id != "srv" || name != "example.txt" {
		return errUnavailable
	}
	if p.block != nil {
		close(p.block)
		<-ctx.Done()
		return ctx.Err()
	}
	data, err := io.ReadAll(r)
	if err != nil || int64(len(data)) != n {
		return errUnavailable
	}
	p.sent = data
	return nil
}
func (p *person) GetWaitingFile(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	if name != "sample.txt" {
		return nil, 0, errUnavailable
	}
	return io.NopCloser(bytes.NewReader(p.dropped)), int64(len(p.dropped)), nil
}
func (p *person) DeleteWaitingFile(ctx context.Context, name string) error {
	if p.failDelete || name != "sample.txt" {
		return errUnavailable
	}
	p.deleted.Store(true)
	return ctx.Err()
}

func personalClient(t *testing.T) (*Client, *person) {
	t.Helper()
	s := optionStatus(t)
	o := s.options["srv"]
	o.TaildropTarget = ipnstate.TaildropTargetAvailable
	s.options["srv"] = o
	f := &person{fakeCore: &fakeCore{s: s, f: sampleFrame()}, dropped: []byte("test data")}
	ctx, cancel := context.WithCancel(t.Context())
	c := &Client{ctx: ctx, cancel: cancel, engine: f, root: t.TempDir(), device: NewDevice(), online: true}
	v := c.Refresh()
	if v.Plan == nil {
		t.Fatal("plan missing")
	}
	c.attached = v.Plan.ID
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	})
	return c, f
}
func TestPrivateProfileChange(t *testing.T) {
	c, f := personalClient(t)
	v := c.Tools()
	if v.Account != "user A" || len(v.Profiles) != 1 || v.Profiles[0].Name != "user B" || v.Profiles[0].Key == "candidate" {
		t.Fatal("incorrect account projection")
	}
	if perform(c, action{Session: v.Session, Kind: "switch", Key: "candidate"}) == nil {
		t.Fatal("unbound profile")
	}
	if err := atomicFile(filepath.Join(c.root, "enabled.json"), []byte("previous")); err != nil {
		t.Fatal(err)
	}
	if err := perform(c, action{Session: v.Session, Kind: "switch", Key: v.Profiles[0].Key}); err != nil {
		t.Fatal(err)
	}
	if f.profile != "candidate" || c.monitor != nil || c.handle != "" || c.attached != 0 || c.Refresh().State != "profileMismatch" {
		t.Fatal("unsafe profile switch")
	}
	if _, err := os.Stat(filepath.Join(c.root, "enabled.json")); !os.IsNotExist(err) {
		t.Fatal("left auto report enabled")
	}
	f.s.Self = "next"
	if w := c.Refresh(); w.State != "attach" || w.Session == v.Session || w.Report.State != "off" {
		t.Fatal("reused prior binding")
	}
	if perform(c, action{Session: v.Session, Kind: "addAccount"}) == nil {
		t.Fatal("stale action")
	}
	raw, err := json.Marshal(c.Refresh())
	if err != nil || bytes.Contains(raw, []byte("sample.txt")) || bytes.Contains(raw, []byte("user A")) {
		t.Fatal("personal labels in background view")
	}
}
func transferInput(t *testing.T, c *Client, a action, content string) (string, error) {
	t.Helper()
	f, err := os.CreateTemp(c.root, "chosen-")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, content); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	err = c.Transfer(string(raw), f)
	if err != nil && !errors.Is(f.Close(), os.ErrClosed) {
		t.Fatal("descriptor left open")
	}
	return f.Name(), err
}
func awaitTransfer(t *testing.T, c *Client, state string) {
	t.Helper()
	select {
	case <-c.transfer.done:
		if c.transfer.view().State != state {
			t.Fatal(c.transfer.view().State, state)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hung file transfer")
	}
}
func TestTaildropVerifiedPickerAndInbox(t *testing.T) {
	c, p := personalClient(t)
	v := c.Tools()
	if len(v.Targets) != 1 || len(v.Waiting) != 1 || !v.DropAvailable || !v.InboxAvailable {
		t.Fatal("file projection")
	}
	send := action{Session: v.Session, Kind: "send", Key: v.Targets[0].Key, Name: "example.txt"}
	if _, err := transferInput(t, c, send, "synthetic"); err != nil {
		t.Fatal(err)
	}
	awaitTransfer(t, c, "sent")
	if string(p.sent) != "synthetic" {
		t.Fatal("payload")
	}
	o := p.s.options["srv"]
	o.UserID++
	p.s.options["srv"] = o
	if _, err := transferInput(t, c, send, "synthetic"); err == nil {
		t.Fatal("sent across owner change")
	}
	save := action{Session: v.Session, Kind: "save", Key: v.Waiting[0].Key, Name: v.Waiting[0].Name}
	if _, err := transferInput(t, c, save, "existing"); err == nil {
		t.Fatal("accepted a nonempty destination")
	}
	p.failDelete = true
	dst, err := transferInput(t, c, save, "")
	if err != nil {
		t.Fatal(err)
	}
	awaitTransfer(t, c, "savedPending")
	b, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(b, p.dropped) || p.deleted.Load() {
		t.Fatal("lost original")
	}
	p.failDelete = false
	if _, err := transferInput(t, c, save, ""); err != nil {
		t.Fatal(err)
	}
	awaitTransfer(t, c, "saved")
	if !p.deleted.Load() {
		t.Fatal("did not acknowledge saved file")
	}
	p.dropped = append(p.dropped, 0)
	if _, err := transferInput(t, c, save, ""); err == nil {
		t.Fatal("accepted stale picker")
	}
	for _, bad := range []string{"..", "", ".hidden", "../bad", "unsafe\\file", "a:b", "bad\nfile", "a.partial", "abc\u202etxt", "bad.deleted", strings.Repeat("a", 241)} {
		if safeName(bad) {
			t.Fatal("unsafe filename")
		}
	}
}
func TestTaildropCancelBeforeSwitch(t *testing.T) {
	c, p := personalClient(t)
	p.block = make(chan struct{})
	v := c.Tools()
	send := action{Session: v.Session, Kind: "send", Key: v.Targets[0].Key, Name: "example.txt"}
	if _, err := transferInput(t, c, send, "test"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.block:
	case <-time.After(3 * time.Second):
		t.Fatal("send not started")
	}
	if perform(c, action{Session: v.Session, Kind: "switch", Key: v.Profiles[0].Key}) == nil {
		t.Fatal("switched during transfer")
	}
	if err := perform(c, action{Session: v.Session, Kind: "cancelTransfer"}); err != nil {
		t.Fatal(err)
	}
	awaitTransfer(t, c, "canceled")
}
