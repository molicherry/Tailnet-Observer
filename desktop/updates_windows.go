package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	cu "github.com/molicherry/Tailnet-Observer/internal/clientupdate"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Optional release-time constants. Never use the dashboard, command line,
// environment, renderer or an unsigned file as a public-key source.
var updateRoot, updateChannel, updateFeedKey, updateSetupKey string

type UpdatePanel struct {
	Revision  string `json:"revision"`
	Channel   string `json:"channel,omitempty"`
	Phase     string `json:"phase"`
	Latest    string `json:"latest,omitempty"`
	Bytes     int64  `json:"bytes,omitempty"`
	Received  int64  `json:"received,omitempty"`
	Checked   int64  `json:"checked,omitempty"`
	Automatic bool   `json:"automatic"`
}

type updateSettings struct {
	Automatic bool
	Attempt   int64
	Checked   int64
	Floor     cu.Floor
}

func updateStore(scope string, value *updateSettings, save bool) (err error) {
	path := "SOFTWARE\\Tailnet Observer\\ReleaseChecks\\" + scope
	if save {
		data, e := json.Marshal(value)
		if e != nil || len(data) > 1024 {
			return cu.ErrLocal
		}
		k, _, e := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
		if e != nil {
			return cu.ErrLocal
		}
		return errors.Join(k.SetBinaryValue("Settings", data), k.Close())
	}
	k, e := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if errors.Is(e, registry.ErrNotExist) {
		return nil
	}
	if e != nil {
		return cu.ErrLocal
	}
	defer func() { err = errors.Join(err, k.Close()) }()
	var data [1024]byte
	n, kind, e := k.GetValue("Settings", data[:])
	if errors.Is(e, registry.ErrNotExist) {
		return nil
	}
	if e != nil || n <= 0 || n > len(data) || kind != registry.BINARY {
		return cu.ErrLocal
	}
	return readUpdateSettings(data[:n], value)
}

func readUpdateSettings(data []byte, value *updateSettings) error {
	var next updateSettings
	if len(data) > 1024 || json.Unmarshal(data, &next) != nil || next.Attempt < 0 || next.Checked < 0 ||
		(next.Floor == (cu.Floor{})) != (next.Checked == 0) {
		return cu.ErrLocal
	}
	verify, e := json.Marshal(next)
	if e != nil || !bytes.Equal(verify, data) {
		return cu.ErrLocal
	}
	*value = next
	return nil
}

type updateController struct {
	mu       sync.Mutex
	client   *cu.Client
	status   UpdatePanel
	settings updateSettings
	save     func(updateSettings) error
	path     string
	offer    cu.Candidate
	received atomic.Int64
	stamp    time.Time
	cancel   context.CancelFunc
	finished chan struct{}
}

func newUpdateController() *updateController {
	v := &updateController{status: UpdatePanel{Phase: "offline"}}
	t := cu.Trust{Root: updateRoot, Channel: updateChannel, FeedKey: updateFeedKey, SetupKey: updateSetupKey}
	c, e := cu.New(t, buildversion.Current)
	if e != nil {
		return v
	}
	v.status.Channel = t.Channel
	if updateStore(c.Scope(), &v.settings, false) != nil {
		v.status.Phase = "local-error"
		return v
	}
	v.save = func(value updateSettings) error { return updateStore(c.Scope(), &value, true) }
	v.status.Phase = "idle"
	v.client = c
	return v
}

func (r *updateController) view(now time.Time) *UpdatePanel {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.status
	if r.client == nil {
		return &s
	}
	r.status.Revision = rand.Text()
	r.stamp = now
	s.Revision = r.status.Revision
	s.Automatic = r.settings.Automatic
	s.Checked = r.settings.Checked
	if s.Phase == "downloading" {
		s.Received = min(s.Bytes, r.received.Load())
	}
	return &s
}

func (r *updateController) periodic(parent context.Context) {
	if r == nil || r.client == nil {
		return
	}
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-parent.Done():
			return
		case at := <-timer.C:
			r.mu.Lock()
			check := r.settings.Automatic && r.cancel == nil && dueUpdate(at, r.settings.Attempt) && r.status.Phase != "ready"
			r.mu.Unlock()
			if check {
				r.begin(parent, "scheduled", "", time.Now())
			}
			timer.Reset(time.Hour)
		}
	}
}

func dueUpdate(now time.Time, last int64) bool {
	return last >= 0 && (last == 0 || now.Unix()-last >= 86400)
}

func updateError(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, cu.ErrStale):
		return "expired"
	case errors.Is(err, cu.ErrSignature), errors.Is(err, cu.ErrPolicy):
		return "rejected"
	case errors.Is(err, cu.ErrLocal):
		return "local-error"
	default:
		return "unreachable"
	}
}

func (r *updateController) allow(action, revision string, at time.Time) bool {
	if r.client == nil {
		return false
	}
	if action == "scheduled" {
		return r.settings.Automatic && r.cancel == nil && dueUpdate(at, r.settings.Attempt) && r.status.Phase != "ready"
	}
	if revision == "" || revision != r.status.Revision || at.Before(r.stamp) || at.Sub(r.stamp) > observationLifetime {
		return false
	}
	if action == "update-cancel" {
		return r.cancel != nil && (r.status.Phase == "checking" || r.status.Phase == "downloading")
	}
	if r.cancel != nil {
		return false
	}
	switch action {
	case "update-on":
		return !r.settings.Automatic
	case "update-off":
		return r.settings.Automatic
	case "update-check":
		return true
	case "update-download":
		return r.status.Phase == "available"
	case "update-open":
		return r.status.Phase == "ready" && r.path != ""
	}
	return false
}

