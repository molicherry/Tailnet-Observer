package full

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

func networkFixture(now time.Time) CachedNetwork {
	return CachedNetwork{At: now.UTC(), UDP4: "reply", Regions4: 2, UDP6: "no-reply", Mapping: "varies", UPnP: "detected", PMP: "unseen", PCP: "unknown"}
}

func TestReadOverviewRequestsOnlyLocalProjection(t *testing.T) {
	for _, mode := range []string{"linux", "windows", "legacy", "withheld", "mixed", "redirect", "trailing", "canceled", "reporting", "reporting-extra"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := Frame{Revision: ingest.FullRevision, Self: "local-peer", Source: "mc-" + strings.Repeat("a", 32), Peers: map[string]protocol.CorePeer{}}
			p := "linux"
			if mode == "windows" {
				f.Revision, p = ingest.WindowsFullRevision, "windows"
			}
			net := networkFixture(time.Now().Add(-time.Second))
			if mode == "mixed" {
				f.Self = "other"
			}
			if mode == "withheld" {
				net.UDP6 = "not-checked"
			}
			wire := struct {
				Frame
				Network *CachedNetwork `json:",omitempty"`
			}{f, &net}
			if mode == "legacy" || mode == "reporting" {
				wire.Network = nil
			}
			raw, err := json.Marshal(wire)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "trailing" {
				raw = append(raw, '{', '}')
			}
			count := 0
			do := func(req *http.Request) (*http.Response, error) {
				count++
				if req.Method != "GET" || req.URL.String() != "http://local-tailscaled.sock/localapi/v0/observer/full" || req.Body != nil ||
					req.Header.Get(PassiveHeader) != "1" || req.Header.Get(protocol.RelaysHeader) != "1" {
					t.Fatal("not the original snapshot request")
				}
				if strings.HasPrefix(mode, "reporting") {
					if len(req.Header.Values(NetworkHeader)) != 0 {
						t.Fatal("reporting requested local-only data")
					}
				} else if req.Header.Get(NetworkHeader) != NetworkFormat || len(req.Header.Values(NetworkHeader)) != 1 {
					t.Fatal("missing opt-in")
				}
				if mode == "redirect" {
					req.URL.Path = "/localapi/v0/other"
				}
				if mode == "canceled" {
					cancel()
				}
				return &http.Response{StatusCode: 200, Request: req, Body: io.NopCloser(bytes.NewReader(raw))}, nil
			}
			var frame Frame
			var info *CachedNetwork
			if strings.HasPrefix(mode, "reporting") {
				frame, err = ReadLocalFrame(ctx, do, "local-peer", p)
			} else {
				frame, info, err = ReadLocalOverview(ctx, do, "local-peer", p)
			}
			if count != 1 {
				t.Fatalf("requests %d", count)
			}
			switch mode {
			case "linux", "windows":
				if err != nil || frame.Self != f.Self || info == nil || *info != net {
					t.Fatal("missing projection")
				}
			case "legacy", "reporting", "withheld":
				if err != nil || frame.Self != f.Self || info != nil {
					t.Fatal("unexpected network evidence or missing original frame")
				}
			default:
				if err != ErrCore || frame.Self != "" || info != nil {
					t.Fatal("should invalidate entire read")
				}
			}
			clean, err := json.Marshal(frame)
			if err != nil || bytes.Contains(clean, []byte("udp4")) || bytes.Contains(clean, []byte("Network")) {
				t.Fatal("daemon evidence in reporting frame")
			}
		})
	}
	noCall := func(*http.Request) (*http.Response, error) { t.Fatal("unexpected request"); return nil, ErrCore }
	for _, p := range []string{"android", "darwin", ""} {
		if _, _, err := ReadLocalOverview(t.Context(), noCall, "local-peer", p); err != ErrCore {
			t.Fatal("unexpected platform")
		}
	}
}

func TestCachedNetworkLimits(t *testing.T) {
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	n := networkFixture(now)
	if !n.ValidAt(now) || n.ValidAt(now.Add(-1)) || !n.ValidAt(now.Add(NetworkLifetime-1)) || n.ValidAt(now.Add(NetworkLifetime)) {
		t.Fatal("window")
	}
	wire, err := json.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", "null", "{}", string(wire) + "\n", strings.Repeat("a", 513),
		strings.Replace(string(wire), `"regions6":0,`, "", 1),
		strings.Replace(string(wire), `"regions6":0,`, `"regions6":0,"regions6":0,`, 1),
		strings.Replace(string(wire), `"regions6":0,`, `"other":null,"regions6":0,`, 1),
		string(wire) + "{}",
		strings.Replace(string(wire), "udp4", "UDP4", 1),
		strings.Replace(string(wire), "Z", "+00:00", 1),
	} {
		if cachedNetwork([]byte(s), now) != nil {
			t.Fatal("noncanonical network data accepted")
		}
	}
	for i, mutate := range []func(*CachedNetwork){
		func(v *CachedNetwork) { v.Regions4 = 0 }, func(v *CachedNetwork) { v.Regions4 = 65536 }, func(v *CachedNetwork) { v.Regions6 = -1 },
		func(v *CachedNetwork) { v.UDP6 = "reply" }, func(v *CachedNetwork) { v.UDP4 = "no-reply" }, func(v *CachedNetwork) { v.Regions4 = 0; v.UDP4 = "unknown" },
		func(v *CachedNetwork) { v.Mapping = "always" }, func(v *CachedNetwork) { v.UPnP = "" }, func(v *CachedNetwork) { v.PMP = "__proto__" },
		func(v *CachedNetwork) { v.PCP = "other" }, func(v *CachedNetwork) { v.At = now.In(time.FixedZone("local", 3600)) },
	} {
		bad := n
		mutate(&bad)
		b, e := json.Marshal(bad)
		if e != nil || bad.ValidAt(now) || cachedNetwork(b, now) != nil {
			t.Fatalf("case %d", i)
		}
	}
	n.Regions4, n.UDP4, n.Mapping, n.Regions6, n.UDP6 = 0, "unknown", "unknown", 65535, "reply"
	if !n.ValidAt(now) {
		t.Fatal("IPv6 evidence lost")
	}
}
