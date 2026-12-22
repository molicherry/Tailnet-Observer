//go:build observer_web

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

func TestWebApprovalPreflight(t *testing.T) {
	fingerprint := strings.Repeat("A1", 16)
	if err := checkWebApproval(0, fingerprint); err == nil ||
		!strings.Contains(err.Error(), "runuser -u observer-server --") || strings.Contains(err.Error(), fingerprint) {
		t.Fatal("root needs a service-account hint without the fingerprint")
	}
	if err := checkWebApproval(1001, fingerprint); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", fingerprint[2:], fingerprint + "00", strings.Repeat("x", 32)} {
		if err := checkWebApproval(1001, invalid); err == nil {
			t.Fatal("invalid fingerprint passed preflight")
		}
	}
}

func TestPrivateWebLocalApproval(t *testing.T) {
	ctx := t.Context()
	client, s := fixture()
	root := writeConfig(t, s, "")
	cfg, err := loadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 || os.Geteuid() == 65534 {
		if _, err := webStore(ctx, root, cfg, false); !errors.Is(err, errProfile) {
			t.Fatal("untrusted service user accepted")
		}
		return
	}
	if err := approveBrowser(ctx, root, strings.Repeat("a", 32)); err == nil {
		t.Fatal("approval created a missing web store")
	}
	if err := approveBrowser(ctx, root, "bad-fingerprint"); err == nil {
		t.Fatal("invalid fingerprint accepted")
	}
	lock, err := lockService(root)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(ctx, filepath.Join(root, "private.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	h, accounts, err := serviceHandler(ctx, root, cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(accounts.Close(), db.Close(), lock.Close()); err != nil {
			t.Error(err)
		}
	})
	cfg.identity.client = client
	get := func(path string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, s.Namespace.ServerURL+path, nil)
		r.Header.Set("X-Observer-Web", "1")
		r.RemoteAddr = remote
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("GET %s returned %d, want %d", path, w.Code, want)
		}
		return w
	}
	if page := get("/", nil, 200); !bytes.Contains(page.Body.Bytes(), []byte("Tailnet Observer")) {
		t.Fatal("wrong web assets")
	}
	for _, name := range []string{"/licenses.txt", "/notices.txt", "/observer.svg"} {
		if get(name, nil, 200).Body.Len() == 0 {
			t.Fatal("missing embedded asset")
		}
	}
	const session = "/api/web/v1/session"
	w := get(session, nil, 200)
	var state struct{ State, Fingerprint string }
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil || state.State != "waiting" || len(state.Fingerprint) != 32 {
		t.Fatal("missing setup fingerprint")
	}
	cookie := w.Result().Cookies()[0]
	if err := run(ctx, []string{"web-approve", root, state.Fingerprint}); err != nil {
		t.Fatal(err)
	}
	check := func(c *http.Cookie, want string) {
		t.Helper()
		w := get(session, c, 200)
		var v struct{ State string }
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.State != want {
			t.Fatal("wrong browser granted")
		}
	}
	check(nil, "waiting")
	check(cookie, "setup")
	get("/api/web/v1/snapshot", cookie, 401)
	client.peer.Node.Expired = true
	get("/", cookie, 403)
	get(session, cookie, 403)
}

func TestWebCredentialPathChecks(t *testing.T) {
	dir := t.TempDir()
	fd, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := fd.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := checkDatabaseFiles(fd, "web.sqlite"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "web.sqlite")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := checkDatabaseFiles(fd, "web.sqlite"); !errors.Is(err, errProfile) {
		t.Fatal("permissive web database accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", path+"-journal"); err != nil {
		t.Fatal(err)
	}
	if err := checkDatabaseFiles(fd, "web.sqlite"); !errors.Is(err, errProfile) {
		t.Fatal("web journal symlink accepted")
	}
}
