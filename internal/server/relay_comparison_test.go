package server

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPrivateRelayComparisonPathAndGrant(t *testing.T) {
	now := time.Now()
	cut := now.Add(-2 * time.Hour).Truncate(time.Minute).Unix()
	raw := strconv.FormatInt(cut, 10)
	base := webPrefix + "links/a.b/history/compare/"
	path := base + raw + "/1"
	peer, sec, h, ok := relayComparisonPath(path, now)
	if !ok || peer != "a.b" || sec != cut || h != 1 {
		t.Fatal("lost direction or period")
	}
	if _, _, ok := historyPath(path, now); ok {
		t.Fatal("comparison is not a legacy history range")
	}
	for _, s := range []string{"0" + raw + "/1", raw + "/01", raw + "/1/", raw + "/-1", "+" + raw + "/1", raw + "/1/2", raw + "/120", raw + "/1?x=1", "", raw} {
		if _, _, _, ok := relayComparisonPath(base+s, now); ok {
			t.Error(s)
		}
	}
	for _, secure := range []bool{false, true} {
		f, b := collectorFixture(t, secure)
		route := webPrefix + "collectors/fc-" + strings.Repeat("b", 32) + "/" + strings.TrimPrefix(path, webPrefix)
		f.request(t, &browserTest{}, route, nil, 401)
		f.request(t, b, path, nil, 404)
		f.request(t, b, route, nil, 404)
		f.request(t, b, strings.Replace(route, "fc-", "lc-", 1), nil, 404)
		f.request(t, b, route, []byte("{}"), 404)
		f.request(t, b, route, nil, 403, func(r *http.Request) { r.Header.Del("X-Observer-Web") })
		f.request(t, b, route+"?other=yes", nil, 403)
	}
}
