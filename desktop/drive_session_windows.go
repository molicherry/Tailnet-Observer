package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	iofs "io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tailscale/go-winio"
	"golang.org/x/net/webdav"
	"golang.org/x/sys/windows"
)

// The pinned Windows core delegates file access to a user process. Keep the
// upstream token|address contract. Never pass the token to a URL renderer,
// a command line, the Wails bridge or a log. Shares start empty each session.
type driveSession struct {
	mu          sync.Mutex
	mounts      map[string]*sharedMount
	owner       controlState
	api         toolAPI
	token, addr string
	done        chan error
	cancel      context.CancelFunc
	ctx         context.Context
	closed      bool
	result      chan struct{}
	clean       bool
	inflight    sync.WaitGroup
	limit       chan struct{}
}
type sharedMount struct {
	share   localShare
	lock    *lockedDirectory
	fs      rootedFiles
	write   bool
	handler *webdav.Handler
}

const drivePipePrefix = `\\.\pipe\TailnetObserver-Drive-`

// With the pinned go-winio listener, cancellation racing ConnectNamedPipe
// can return ERROR_OPERATION_ABORTED in place of ErrPipeListenerClosed.
// Its accept loop has consumed the shutdown request but is waiting for the
// next request, while Close is waiting for that loop to exit. Reissue Close
// on the pipe itself before returning to net/http, which holds the server
// lock while closing listeners. No new Accept can start in that interval.
type drivePipeListener struct {
	net.Listener
	ctx context.Context
}

func (l drivePipeListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if errors.Is(err, windows.ERROR_OPERATION_ABORTED) && l.ctx.Err() != nil {
		return conn, errors.Join(err, l.Listener.Close())
	}
	return conn, err
}

// The pinned daemon uses safesocket.ConnectContext for non-IP addresses.
// ListenPipe rejects network clients. Do not use a user-wide ACL, fall back
// to a TCP listener or derive the access token from the discoverable name.
func listenDrive(ctx context.Context) (net.Listener, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user.User.Sid == nil || !user.User.Sid.IsValid() {
		return nil, errControl
	}
	sid := user.User.Sid.String()
	if sid == "" {
		return nil, errControl
	}
	return winio.ListenPipe(drivePipePrefix+rand.Text(), &winio.PipeConfig{
		SecurityDescriptor: "O:" + sid + "D:P(A;;GWGR;;;" + sid + ")(A;;GWGR;;;SY)",
		InputBufferSize:    64 << 10, OutputBufferSize: 64 << 10,
	})
}

func startDrive(parent context.Context, s controlState, api toolAPI) (*driveSession, error) {
	if parent == nil || parent.Err() != nil || s.state != "Running" || s.user == "" || api == nil || s.profile == "" || s.node == "" {
		return nil, errControl
	}
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, errControl
	}
	ctx, cancel := context.WithCancel(parent)
	ln, err := listenDrive(ctx)
	if err != nil {
		cancel()
		return nil, errControl
	}
	session := &driveSession{
		owner: controlState{node: s.node, profile: s.profile, user: s.user, service: s.service},
		token: hex.EncodeToString(token[:]), addr: ln.Addr().String(), api: api, ctx: ctx, cancel: cancel,
		mounts: make(map[string]*sharedMount), done: make(chan error, 1), result: make(chan struct{}), limit: make(chan struct{}, 8),
	}
	server := &http.Server{
		Handler: session, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 20 * time.Second,
		ReadTimeout: 10 * time.Minute, WriteTimeout: 10 * time.Minute, MaxHeaderBytes: 32 << 10,
		ErrorLog: log.New(io.Discard, "", 0), BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() {
		err := server.Serve(drivePipeListener{ln, ctx})
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		session.done <- err
		cancel()
	}()
	go func() {
		<-ctx.Done()
		session.mu.Lock()
		session.closed = true
		mounts := session.mounts
		session.mounts = nil
		session.mu.Unlock()
		err := server.Close()
		session.inflight.Wait()
		err = errors.Join(err, <-session.done)
		for _, m := range mounts {
			err = errors.Join(err, m.fs.root.Close(), m.lock.close())
		}
		session.clean = err == nil
		close(session.result)
	}()
	return session, nil
}
func (s *driveSession) address() string { return s.token + "|" + s.addr }
func (s *driveSession) belongs(c controlState) bool {
	return c.state == "Running" && sameOwner(s.owner, c) && c.user == s.owner.user && s.ctx.Err() == nil
}
func (s *driveSession) count() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.mounts) }
func (s *driveSession) get(name string) *sharedMount {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mounts[name]
}
func (s *driveSession) add(item localShare, write bool, lock *lockedDirectory, root *os.Root) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil || s.mounts[item.name] != nil || root == nil || lock == nil || lock.path != item.path {
		return false
	}
	m := &sharedMount{share: item, write: write, lock: lock, fs: rootedFiles{root: root, write: write}}
	m.handler = &webdav.Handler{FileSystem: &m.fs, LockSystem: webdav.NewMemLS()}
	s.mounts[item.name] = m
	return true
}
func (s *driveSession) stop() bool {
	s.cancel()
	select {
	case <-s.result:
		return s.clean
	case <-time.After(8 * time.Second):
		return false
	}
}

