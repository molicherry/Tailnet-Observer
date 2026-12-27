package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	d "github.com/molicherry/Tailnet-Observer/pkg/protocol/derp"
)

func TestManagementDraftBoundary(t *testing.T) {
	for _, secure := range []bool{false, true} {
		f := makeWebTest(t, secure)
		route := webPrefix + "derp"
		calls := 0
		f.cfg.DERP = func(ctx context.Context, v *d.Draft) (d.Overview, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Error("missing deadline")
			}
			if v != nil {
				calls++
			}
			return d.Overview{Nodes: []d.Node{}, Plans: []d.Plan{}, Now: 100}, nil
		}
		f.restart(t)
		f.request(t, &browserTest{}, route, nil, 401)
		passwd, viewerPass := rand.Text(), rand.Text()
		admin := signInAs(t, f, "operator", passwd, true)
		f.request(t, admin, webPrefix+"accounts", mustJSON(t, accountChange{"create", "readuser", passwd, viewerPass}), 204)
		reader := signInAs(t, f, "readuser", viewerPass, false)
		form := d.Draft{Node: "lab", Action: "healthcheck", Revision: d.Hash("ok")}
		good := mustJSON(t, form)
		f.request(t, reader, route, nil, 403)
		f.request(t, reader, route, good, 403)
		for _, h := range []string{"X-CSRF-Token", "X-Observer-Web", "Origin"} {
			f.request(t, admin, route, good, 403, func(r *http.Request) { r.Header.Del(h) })
		}
		for _, action := range []string{"approve", "commit", "remove", "exec", "reconfigure"} {
			form.Action = action
			f.request(t, admin, route, mustJSON(t, form), 400)
		}
		f.request(t, admin, route, []byte(`{"command":"shell"}`), 400)
		if calls != 0 {
			t.Fatal("invalid draft reached manager")
		}
		for _, body := range [][]byte{nil, good} {
			w := f.request(t, admin, route, body, 200)
			var response struct{ Status string }
			if json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Status != "ready" || strings.Contains(w.Body.String(), passwd) {
				t.Fatal("unexpected dashboard projection")
			}
		}
		if calls != 1 {
			t.Fatal("missing draft")
		}
	}
}
