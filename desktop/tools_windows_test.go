package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/drive"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

type toolFixture struct {
	t                       *testing.T
	d                       *Desktop
	f                       *fakeLocal
	pick                    string
	choices                 []int
	cold                    bool
	beforeTransfer          func()
	progress                int64
	offered                 []apitype.FileTarget
	sent                    bytes.Buffer
	name                    string
	to                      tailcfg.StableNodeID
	queue                   []apitype.WaitingFile
	payload                 string
	noDelete, badReceipt    bool
	gets, deletes, switches int
	switched                ipn.ProfileID
	mu                      sync.Mutex
	account                 ipn.LoginProfile
	accounts                []ipn.LoginProfile
	shares                  []*drive.Share
	address                 string
	deny, failBridge        bool
}

func toolSetup(t *testing.T) *toolFixture {
	t.Helper()
	d, f, _ := testDesktop(t, "Running", ipn.Prefs{WantRunning: true})
	f.state.node = "sample-node"
	f.state.user = "fixture"
	f.state.profile = "a001"
	f.state.owner = 17
	a := ipn.LoginProfile{ID: "a001", NodeID: f.state.node, LocalUserID: f.state.user, UserProfile: tailcfg.UserProfile{LoginName: "first"}, NetworkProfile: ipn.NetworkProfile{DisplayName: "blue"}}
	b := ipn.LoginProfile{ID: "a002", NodeID: "other-node", LocalUserID: f.state.user, UserProfile: tailcfg.UserProfile{LoginName: "second"}, NetworkProfile: ipn.NetworkProfile{MagicDNSName: "sample.invalid"}}
	active := true
	fixture := &toolFixture{t: t, d: d, f: f, account: a, accounts: []ipn.LoginProfile{a, b},
		offered: []apitype.FileTarget{{Node: &tailcfg.Node{StableID: "target-1", Name: "studio.example.invalid.", Online: &active, User: 17}}}}
	d.actions.tools = &localTools{
		api:        func(windowsfull.Installation) toolAPI { return fixture },
		foreground: func(ctx context.Context) bool { return ctx.Err() == nil && !fixture.cold },
		choose: func(_ context.Context, req choiceRequest) (int, error) {
			if len(req.items) == 0 || req.accept == "" || req.title == "" {
				t.Fatal("empty choice")
			}
			if len(fixture.choices) > 0 {
				v := fixture.choices[0]
				fixture.choices = fixture.choices[1:]
				return v, nil
			}
			return 0, nil
		},
		pick:      func(context.Context, string, bool) (string, error) { return fixture.pick, nil },
		shareName: func(context.Context, string) (string, error) { return "docs", nil },
		detail: func(ctx context.Context, item localShare) error {
			if item.name != "docs" || item.path != fixture.pick {
				t.Error("wrong share shown")
			}
			return ctx.Err()
		},
		transfer: func(ctx context.Context, title string, size int64, run func(context.Context, func(int64)) string) string {
			if fixture.beforeTransfer != nil {
				fixture.beforeTransfer()
			}
			return run(ctx, func(n int64) { fixture.progress = n })
		},
	}
	return fixture
}

func (m *toolFixture) command(action string) string {
	m.t.Helper()
	v := m.d.preview(m.t.Context(), Network{State: m.f.state.state})
	if v == nil || !slices.Contains(v.Actions, action) {
		m.t.Fatalf("missing action %s", action)
	}
	m.d.monitorView()
	result := m.d.Control(action, v.Revision)
	if again := m.d.Control(action, v.Revision); again != "refresh" {
		m.t.Fatal("revision reused")
	}
	return result
}

func (m *toolFixture) FileTargets(context.Context) ([]apitype.FileTarget, error) {
	return m.offered, nil
}
func (m *toolFixture) PushFile(_ context.Context, id tailcfg.StableNodeID, size int64, name string, r io.Reader) error {
	m.to, m.name = id, name
	n, err := io.Copy(&m.sent, r)
	if err != nil || n != size || m.badReceipt {
		return errControl
	}
	return nil
}
func (m *toolFixture) WaitingFiles(context.Context) ([]apitype.WaitingFile, error) {
	return slices.Clone(m.queue), nil
}
func (m *toolFixture) GetWaitingFile(_ context.Context, name string) (io.ReadCloser, int64, error) {
	m.gets++
	if len(m.queue) != 1 || m.queue[0].Name != name {
		return nil, 0, errControl
	}
	return io.NopCloser(strings.NewReader(m.payload)), m.queue[0].Size, nil
}
func (m *toolFixture) DeleteWaitingFile(_ context.Context, name string) error {
	m.deletes++
	present, err := os.ReadFile(filepath.Join(m.pick, name))
	if err != nil || string(present) != m.payload {
		m.t.Fatal("deleted pending entry before committing")
	}
	if m.noDelete {
		return errControl
	}
	if !m.badReceipt {
		m.queue = nil
	}
	return nil
}
func (m *toolFixture) ProfileStatus(context.Context) (ipn.LoginProfile, []ipn.LoginProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deny {
		return ipn.LoginProfile{}, nil, errControl
	}
	return m.account, slices.Clone(m.accounts), nil
}
func (m *toolFixture) SwitchProfile(_ context.Context, id ipn.ProfileID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.switches++
	if m.d.sharing.Load() != nil {
		m.t.Fatal("active file server during account change")
	}
	if m.d.monitor != nil {
		select {
		case <-m.d.monitor.exited():
		default:
			m.t.Fatal("old monitor still running")
		}
	}
	m.switched = id
	if m.badReceipt {
		return errControl
	}
	for _, a := range m.accounts {
		if a.ID == id {
			m.account = a
			m.f.state.profile = a.ID
			m.f.state.node = a.NodeID
			return nil
		}
	}
	return errControl
}
func (m *toolFixture) DriveShareList(context.Context) ([]*drive.Share, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deny {
		return nil, errControl
	}
	return slices.Clone(m.shares), nil
}
func (m *toolFixture) DriveShareSet(_ context.Context, item *drive.Share) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.shares, func(s *drive.Share) bool { return s.Name == item.Name }) {
		m.t.Fatal("would overwrite share")
	}
	m.shares = append(m.shares, item)
	return nil
}
func (m *toolFixture) DriveShareRemove(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shares = slices.DeleteFunc(m.shares, func(v *drive.Share) bool { return v.Name == name })
	return nil
}
func (m *toolFixture) DriveSetServerAddr(_ context.Context, addr string) error {
	if m.failBridge {
		return errControl
	}
	m.address = addr
	return nil
}