func (d *Desktop) stopSharing() bool {
	s := d.sharing.Load()
	if s == nil {
		return true
	}
	if !s.stop() {
		return false
	}
	d.sharing.CompareAndSwap(s, nil)
	return true
}

// A cached login is insufficient. Reject an account, node, user, service
// or share change before the next HTTP request reaches the filesystem.
func (s *driveSession) authorized(ctx context.Context, item localShare) bool {
	if s.ctx.Err() != nil || ctx.Err() != nil {
		return false
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	list, ok := shareList(check, s.api)
	if !ok {
		return false
	}
	for _, it := range list {
		if it == item {
			cur, _, err := s.api.ProfileStatus(check)
			return err == nil && check.Err() == nil && s.ctx.Err() == nil && cur.ID == s.owner.profile &&
				cur.NodeID == s.owner.node && cur.LocalUserID == s.owner.user && official(cur.ControlURL)
		}
	}
	return false
}

func (s *driveSession) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	value, tail, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !ok || subtle.ConstantTimeCompare([]byte(value), []byte(s.token)) != 1 || r.URL.RawQuery != "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	name, path, _ := strings.Cut(tail, "/")
	if name == "" || r.Host != hex.EncodeToString([]byte(name)) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	select {
	case s.limit <- struct{}{}:
		defer func() { <-s.limit }()
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	s.mu.Lock()
	m := s.mounts[name]
	if m == nil || s.closed {
		s.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.inflight.Add(1)
	s.mu.Unlock()
	defer s.inflight.Done()
	switch r.Method {
	case "GET", "HEAD", "PROPFIND", "OPTIONS":
	case "PUT", "MKCOL", "MOVE", "COPY", "DELETE", "LOCK", "UNLOCK", "PROPPATCH":
		if !m.write {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if _, err := relativeDAV("/" + path); err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if !s.authorized(r.Context(), m.share) {
		w.WriteHeader(http.StatusForbidden)
		if r.Context().Err() == nil {
			s.cancel()
		}
		return
	}
	q := r.Clone(r.Context())
	q.URL.Path = "/" + path
	q.URL.RawPath = ""
	q.Host = ""
	q.RequestURI = q.URL.EscapedPath()
	m.handler.ServeHTTP(w, q)
}

// os.Root keeps each operation under its selected directory. Additionally
// reject Windows aliases and links. Writes never truncate before checking
// that the opened object is a single-link regular file.
type rootedFiles struct {
	root  *os.Root
	write bool
}

func relativeDAV(name string) (string, error) {
	if name == "/" || name == "" {
		return ".", nil
	}
	name = strings.TrimSuffix(strings.TrimPrefix(name, "/"), "/")
	for _, part := range strings.Split(name, "/") {
		if !safeFileName(part) || strings.HasPrefix(part, ".") {
			return "", os.ErrPermission
		}
	}
	return name, nil
}
func (fs *rootedFiles) resolve(ctx context.Context, name string, write bool) (string, error) {
	if ctx.Err() != nil || write && !fs.write {
		return "", os.ErrPermission
	}
	v, err := relativeDAV(name)
	if err != nil || v == "." && write {
		return "", os.ErrPermission
	}
	if v == "." {
		return v, nil
	}
	parts := strings.Split(v, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		info, err := fs.root.Lstat(p)
		if write && i == len(parts)-1 && errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return "", err
		}
		attr, ok := info.Sys().(*syscall.Win32FileAttributeData)
		if !ok || attr.FileAttributes&(unsafeAttributes|windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM) != 0 ||
			!info.IsDir() && !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return "", os.ErrPermission
		}
		// Stat and PROPFIND must apply the same single-link check as GET.
		if !info.IsDir() {
			f, err := fs.root.Open(p)
			if err != nil {
				return "", err
			}
			valid := regularHandle(f)
			if closeErr := f.Close(); !valid || closeErr != nil {
				return "", errors.Join(os.ErrPermission, closeErr)
			}
		}
	}
	return v, nil
}
func (fs *rootedFiles) Mkdir(ctx context.Context, name string, mode os.FileMode) error {
	v, err := fs.resolve(ctx, name, true)
	if err != nil {
		return err
	}
	return fs.root.Mkdir(v, mode)
}
func (fs *rootedFiles) OpenFile(ctx context.Context, name string, flag int, mode os.FileMode) (webdav.File, error) {
	write := flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0
	v, err := fs.resolve(ctx, name, write)
	if err != nil {
		return nil, err
	}
	f, err := fs.root.OpenFile(v, flag&^os.O_TRUNC, mode)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || info.IsDir() && write || !info.IsDir() && !regularHandle(f) || ctx.Err() != nil {
		return nil, errors.Join(os.ErrPermission, f.Close())
	}
	if flag&os.O_TRUNC != 0 {
		if err = f.Truncate(0); err != nil {
			return nil, errors.Join(err, f.Close())
		}
	}
	if info.IsDir() {
		return &sharedDirectory{File: f, ctx: ctx, fs: fs, dir: v}, nil
	}
	return f, nil
}

// Filter directory entries before x/net/webdav emits a name or metadata.
type sharedDirectory struct {
	*os.File
	ctx context.Context
	fs  *rootedFiles
	dir string
}

func (d *sharedDirectory) Readdir(n int) ([]os.FileInfo, error) {
	var out []os.FileInfo
	for {
		if err := d.ctx.Err(); err != nil {
			return nil, err
		}
		limit := 64
		if n > 0 {
			limit = min(n-len(out), limit)
		}
		items, err := d.File.Readdir(limit)
		for _, entry := range items {
			if d.ctx.Err() != nil {
				return nil, d.ctx.Err()
			}
			if _, check := d.fs.resolve(d.ctx, path.Join(d.dir, entry.Name()), false); check == nil {
				out = append(out, entry)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) && (n <= 0 || len(out) > 0) {
				return out, nil
			}
			return out, err
		}
		if n > 0 && len(out) == n {
			return out, nil
		}
	}
}

// A writable share must not delete or move excluded descendants indirectly.
func (fs *rootedFiles) checkTree(ctx context.Context, v string) error {
	return iofs.WalkDir(fs.root.FS(), v, func(p string, _ iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		_, err = fs.resolve(ctx, p, true)
		return err
	})
}

func (fs *rootedFiles) RemoveAll(ctx context.Context, name string) error {
	v, err := fs.resolve(ctx, name, true)
	if err != nil {
		return err
	}
	if err := fs.checkTree(ctx, v); err != nil {
		return err
	}
	return fs.root.RemoveAll(v)
}
func (fs *rootedFiles) Rename(ctx context.Context, oldName, newName string) error {
	from, err := fs.resolve(ctx, oldName, true)
	if err != nil {
		return err
	}
	to, err := fs.resolve(ctx, newName, true)
	if err != nil {
		return err
	}
	if err := fs.checkTree(ctx, from); err != nil {
		return err
	}
	return fs.root.Rename(from, to)
}
func (fs *rootedFiles) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	v, err := fs.resolve(ctx, name, false)
	if err != nil {
		return nil, err
	}
	return fs.root.Stat(v)
}