func (r *updateController) prompt(action, revision string) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.allow(action, revision, time.Now()) || action == "scheduled" {
		return ""
	}
	switch action {
	case "update-check":
		return "从此安装包指定的 HTTPS 发布目录检查版本？只读取已签名的更新清单，不上传设备和账号信息。"
	case "update-on":
		return "允许桌面运行时每天检查一次更新？只获取版本清单，下载和安装仍需你确认。"
	case "update-off":
		return "关闭自动检查？以后仍可手动检查更新。"
	case "update-download":
		return fmt.Sprintf("下载并验证 Windows Full %s（%.1f MiB）？文件将保存在当前用户的本地目录，不会自动安装。", r.status.Latest, float64(r.status.Bytes)/(1<<20))
	case "update-open":
		return fmt.Sprintf("重新验签后打开 %s 安装向导？向导还会分别核对当前安装、备份和切换操作。", r.status.Latest)
	case "update-cancel":
		return "cancel"
	}
	return ""
}

func (d *Desktop) updateAction(ctx context.Context, action, revision string) string {
	if d.updates == nil || d.actions == nil || d.actions.confirm == nil {
		return "unavailable"
	}
	message := d.updates.prompt(action, revision)
	if message == "" {
		return "refresh"
	}
	if action != "update-cancel" {
		yes, e := d.actions.confirm(ctx, message)
		if e != nil || ctx.Err() != nil {
			return "unavailable"
		}
		if !yes {
			return "cancelled"
		}
	}
	if !d.updates.begin(d.ctx, action, revision, time.Now()) {
		return "refresh"
	}
	return "update-requested"
}

// Only the worker writes the persistent floor. Approval of an offer cannot
// race another check, nor can the WebView supply a version or an address.
func (r *updateController) begin(parent context.Context, action, revision string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if parent == nil || parent.Err() != nil || !r.allow(action, revision, now) {
		return false
	}
	r.status.Revision = ""
	if action == "update-cancel" {
		r.cancel()
		return true
	}
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	r.finished = make(chan struct{})
	start := r.status.Phase
	switch action {
	case "update-on", "update-off":
		r.status.Phase = "saving"
	case "update-download":
		r.received.Store(0)
		r.status.Phase = "downloading"
	case "update-open":
		r.status.Phase = "opening"
	default:
		r.status.Phase = "checking"
		r.status.Bytes = 0
		r.status.Latest = ""
	}
	go r.run(ctx, action, start, r.settings, r.offer, r.path, now)
	return true
}

func (r *updateController) run(ctx context.Context, action, phase string, s updateSettings, offer cu.Candidate, path string, at time.Time) {
	var err error
	switch action {
	case "update-on", "update-off":
		next := s
		next.Automatic = action == "update-on"
		if r.save(next) != nil {
			err = cu.ErrLocal
		} else {
			s = next
		}
	case "update-download":
		var base, dir string
		base, err = windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
		if err == nil {
			dir, err = privateUpdateDir(ctx, base)
		}
		if err == nil {
			path, err = stageUpdate(ctx, dir, &r.received, func(w cu.Image) error {
				return r.client.Download(ctx, offer, buildversion.Current, s.Floor, w)
			})
			if err != nil {
				if e := os.Remove(dir); e != nil {
					err = errors.Join(err, cu.ErrLocal)
				}
			}
		} else {
			err = cu.ErrLocal
		}
		phase = "ready"
	case "update-open":
		window, done := context.WithTimeout(ctx, 90*time.Second)
		err = launchUpdate(window, path, func(f *os.File, size int64) error {
			return r.client.Verify(window, offer, buildversion.Current, s.Floor, f, size)
		}, openSetup)
		done()
		phase = "opened"
	default:
		path = ""
		offer = cu.Candidate{}
		next := s
		next.Attempt = at.Unix()
		if r.save(next) != nil {
			err = cu.ErrLocal
			break
		}
		s = next
		var found bool
		offer, found, err = r.client.Check(ctx, buildversion.Current, s.Floor)
		if err == nil {
			next.Floor = offer.Floor()
			next.Checked = time.Now().Unix()
			if r.save(next) != nil {
				err = cu.ErrLocal
				break
			}
			s = next
			phase = "current"
			if found {
				phase = "available"
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancel()
	r.cancel = nil
	r.status.Revision = ""
	r.settings = s
	if err != nil {
		phase = updateError(err)
		offer = cu.Candidate{}
		path = ""
	}
	r.offer = offer
	r.path = path
	r.status.Latest = offer.Info().Version
	r.status.Bytes = offer.Info().Size
	r.status.Phase = phase
	close(r.finished)
}

func (r *updateController) stopping() <-chan struct{} {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel == nil {
		return nil
	}
	r.cancel()
	return r.finished
}
