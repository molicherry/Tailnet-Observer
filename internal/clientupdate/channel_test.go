package clientupdate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func kit(t *testing.T, v string) (ed25519.PublicKey, []byte) {
	t.Helper()
	dir := t.TempDir()
	files := map[string][]byte{
		"BUILD.txt":       []byte("test package\n" + release.SingleSetupRecord + "\n" + release.UpdateVersionLine + v + "\n"),
		"Sys-LICENSE.txt": []byte("fixture"), "Go-LICENSE.txt": []byte("fixture"),
		release.SetupName: bytes.Repeat([]byte("non-executable fixture"), 4000),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := release.Prepare(t.Context(), dir, release.Target{Version: release.WindowsSetup, Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	defer clear(key)
	data, e := os.ReadFile(filepath.Join(dir, release.Manifest))
	if e != nil {
		t.Fatal(e)
	}
	if err := os.WriteFile(filepath.Join(dir, release.Signature), ed25519.Sign(key, data), 0600); err != nil {
		t.Fatal(err)
	}
	buf := new(bytes.Buffer)
	if err := release.PackSetup(t.Context(), dir, pub, buf); err != nil {
		t.Fatal(err)
	}
	return pub, buf.Bytes()
}

func TestTrustedRootAndVersionPolicy(t *testing.T) {
	base := Trust{"https://updates.example.invalid/release/", "preview", strings.Repeat("1a", 32), strings.Repeat("1b", 32)}
	if !base.Valid("25h") {
		t.Fatal("fixture")
	}
	for _, root := range []string{
		"http://example.invalid/", "https://a:b@example.invalid/", "https://example.invalid/?extra", "https://example.invalid/#x",
		"https://127.0.0.1/", "https://host.local/", "https://example.invalid/../", "https://-.example/", "https://example.invalid/v1//",
		"https://example.invalid/ -X", "https://example.invalid", "https://bad.host:1234/", "https://example.invalid/%2F",
	} {
		v := base
		v.Root = root
		if v.Valid("25h") {
			t.Fatal("untrusted root")
		}
	}
	a := base
	a.SetupKey = a.FeedKey
	if a.Valid("25h") {
		t.Fatal("shared trust root")
	}
	for _, p := range []struct {
		ch, x, y string
		want     int
		ok       bool
	}{
		{"stable", "v1.10.0", "v1.2.9", 1, true}, {"stable", "v2.0.0", "v2.0.1", -1, true},
		{"beta", "v1.1.1-beta.10", "v1.1.1-beta.9", 1, true}, {"preview", "26a", "25z", 1, true},
		{"beta", "v1.0.0", "v1.0.0-beta.1", 0, false}, {"preview", "25a", "25a", 0, true},
		{"stable", "v1.0.0-beta.2", "v1.0.0", 0, false}, {"preview", "25h", "25h-r2", 0, false},
		{"stable", "v01.0.0", "v1.0.0", 0, false}, {"stable", "v2.0.0", "25a", 0, false},
	} {
		if d, ok := compare(p.ch, p.x, p.y); d != p.want || ok != p.ok {
			t.Fatal(p)
		}
	}
}

func TestChannelEndToEnd(t *testing.T) {
	now := time.Unix(1800000000, 0)
	setup, body := kit(t, "25j")
	feed, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	defer clear(key)
	doc, e := Prepare(t.Context(), bytes.NewReader(body), int64(len(body)), setup, "preview", "25j", 9, now.Add(-time.Hour), now.Add(time.Hour))
	if e != nil {
		t.Fatal(e)
	}
	if _, e := Prepare(t.Context(), bytes.NewReader(body), int64(len(body)), setup, "preview", "25k", 9, now, now.Add(time.Hour)); e == nil {
		t.Fatal("different build name")
	}
	sum := sha256.Sum256(body)
	asset := "/test/sha256/" + hex.EncodeToString(sum[:]) + "/" + release.SetupName
	var attempts atomic.Int32
	var mode atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.Method != "GET" || r.URL.RawQuery != "" || r.Host != "updates.example.invalid" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" || r.UserAgent() != "Tailnet-Observer-Update" || r.Header.Get("Accept-Encoding") != "" {
			t.Error("request leaked an identifier")
		}
		m := mode.Load()
		if m == 1 {
			http.Redirect(w, r, "https://other.example.invalid/", 302)
			return
		}
		if m == 2 {
			w.Header().Set("Content-Encoding", "gzip")
		}
		d := doc
		if m == 3 {
			d = append(bytes.Clone(doc), ' ')
		}
		switch r.URL.Path {
		case "/test/windows-amd64/preview.json":
			if m == 4 {
				d = bytes.Repeat(d, 20)
			}
			if _, err := w.Write(d); err != nil && m != 4 {
				t.Error(err)
			}
		case "/test/windows-amd64/preview.json.sig":
			sig := ed25519.Sign(key, d)
			if m == 5 {
				sig[0] ^= 1
			}
			if _, err := w.Write(sig); err != nil {
				t.Error(err)
			}
		case asset:
			data := bytes.Clone(body)
			if m == 6 {
				data[0] ^= 1
			}
			if m == 7 {
				data = data[:len(data)-1]
			}
			if m == 8 {
				data = append(data, 0)
			}
			if _, err := w.Write(data); err != nil && m != 7 && m != 8 {
				t.Error(err)
			}
		default:
			t.Errorf("unplanned request")
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c, e := New(Trust{"https://updates.example.invalid/test/", "preview", hex.EncodeToString(feed), hex.EncodeToString(setup)}, "25i")
	if e != nil {
		t.Fatal(e)
	}
	c.now = func() time.Time { return now }
	// Pin only the synthetic, local listener in this test. Keep certificate
	// and host verification active and never resolve public hostnames.
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	tr := c.transport.(*http.Transport)
	if tr.Proxy != nil || !tr.DisableCompression || tr.TLSClientConfig != nil {
		t.Fatal("unsafe defaults")
	}
	tr.TLSClientConfig = &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12}
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	ctx := t.Context()
	cand, newer, err := c.Check(ctx, "25i", Floor{})
	if err != nil || !newer || attempts.Load() != 2 || cand.Info().Version != "25j" {
		t.Fatalf("check %v", err)
	}
	floor := cand.Floor()
	if _, newer, err := c.Check(ctx, "25j", floor); err != nil || newer {
		t.Fatal("current revision")
	}
	if _, _, err := c.Check(ctx, "25k", floor); err != ErrStale {
		t.Fatal("downgrade")
	}
	for _, old := range []Floor{{10, "25i", floor.Fingerprint}, {8, "26b", floor.Fingerprint}, {9, "25j", strings.Repeat("33", 32)}, {0, "25j", floor.Fingerprint}} {
		if _, _, err := c.Check(ctx, "25i", old); err != ErrStale {
			t.Fatal("floor ignored")
		}
	}
	for i := int32(1); i <= 5; i++ {
		mode.Store(i)
		if _, _, err := c.Check(ctx, "25i", floor); err == nil {
			t.Fatalf("bad index %d", i)
		}
	}
	for _, i := range []int32{6, 7, 8, 0} {
		mode.Store(i)
		f, err := os.CreateTemp(t.TempDir(), "sample")
		if err != nil {
			t.Fatal(err)
		}
		e := c.Download(ctx, cand, "25i", floor, f)
		if (e == nil) != (i == 0) {
			t.Fatalf("image %d: %v", i, e)
		}
		if i == 0 {
			if _, err := f.WriteAt([]byte{0}, 4); err != nil {
				t.Fatal(err)
			}
			if c.Verify(ctx, cand, "25i", floor, f, int64(len(body))) == nil {
				t.Fatal("modified on disk")
			}
		}
		if f.Close() != nil {
			t.Fatal("close")
		}
	}
	if err := c.Verify(ctx, cand, "25i", floor, bytes.NewReader(body), int64(len(body))); err != nil {
		t.Fatal(err)
	}
	c.setupKey = feed
	if c.Verify(ctx, cand, "25i", floor, bytes.NewReader(body), int64(len(body))) != ErrSignature {
		t.Fatal("wrong setup key")
	}
	c.setupKey = setup
	now = now.Add(time.Hour)
	if err := c.Verify(ctx, cand, "25i", floor, bytes.NewReader(body), int64(len(body))); err != ErrStale {
		t.Fatal("expired index")
	}
	z, cancel := context.WithCancel(ctx)
	cancel()
	n := attempts.Load()
	if _, _, err := c.Check(z, "25i", floor); !errors.Is(err, context.Canceled) || attempts.Load() != n {
		t.Fatal("cancelled")
	}
	if _, err := digest(ctx, bytes.NewReader(body[:2]), int64(len(body))); !errors.Is(err, ErrLocal) {
		t.Fatal("short file")
	}
	if _, err := digest(ctx, io.NewSectionReader(bytes.NewReader(body), 0, 1), 1); err != nil {
		t.Fatal(err)
	}
}
