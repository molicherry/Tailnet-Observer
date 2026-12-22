package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/drive"
)

type toolRoundTrip func(*http.Request) (*http.Response, error)

func (f toolRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type receipt struct {
	io.Reader
	closed bool
}

func (r *receipt) Close() error { r.closed = true; return nil }

func TestToolPipeAllowlist(t *testing.T) {
	for _, p := range []string{
		"GET /localapi/v0/status", "DELETE /localapi/v0/profiles/a001", "POST /localapi/v0/profiles/new",
		"GET /localapi/v0/file-put/peer/test", "PUT /localapi/v0/file-put/peer/a%2Fb", "PUT /localapi/v0/file-put/peer/a%5Cb",
		"PUT /localapi/v0/file-put/%2e%2e/a", "PUT /localapi/v0/file-put/peer/..", "GET /localapi/v0/files/%2e%2e",
		"GET /localapi/v0/files/CON.txt", "DELETE /localapi/v0/files/name:stream", "GET /localapi/v0/files/?waitsec=1",
		"POST /localapi/v0/drive/shares", "GET /localapi/v0/drive/shares?hidden=1", "GET /localapi/v0/file-targets#x",
		"GET /localapi/v0/files/?waitsec=0&extra=1", "POST /localapi/v0/profiles/ab2g",
	} {
		method, path, _ := strings.Cut(p, " ")
		u, err := url.Parse("http://" + apitype.LocalAPIHost + path)
		if err != nil || toolPath(method, u) {
			t.Fatalf("unexpected path decision %s", p)
		}
	}
	denied := toolTransport{toolRoundTrip(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected request"); return nil, errControl })}
	for _, hdr := range []string{"Cookie", "Authorization", "Host", "scheme", "cancel"} {
		ctx, cancel := context.WithCancel(t.Context())
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+apitype.LocalAPIHost+"/localapi/v0/file-targets", nil)
		if err != nil {
			t.Fatal(err)
		}
		switch hdr {
		case "Host":
			req.Host = "not-local.invalid"
		case "scheme":
			req.URL.Scheme = "https"
		case "cancel":
			cancel()
		default:
			req.Header.Set(hdr, "fixture")
		}
		if _, err := denied.RoundTrip(req); err == nil {
			t.Fatal("unexpected header accepted")
		}
		cancel()
	}
}

func TestToolClientUsesPinnedLocalRequests(t *testing.T) {
	var steps []string
	tr := toolTransport{toolRoundTrip(func(req *http.Request) (*http.Response, error) {
		path := req.Method + " " + strings.TrimPrefix(req.URL.RequestURI(), "/localapi/v0/")
		steps = append(steps, path)
		status, body := 200, "[]"
		var payload string
		if req.Body != nil {
			b, err := io.ReadAll(req.Body)
			if req.Body.Close() != nil || err != nil {
				t.Fatal("body read")
			}
			payload = string(b)
		}
		switch path {
		case "GET file-targets", "GET files/?waitsec=0", "GET profiles/", "GET drive/shares":
		case "GET profiles/current":
			body = `{"ID":"a001"}`
		case "POST profiles/aa01", "DELETE files/%E6%B5%8B%20%23%25.txt":
			status, body = 204, ""
		case "GET files/%E6%B5%8B%20%23%25.txt":
			body = "demo"
		case "PUT file-put/fixture/%E6%B5%8B%20%23%25.txt":
			if payload != "demo" {
				t.Fatal("wrong file body")
			}
		case "PUT file-put/fixture/empty.txt":
			if req.Body != http.NoBody || req.ContentLength != 0 {
				t.Fatal("empty file changed")
			}
		case "PUT drive/shares", "PUT drive/fileserver-address":
			if payload == "" {
				t.Fatal("missing body")
			}
			status, body = 201, ""
		case "DELETE drive/shares":
			if payload != "docs" {
				t.Fatal("wrong share")
			}
			status, body = 204, ""
		default:
			t.Fatalf("unexpected LocalAPI request %s", path)
		}
		return &http.Response{StatusCode: status, Request: req, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}, nil
	})}
	c := &local.Client{Transport: tr, OmitAuth: true, UseSocketOnly: true}
	ctx := t.Context()
	p, _, err := c.ProfileStatus(ctx)
	if err != nil || p.ID != "a001" || c.SwitchProfile(ctx, "aa01") != nil {
		t.Fatal("profile contract")
	}
	if _, err := c.FileTargets(ctx); err != nil {
		t.Fatal("targets")
	}
	const name = "测 #%.txt"
	if c.PushFile(ctx, "fixture", 4, name, strings.NewReader("demo")) != nil ||
		c.PushFile(ctx, "fixture", 0, "empty.txt", strings.NewReader("")) != nil {
		t.Fatal("push contract")
	}
	if _, err := c.WaitingFiles(ctx); err != nil {
		t.Fatal("queue")
	}
	body, n, err := c.GetWaitingFile(ctx, name)
	if err != nil || n != 4 || body.Close() != nil || c.DeleteWaitingFile(ctx, name) != nil {
		t.Fatal("receipt contract")
	}
	if _, err := c.DriveShareList(ctx); err != nil || c.DriveShareSet(ctx, &drive.Share{Name: "docs"}) != nil || c.DriveSetServerAddr(ctx, "fixture") != nil || c.DriveShareRemove(ctx, "docs") != nil {
		t.Fatal("share contract")
	}
	if len(steps) != 13 {
		t.Fatalf("request count %d", len(steps))
	}
}

func TestPushFileRequiresCompleteReceipt(t *testing.T) {
	for _, tc := range []struct {
		status int
		size   int64
		body   string
		ok     bool
	}{
		{200, 4, "demo", true}, {200, 9, "broken", false}, {302, 0, "", false}, {403, 0, "", false}, {200, -1, strings.Repeat("x", 65537), false},
	} {
		reply := &receipt{Reader: strings.NewReader(tc.body)}
		tr := toolTransport{toolRoundTrip(func(r *http.Request) (*http.Response, error) {
			if err := r.Body.Close(); err != nil {
				t.Fatal(err)
			}
			return &http.Response{Request: r, Header: http.Header{}, StatusCode: tc.status, ContentLength: tc.size, Body: reply}, nil
		})}
		c := local.Client{Transport: tr, OmitAuth: true, UseSocketOnly: true}
		if err := c.PushFile(t.Context(), "fixture", 2, "test.txt", strings.NewReader("ab")); (err == nil) != tc.ok || !reply.closed {
			t.Fatal("receipt was not validated and closed")
		}
	}
	r := limitedToolBody{ReadCloser: io.NopCloser(strings.NewReader("abc")), left: 2}
	if _, err := io.ReadAll(&r); !errors.Is(err, errControl) || r.Close() != nil {
		t.Fatal("oversized reply")
	}
}