func TestPersonalFileTools(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"ok", "drop-sent"}, {"cancel", "cancelled"}, {"cancel-choose", "cancelled"}, {"bad-window", "tool-window"}, {"bad-index", "tool-window"}, {"other-user", "drop-empty"}, {"offline", "drop-empty"}, {"tagged", "drop-empty"}, {"self", "drop-empty"}, {"other-name", "drop-empty"}, {"owner-change", "refresh"}, {"target-change", "refresh"}, {"no-receipt", "drop-unknown"},
	} {
		t.Run("send/"+tc.name, func(t *testing.T) {
			m := toolSetup(t)
			m.pick = filepath.Join(t.TempDir(), "文件 + 1.txt")
			if err := os.WriteFile(m.pick, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			p := m.offered[0].Node
			switch tc.name {
			case "cancel":
				m.f.reject = true
			case "cancel-choose":
				m.choices = []int{-1}
			case "bad-window":
				m.cold = true
			case "bad-index":
				m.choices = []int{1}
			case "other-user":
				p.User = 22
			case "offline":
				v := false
				p.Online = &v
			case "tagged":
				p.Tags = []string{"tag:fixture"}
			case "self":
				p.StableID = m.f.state.node
			case "other-name":
				twin := *p
				twin.StableID = "target-2"
				m.offered = append(m.offered, apitype.FileTarget{Node: &twin})
			case "owner-change":
				m.f.atPrompt = func() { m.f.state.owner++ }
			case "target-change":
				m.beforeTransfer = func() { p.StableID = "another" }
			case "no-receipt":
				m.badReceipt = true
			}
			if got := m.command("file-send"); got != tc.want {
				t.Fatalf("got %s expected %s", got, tc.want)
			}
			if tc.name == "ok" || tc.name == "no-receipt" {
				if m.to != "target-1" || m.name != filepath.Base(m.pick) || m.sent.String() != "fixture" || m.progress != 7 || m.f.asks != 1 {
					t.Fatal("wrong file or target")
				}
			} else if m.to != "" {
				t.Fatal("unexpected transmission")
			}
		})
	}
	for _, tc := range []struct {
		name, want     string
		reads, deletes int
	}{
		{"ok", "drop-saved", 1, 1}, {"same-name", "file-exists", 0, 0}, {"empty", "inbox-empty", 0, 0}, {"ambiguous", "drop-inbox", 0, 0}, {"short", "receive-failed", 1, 0}, {"extra", "receive-failed", 1, 0}, {"cancel", "cancelled", 0, 0}, {"no-delete", "receipt-unknown", 1, 1}, {"still-present", "receipt-unknown", 1, 1}, {"owner-change", "refresh", 0, 0}, {"unsafe", "drop-inbox", 0, 0}, {"replaced", "refresh", 0, 0},
	} {
		t.Run("receive/"+tc.name, func(t *testing.T) {
			m := toolSetup(t)
			m.pick = t.TempDir()
			m.payload = "fixture"
			m.queue = []apitype.WaitingFile{{Name: "safe.txt", Size: 7}}
			dest := filepath.Join(m.pick, "safe.txt")
			switch tc.name {
			case "same-name":
				if err := os.WriteFile(dest, []byte("old"), 0600); err != nil {
					t.Fatal(err)
				}
			case "empty":
				m.queue = nil
			case "ambiguous":
				m.queue = append(m.queue, apitype.WaitingFile{Name: "Safe.TXT", Size: 3})
			case "unsafe":
				m.queue[0].Name = "../bad.txt"
			case "short":
				m.payload = "a"
			case "extra":
				m.payload += "!"
			case "cancel":
				m.f.reject = true
			case "no-delete":
				m.noDelete = true
			case "still-present":
				m.badReceipt = true
			case "owner-change":
				m.f.atPrompt = func() { m.f.state.user = "changed" }
			case "replaced":
				m.beforeTransfer = func() { m.queue[0].Size++ }
			}
			if got := m.command("file-receive"); got != tc.want || m.gets != tc.reads || m.deletes != tc.deletes {
				t.Fatalf("got %s, reads %d, deletes %d", got, m.gets, m.deletes)
			}
			body, err := os.ReadFile(dest)
			if tc.name == "same-name" {
				if err != nil || string(body) != "old" {
					t.Fatal("same-name file changed")
				}
			} else if tc.deletes > 0 {
				if err != nil || string(body) != "fixture" || m.progress != 7 {
					t.Fatal("receipt failed")
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected destination created")
			}
		})
	}
}
