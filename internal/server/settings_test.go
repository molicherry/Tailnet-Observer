package server

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/storage"
)

func signInAs(t *testing.T, f *webTest, username, password string, setup bool) *browserTest {
	t.Helper()
	var b browserTest
	path := "login"
	if setup {
		f.session(t, &b, "waiting")
		if err := f.accounts.AuthorizeBrowser(t.Context(), b.session.Fingerprint, time.Now()); err != nil {
			t.Fatal(err)
		}
		path = "setup"
	}
	f.session(t, &b, path)
	res := f.request(t, &b, webPrefix+path, mustJSON(t, passwordForm{username, password}), 200)
	b.cookie = res.Result().Cookies()[0]
	f.session(t, &b, "authenticated")
	return &b
}

func TestPrivateSettingsAndAccountRoles(t *testing.T) {
	f := makeWebTest(t, false)
	db, err := storage.OpenCollectorAccess(t.Context(), filepath.Join(t.TempDir(), "collectors.sqlite"), WebScope(f.cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	f.cfg.Collectors = db
	f.cfg.ServerIP = "100.64.0.2"
	f.restart(t)
	password, secret := rand.Text(), rand.Text()
	admin := signInAs(t, f, "owner", password, true)
	const route = webPrefix + "settings"
	const accounts = webPrefix + "accounts"
	change := mustJSON(t, accountChange{"create", "staff", password, secret})
	f.request(t, admin, accounts, change, 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	f.request(t, admin, accounts, change, 204)
	result := f.request(t, admin, route, nil, 200)
	var view settingsView
	if json.Unmarshal(result.Body.Bytes(), &view) != nil || view.ReceiverMode != "standalone" || len(view.Readers) != 1 || view.Readers[0] != "staff" || view.Seconds != 30 || view.Sessions != 1 || strings.Contains(result.Body.String(), secret) {
		t.Fatal("unexpected settings")
	}
	if view.Storage.ReadAt <= 0 || view.Storage.MeasuredAt != 0 || strings.Contains(result.Body.String(), ".sqlite") {
		t.Fatal("settings must not issue storage queries")
	}
	f.request(t, admin, route, []byte(`{"previous_seconds":30,"report_seconds":10,"storage":{"wal_threshold_mib":10}}`), 400)
	f.request(t, admin, route, []byte(`{"previous_seconds":30,"report_seconds":10,"receiver_mode":"host"}`), 400)
	reader := signInAs(t, f, "staff", secret, false)
	if reader.session.ReadOnly || !reader.session.Viewer || admin.session.Viewer {
		t.Fatal("wrong role")
	}
	for _, url := range []string{route, accounts, approvePath, revokePath, replacePath} {
		f.request(t, reader, url, change, 403)
	}
	f.request(t, reader, route, nil, 403)
	requestSyntheticWriter(t, f, "pending-peer", time.Now())
	f.request(t, reader, webPrefix+"topology", nil, 200)
	f.request(t, reader, webPrefix+"events", nil, 200)
	check := func(b *browserTest, want bool) {
		t.Helper()
		result := f.request(t, b, webPrefix+"snapshot", nil, 200)
		for _, field := range []string{"pending-peer", "server_url", "server_ip", "can_replace"} {
			if strings.Contains(result.Body.String(), field) != want {
				t.Fatal("reader or owner saw wrong projection", field)
			}
		}
	}
	check(admin, true)
	check(reader, false)
	set := []byte(`{"previous_seconds":30,"report_seconds":10}`)
	f.request(t, admin, route, set, 403, func(r *http.Request) { r.Header.Del("Origin") })
	f.request(t, admin, route, set, 200)
	f.request(t, admin, route, set, 409)
	f.request(t, admin, route, []byte(`{"previous_seconds":10,"report_seconds":0}`), 409)
	f.request(t, admin, route, []byte(`{"previous_seconds":10,"report_seconds":30,"command":"invalid"}`), 400)
	if n, err := f.accounts.ReportSeconds(t.Context()); n != 10 || err != nil {
		t.Fatal(n, err)
	}
	f.request(t, admin, accounts, mustJSON(t, accountChange{"delete", "staff", rand.Text(), ""}), 422)
	check(reader, false)
	f.request(t, admin, accounts, mustJSON(t, accountChange{"delete", "staff", password, ""}), 204)
	f.request(t, reader, webPrefix+"snapshot", nil, 401)
	if list, err := f.accounts.Readers(t.Context()); err != nil || len(list) != 0 {
		t.Fatal("failed to remove")
	}
}

func TestOwnerRotationInvalidatesSessions(t *testing.T) {
	f := makeWebTest(t, true)
	password, changed := rand.Text(), rand.Text()
	one := signInAs(t, f, "owner", password, true)
	two := signInAs(t, f, "owner", password, false)
	f.request(t, one, webPrefix+"accounts", mustJSON(t, accountChange{"signout", "", password, ""}), 204)
	f.request(t, two, webPrefix+"settings", nil, 401)
	f.request(t, one, webPrefix+"accounts", mustJSON(t, accountChange{"owner", "renamed", password, changed}), 204)
	f.request(t, one, webPrefix+"settings", nil, 401)
	f.restart(t)
	next := signInAs(t, f, "renamed", changed, false)
	if next.session.Viewer || next.session.Username != "renamed" {
		t.Fatal("owner role lost")
	}
	var old browserTest
	f.session(t, &old, "login")
	f.request(t, &old, webPrefix+"login", mustJSON(t, passwordForm{"owner", password}), 401)
	record, _, err := f.accounts.Account(t.Context(), "", time.Now())
	if err != nil || !errors.Is(f.accounts.ManageAccount(t.Context(), record, "create", record), storage.ErrWebDenied) {
		t.Fatal("owner should be unique")
	}
}
