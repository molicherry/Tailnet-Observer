package main

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/drive"
)

// TempDir can be in AppData, which must never be selectable as a share.
// Use one new, synthetic directory inside the module for this test only.
func shareFixture(t *testing.T) *toolFixture {
	t.Helper()
	base, err := filepath.Abs(".")
	if err != nil || filepath.Base(base) != "desktop" {
		t.Fatal("test workspace")
	}
	dir, err := os.MkdirTemp(base, "observer-drive-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(dir) != base || !strings.HasPrefix(filepath.Base(dir), "observer-drive-fixture-") {
		t.Fatal("unexpected path")
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	})
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	m := toolSetup(t)
	m.pick = dir
	return m
}
func TestExplicitDriveLifecycle(t *testing.T) {
	m := shareFixture(t)
	run := func(action, want string) {
		t.Helper()
		if got := m.command(action); got != want {
			t.Fatalf("%s got %s, want %s", action, got, want)
		}
	}
	run("drive-list", "drive-empty")
	m.f.reject = true
	run("drive-share", "cancelled")
	if len(m.shares) != 0 || m.d.sharing.Load() != nil {
		t.Fatal("cancel changed sharing")
	}
	m.f.reject = false
	run("drive-share", "drive-enabled")
	session := m.d.sharing.Load()
	if session == nil || !session.belongs(m.f.state) || session.count() != 1 || session.get("docs").write || session.address() != m.address {
		t.Fatal("expected one read-only session")
	}
	suffix, ok := strings.CutPrefix(session.addr, drivePipePrefix)
	if !ok || len(suffix) != 26 || len(session.token) != 64 || strings.Contains(session.addr, session.token) {
		t.Fatal("expected an independent session pipe and token")
	}
	run("drive-list", "drive-viewed")
	run("drive-start", "drive-already")
	run("drive-share", "drive-exists")
	run("drive-stop", "drive-stopped")
	if len(m.shares) != 1 || m.d.sharing.Load() != nil {
		t.Fatal("stopping should retain settings only")
	}
	run("drive-start", "drive-enabled")
	if next := m.d.sharing.Load(); next == nil || next.token == session.token || next.addr == session.addr {
		t.Fatal("session reused")
	}
	run("drive-unshare", "drive-removed")
	if len(m.shares) != 0 || m.d.sharing.Load() != nil {
		t.Fatal("stale share")
	}
	if b, err := os.ReadFile(filepath.Join(m.pick, "sample.txt")); err != nil || string(b) != "hello" {
		t.Fatal("file was changed")
	}
}
func TestDriveConfirmationAndFailure(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"policy", "drive-denied"}, {"collide", "drive-exists"}, {"changed", "refresh"}, {"bad-address", "drive-configured"}, {"cancel", "cancelled"}, {"misnamed", "drive-path"}, {"stale", "refresh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := shareFixture(t)
			switch tc.name {
			case "policy":
				m.deny = true
			case "collide":
				m.shares = []*drive.Share{{Name: "other", Path: m.pick}}
			case "changed":
				m.f.atPrompt = func() { m.shares = []*drive.Share{{Name: "docs", Path: "elsewhere"}} }
			case "bad-address":
				m.failBridge = true
			case "cancel":
				m.choices = []int{-1}
			case "misnamed":
				m.d.actions.tools.shareName = func(context.Context, string) (string, error) { return "../not-safe", nil }
			case "stale":
				m.f.atPrompt = func() { m.f.state.profile = "c000" }
			}
			if got := m.command("drive-share"); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
			if m.d.sharing.Load() != nil || m.address != "" {
				t.Fatal("unexpected access")
			}
		})
	}
}
func TestDriveAccessBoundaries(t *testing.T) {
	m := shareFixture(t)
	if got := m.command("drive-share"); got != "drive-enabled" {
		t.Fatal(got)
	}
	s := m.d.sharing.Load()
	query := func(method, token, host, path string) int {
		req := httptest.NewRequestWithContext(t.Context(), method, "http://fixture.invalid/"+token+"/docs/"+path, nil)
		req.Host = host
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		return w.Code
	}
	host := hex.EncodeToString([]byte("docs"))
	if query("GET", s.token, host, "sample.txt") != 200 {
		t.Fatal("read failed")
	}
	if query("GET", s.token, "bogus", "sample.txt") != 403 || query("GET", "wrong", host, "sample.txt") != 403 {
		t.Fatal("accepted wrong host or token")
	}
	for _, path := range []string{"../sample.txt", "..%2fsample.txt", "sub%5c..%5canything", "input:stream", "NUL.txt", "sample.txt?x=1", "dir//file", "sample.txt."} {
		if query("GET", s.token, host, path) < 400 {
			t.Fatal("rejected path accepted")
		}
	}
	for _, method := range []string{"PUT", "MOVE", "COPY", "DELETE", "LOCK", "UNLOCK", "PROPPATCH", "MKCOL"} {
		if query(method, s.token, host, "sample.txt") != 403 {
			t.Fatalf("readonly %s", method)
		}
	}
	m.mu.Lock()
	m.account.LocalUserID = "another"
	m.mu.Unlock()
	if query("GET", s.token, host, "sample.txt") != 403 {
		t.Fatal("other Windows user")
	}
	select {
	case <-s.result:
	case <-time.After(3 * time.Second):
		t.Fatal("did not stop serving")
	}
	if !m.d.stopSharing() {
		t.Fatal("cleanup")
	}
}
func TestShareStopsOnAccountOrVPNChange(t *testing.T) {
	for _, action := range []string{"account-switch", "disconnect", "logout"} {
		t.Run(action, func(t *testing.T) {
			m := shareFixture(t)
			if got := m.command("drive-share"); got != "drive-enabled" {
				t.Fatal(got)
			}
			s := m.d.sharing.Load()
			if got := m.command(action); got != "profile-changed" && got != "requested" {
				t.Fatal(got)
			}
			if m.d.sharing.Load() != nil || s.ctx.Err() == nil {
				t.Fatal("stale session")
			}
		})
	}
}
func TestDriveConcurrentStop(t *testing.T) {
	m := shareFixture(t)
	if got := m.command("drive-share"); got != "drive-enabled" {
		t.Fatal(got)
	}
	s := m.d.sharing.Load()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 20; i++ {
		wg.Go(func() {
			<-start
			if i%4 == 0 {
				if !m.d.stopSharing() {
					t.Error("stop failed")
				}
				return
			}
			req := httptest.NewRequestWithContext(t.Context(), "GET", "http://fixture.invalid/"+s.token+"/docs/sample.txt", nil)
			req.Host = hex.EncodeToString([]byte("docs"))
			w := httptest.NewRecorder()
			s.ServeHTTP(w, req)
			if w.Code != 200 && w.Code != 404 && w.Code != 403 && w.Code != 503 {
				t.Errorf("status %d", w.Code)
			}
		})
	}
	close(start)
	wg.Wait()
	if s.count() != 0 || s.ctx.Err() == nil {
		t.Fatal("active share after stop")
	}
}
func TestDriveRejectsHardLinks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture")
	if err := os.WriteFile(path, []byte("safe"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	fs := rootedFiles{root: root, write: true}
	for _, flags := range []int{os.O_RDONLY, os.O_WRONLY | os.O_TRUNC | os.O_CREATE} {
		if file, err := fs.OpenFile(t.Context(), "/link", flags, 0600); !errors.Is(err, os.ErrPermission) || file != nil {
			t.Fatal("multiple links must not be opened")
		}
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "safe" {
		t.Fatal("truncation")
	}
}

func TestDriveHiddenAndLinkedNamesStayPrivate(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	folder := filepath.Join(dir, "team")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".private", "visible.txt", "original", "shortcut.lnk"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(folder, "original"), filepath.Join(folder, "alias")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	fs := rootedFiles{root: root, write: true}
	for _, name := range []string{".private", "alias", "original", "shortcut.lnk"} {
		if _, err := fs.Stat(ctx, "/team/"+name); !errors.Is(err, os.ErrPermission) {
			t.Fatal("excluded metadata", name, err)
		}
	}
	for _, n := range []int{-1, 1, 5} {
		d, err := fs.OpenFile(ctx, "/team/", os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		list, err := d.Readdir(n)
		if closeErr := d.Close(); err != nil || closeErr != nil || len(list) != 1 || list[0].Name() != "visible.txt" {
			t.Fatal("private entry in listing", len(list), err, closeErr)
		}
	}
	if err := fs.RemoveAll(ctx, "/team"); !errors.Is(err, os.ErrPermission) {
		t.Fatal("removed hidden descendants", err)
	}
	if err := fs.Rename(ctx, "/team", "/moved"); !errors.Is(err, os.ErrPermission) {
		t.Fatal("moved hidden descendants", err)
	}
	if err := fs.Rename(ctx, "/team/visible.txt", "/team/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if err := fs.RemoveAll(ctx, "/team/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(folder, ".private")); err != nil {
		t.Fatal("changed excluded content")
	}
}
