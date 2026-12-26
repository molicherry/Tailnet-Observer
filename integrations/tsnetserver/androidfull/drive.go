package androidfull

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"golang.org/x/net/webdav"
	"tailscale.com/drive"
)

type ShareView struct {
	Name             string
	Active, Writable bool
}
type shareAPI interface {
	DriveShareList(context.Context) ([]*drive.Share, error)
	DriveShareSet(context.Context, *drive.Share) error
	DriveShareRemove(context.Context, string) error
}
type driveSource interface{ drive() shareAPI }

func (c *core) drive() shareAPI { return c.client }

// The in-process PeerAPI checks tailnet grants before invoking this adapter.
// It is never mounted on a TCP listener. The stored path is an empty private
// marker, not an Android document path. Only the foreground picker can grant
// access to a directory, and a restart never reactivates one.
type driveFS struct {
	mu     sync.Mutex
	known  map[string]string
	active *publication
	store  DocumentStore
}
type publication struct {
	fs     treeFS
	marker string
	ctx    context.Context
	cancel context.CancelFunc
	same   func(context.Context) bool
	locks  webdav.LockSystem
	slots  chan struct{}
}

func (d *driveFS) SetFileServerAddr(string) {}
func (d *driveFS) SetShares(shares []*drive.Share) {
	known := make(map[string]string)
	for _, item := range shares {
		if item != nil && item.Path != "" && item.As == "" {
			known[item.Name] = item.Path
		}
	}
	d.mu.Lock()
	d.known = known
	if a := d.active; a != nil && known[a.fs.name] != a.marker {
		d.active = nil
		a.cancel()
	}
	d.mu.Unlock()
}
func (d *driveFS) stop() {
	d.mu.Lock()
	a := d.active
	d.active = nil
	d.mu.Unlock()
	if a != nil {
		a.cancel()
	}
}
func (d *driveFS) Close() error { d.stop(); return nil }
func (d *driveFS) snapshot() *publication {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.active
}
func (d *driveFS) publish(parent context.Context, fs treeFS, marker string, same func(context.Context) bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active != nil || fs.store == nil || fs.grant == "" || marker == "" || d.known[fs.name] != marker || parent.Err() != nil {
		return errUnavailable
	}
	ctx, cancel := context.WithCancel(parent)
	d.active = &publication{fs, marker, ctx, cancel, same, webdav.NewMemLS(), make(chan struct{}, 3)}
	return nil
}
func (d *driveFS) ServeHTTPWithPerms(perms drive.Permissions, w http.ResponseWriter, r *http.Request) {
	deny := func() { http.Error(w, "access denied", http.StatusForbidden) }
	a := d.snapshot()
	if a == nil || a.ctx.Err() != nil || perms.For(a.fs.name) == drive.PermissionNone {
		deny()
		return
	}
	select {
	case a.slots <- struct{}{}:
		defer func() { <-a.slots }()
	default:
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	fs := a.fs
	fs.writable = fs.writable && perms.For(fs.name) == drive.PermissionReadWrite
	name, err := fs.resolve(r.URL.Path)
	if err != nil {
		deny()
		return
	}
	switch r.Method {
	case "OPTIONS", "GET", "HEAD":
	case "PROPFIND":
		if depth := r.Header.Get("Depth"); depth != "0" && depth != "1" {
			deny()
			return
		}
	case "PUT", "DELETE", "MKCOL", "MOVE", "LOCK", "UNLOCK":
		if !fs.writable || fs.child(name) == "" {
			deny()
			return
		}
		if r.Method == "MOVE" {
			target, err := url.Parse(r.Header.Get("Destination"))
			if err != nil || (target.Host != "" && target.Host != r.Host) || target.RawQuery != "" {
				deny()
				return
			}
			next, err := fs.resolve(target.Path)
			if err != nil || fs.child(next) == "" || r.Header.Get("Overwrite") != "F" {
				deny()
				return
			}
		}
	default:
		deny()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	stop := context.AfterFunc(a.ctx, cancel)
	defer cancel()
	defer stop()
	verify, done := context.WithTimeout(ctx, 3*time.Second)
	valid := a.same(verify)
	done()
	if !valid || a.ctx.Err() != nil {
		deny()
		return
	}
	if r.Method != "PUT" {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	}
	h := webdav.Handler{FileSystem: fs, LockSystem: a.locks}
	h.ServeHTTP(w, r.WithContext(ctx))
}
func (c *Client) driveMarker(s status) string {
	return filepath.Join(filepath.Dir(c.root), "share-"+(target{Origin: s.identity}).key())
}
func (c *Client) driveView(ctx context.Context, s status, v *Tools) {
	api, ok := c.engine.(driveSource)
	if !ok || c.device.shares.store == nil {
		return
	}
	list, err := api.drive().DriveShareList(ctx)
	if err != nil {
		return
	}
	v.DriveAvailable = true
	active := c.device.shares.snapshot()
	for _, item := range list {
		if item == nil || item.Path != c.driveMarker(s) || item.As != "" {
			continue
		}
		row := ShareView{Name: item.Name}
		if active != nil && active.fs.name == item.Name {
			row.Active = true
			row.Writable = active.fs.writable
		}
		v.Shares = append(v.Shares, row)
	}
}

var grantPattern = regexp.MustCompile("^[0-9a-f]{32}$")

func (c *Client) share(ctx context.Context, s status, a action) error {
	d := &c.device.shares
	if a.Kind == "stopShare" {
		d.stop()
		return nil
	}
	source, ok := c.engine.(driveSource)
	if !ok || d.store == nil || c.attached == 0 || c.attached != c.plan.ID {
		return errUnavailable
	}
	name, err := drive.NormalizeShareName(a.Name)
	if err != nil || a.Name != name || len(name) > 48 {
		return errUnavailable
	}
	api := source.drive()
	list, err := api.DriveShareList(ctx)
	if err != nil {
		return errUnavailable
	}
	marker := c.driveMarker(s)
	known := false
	for _, entry := range list {
		if entry != nil && entry.Name == name {
			if entry.Path != marker || entry.As != "" {
				return errUnavailable
			}
			known = true
		}
	}
	if a.Kind == "removeShare" {
		if !known {
			return errUnavailable
		}
		d.stop()
		return api.DriveShareRemove(ctx, name)
	}
	if c.prefs.Shield || a.Kind != "share" || d.snapshot() != nil || !grantPattern.MatchString(a.Key) ||
		(!known && len(list) >= 16) {
		return errUnavailable
	}
	fs := treeFS{d.store, name, a.Key, time.Now().UnixMilli(), a.Enabled}
	if _, err = fs.query(ctx, "validate", name, ""); err != nil {
		return errUnavailable
	}
	if privateDir(marker) != nil {
		return errUnavailable
	}
	if content, err := os.ReadDir(marker); err != nil || len(content) != 0 {
		return errUnavailable
	}
	eng := c.engine
	origin := s.identity
	valid := func(check context.Context) bool {
		live, err := eng.status(check)
		return err == nil && check.Err() == nil && live.state == "ready" && live.identity == origin
	}
	if !valid(ctx) {
		return errUnavailable
	}
	if !known {
		if err = api.DriveShareSet(ctx, &drive.Share{Name: name, Path: marker}); err != nil {
			return errUnavailable
		}
	}
	if !valid(ctx) || d.publish(c.ctx, fs, marker, valid) != nil {
		if !known {
			return errors.Join(errUnavailable, api.DriveShareRemove(ctx, name))
		}
		return errUnavailable
	}
	return nil
}
