package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

const testOffer = "abcdabcdabcdabcdabcdabcdabcdabcd"

type fullFixture struct {
	v     LocalFullStatus
	calls atomic.Int32
	fail  bool
}

func (i *fullFixture) Inspect(ctx context.Context) LocalFullStatus {
	if i.calls.Load() > 0 {
		return LocalFullStatus{State: "installing"}
	}
	return i.v
}

func (i *fullFixture) Prepare(ctx context.Context, id string) error {
	if _, bounded := ctx.Deadline(); !bounded || ctx.Err() != nil || id != testOffer || i.calls.Add(1) != 1 || i.fail {
		return errors.New("sensitive local error")
	}
	return nil
}

func TestLocalFullPrivateAuthorization(t *testing.T) {
	const route = webPrefix + "local-full"
	for _, secure := range []bool{false, true} {
		f := makeWebTest(t, secure)
		i := &fullFixture{v: LocalFullStatus{"ready", testOffer}}
		f.cfg.LocalFull = i
		f.restart(t)
		f.request(t, &browserTest{}, route, nil, 401)
		secret := rand.Text()
		admin := signInAs(t, f, "operator", secret, true)
		res := f.request(t, admin, route, nil, 200)
		var v LocalFullStatus
		if json.Unmarshal(res.Body.Bytes(), &v) != nil || v != i.v {
			t.Fatal("missing authorization")
		}
		post := func(offer, pass string) []byte {
			return mustJSON(t, map[string]string{"offer": offer, "current_password": pass})
		}
		form := post(testOffer, secret)
		for _, h := range []string{"X-CSRF-Token", "X-Observer-Web", "Origin"} {
			f.request(t, admin, route, form, 403, func(r *http.Request) { r.Header.Del(h) })
		}
		f.request(t, admin, route, form, 403, func(r *http.Request) { r.RemoteAddr = "100.64.0.4:1234" })
		f.request(t, admin, route, post("invalid", secret), 400)
		f.request(t, admin, route, mustJSON(t, map[string]string{"offer": testOffer, "current_password": secret, "path": "outside"}), 400)
		f.request(t, admin, route, post(testOffer, rand.Text()), 422)
		f.request(t, admin, route, post(strings.Repeat("0", 32), secret), 409)
		if i.calls.Load() != 0 {
			t.Fatal("unauthorized request reached the installer")
		}
		f.request(t, admin, route, form, 202)
		if w := f.request(t, admin, route, nil, 200); !strings.Contains(w.Body.String(), "installing") || strings.Contains(w.Body.String(), testOffer) {
			t.Fatal("unexpected installation receipt")
		}
		f.request(t, admin, route, form, 409)
		if i.calls.Load() != 1 {
			t.Fatal("replayed installation")
		}
	}
}

func TestLocalFullScopeAndLostReceipt(t *testing.T) {
	a := &dashboardAPI{}
	if a.fullStatus(t.Context()).State != "unsupported" {
		t.Fatal("implicit installation capability")
	}
	i := &fullFixture{v: LocalFullStatus{"ready", testOffer}, fail: true}
	a.cfg.LocalFull = i
	a.cfg.HostServer = true
	if a.fullStatus(t.Context()) != (LocalFullStatus{State: "existing"}) {
		t.Fatal("ready while sharing a working daemon")
	}
	a.cfg.HostServer = false
	for _, state := range []string{"existing", "unarmed", "unsupported", "installing", "installed", "review", "unexpected"} {
		got := (&dashboardAPI{cfg: PrivateConfig{LocalFull: &fullFixture{v: LocalFullStatus{state, testOffer}}}}).fullStatus(t.Context())
		if state == "unexpected" {
			state = "review"
		}
		if got.State != state || got.Offer != "" {
			t.Fatal("unsafe installation projection")
		}
	}
	f := makeWebTest(t, false)
	f.cfg.LocalFull = i
	f.restart(t)
	adminPassword, viewerPassword := rand.Text(), rand.Text()
	admin := signInAs(t, f, "owner", adminPassword, true)
	f.request(t, admin, webPrefix+"accounts", mustJSON(t, accountChange{"create", "reader", adminPassword, viewerPassword}), 204)
	reader := signInAs(t, f, "reader", viewerPassword, false)
	form := mustJSON(t, map[string]string{"offer": testOffer, "current_password": adminPassword})
	f.request(t, reader, webPrefix+"local-full", nil, 403)
	f.request(t, reader, webPrefix+"local-full", form, 403)
	w := f.request(t, admin, webPrefix+"local-full", form, 503)
	if strings.Contains(w.Body.String(), "sensitive") || strings.Contains(w.Body.String(), adminPassword) || i.calls.Load() != 1 {
		t.Fatal("local error leaked or request repeated")
	}
}
