//go:build windows && integration && clientcontract

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/envknob/featureknob"
)

// These checks exercise the pinned library's API contracts only. No running
// daemon, Windows account, file system or network is involved. They do not
// grant permission to expose these capabilities in the desktop application.
type clientExchange struct {
	method, path string
	status       int
	body         string
}

type contractTransport struct {
	t     *testing.T
	steps []clientExchange
}

func (f *contractTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer func() {
			if err := req.Body.Close(); err != nil {
				f.t.Error("closing synthetic request")
			}
		}()
	}
	if len(f.steps) == 0 || req.URL.Host != apitype.LocalAPIHost || req.Header.Get("Authorization") != "" ||
		req.URL.User != nil || req.URL.Scheme != "http" || req.Context().Err() != nil {
		f.t.Error("unexpected client request")
		return nil, errors.New("unexpected request")
	}
	step := f.steps[0]
	f.steps = f.steps[1:]
	if step.method != req.Method || req.URL.RequestURI() != "/localapi/v0/"+step.path {
		f.t.Error("unexpected LocalAPI operation or escaping")
		return nil, errors.New("unexpected operation")
	}
	if req.Method == http.MethodPut {
		if req.ContentLength != 4 || req.Body == nil {
			return nil, errors.New("unexpected synthetic upload size")
		}
		data, err := io.ReadAll(io.LimitReader(req.Body, 5))
		if err != nil || string(data) != "demo" {
			return nil, errors.New("synthetic bytes differ")
		}
	}
	return &http.Response{Request: req, StatusCode: step.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(step.body)), ContentLength: int64(len(step.body))}, nil
}

func contractClient(t *testing.T, steps ...clientExchange) (context.Context, *local.Client) {
	t.Helper()
	tr := &contractTransport{t, steps}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(func() {
		cancel()
		if len(tr.steps) != 0 {
			t.Errorf("unexercised LocalAPI operations: %d", len(tr.steps))
		}
	})
	return ctx, &local.Client{OmitAuth: true, Transport: tr}
}

func TestWindowsClientContracts(t *testing.T) {
	t.Run("Taildrop", func(t *testing.T) {
		// A literal percent, hash, space and non-ASCII name must travel as a
		// single component. The simulated queue is acknowledged only on readback.
		const name = "测 #%.txt"
		const escaped = "%E6%B5%8B%20%23%25.txt"
		ctx, c := contractClient(t,
			clientExchange{"GET", "file-targets", 200, `[{"Node":{"StableID":"fixture"}}]`},
			clientExchange{"PUT", "file-put/fixture/" + escaped, 200, ""},
			clientExchange{"GET", "files/?waitsec=0", 200, `[{"Name":"测 #%.txt","Size":4}]`},
			clientExchange{"GET", "files/" + escaped, 200, "demo"},
			clientExchange{"DELETE", "files/" + escaped, 204, ""},
			clientExchange{"GET", "files/?waitsec=0", 200, "[]"},
		)
		targets, err := c.FileTargets(ctx)
		if err != nil || len(targets) != 1 || targets[0].Node == nil || targets[0].Node.StableID != "fixture" {
			t.Fatal("synthetic target missing")
		}
		if err := c.PushFile(ctx, targets[0].Node.StableID, 4, name, strings.NewReader("demo")); err != nil {
			t.Fatal("synthetic send failed")
		}
		queue, err := c.WaitingFiles(ctx)
		if err != nil || len(queue) != 1 || queue[0].Name != name || queue[0].Size != 4 {
			t.Fatal("synthetic queue mismatch")
		}
		body, size, err := c.GetWaitingFile(ctx, name)
		if err != nil {
			t.Fatal("synthetic read failed")
		}
		data, err := io.ReadAll(io.LimitReader(body, 5))
		if closeErr := body.Close(); err != nil || closeErr != nil || size != 4 || string(data) != "demo" {
			t.Fatal("synthetic download mismatch")
		}
		if err := c.DeleteWaitingFile(ctx, name); err != nil {
			t.Fatal("synthetic completion failed")
		}
		if left, err := c.WaitingFiles(ctx); err != nil || len(left) != 0 {
			t.Fatal("synthetic queue not empty")
		}
	})
	t.Run("Denied", func(t *testing.T) {
		ctx, c := contractClient(t,
			clientExchange{"GET", "file-targets", 200, "[]"},
			clientExchange{"GET", "files/absent", 404, "missing"},
			clientExchange{"GET", "drive/shares", 403, "denied"},
			clientExchange{"POST", "profiles/blocked", 403, "denied"},
		)
		if targets, err := c.FileTargets(ctx); err != nil || len(targets) != 0 {
			t.Fatal("empty targets changed")
		}
		if body, _, err := c.GetWaitingFile(ctx, "absent"); err == nil || body != nil {
			t.Fatal("missing file was returned")
		}
		if shares, err := c.DriveShareList(ctx); err == nil || len(shares) != 0 {
			t.Fatal("denied shares must not be reported as accessible")
		}
		if err := c.SwitchProfile(ctx, "blocked"); err == nil {
			t.Fatal("denied profile switch accepted")
		}
	})
	t.Run("DriveList", func(t *testing.T) {
		ctx, c := contractClient(t, clientExchange{"GET", "drive/shares", 200, `[{"name":"synthetic"}]`})
		shares, err := c.DriveShareList(ctx)
		if err != nil || len(shares) != 1 || shares[0] == nil || shares[0].Name != "synthetic" {
			t.Fatal("synthetic share not listed")
		}
	})
	t.Run("TailnetProfiles", func(t *testing.T) {
		// Check the active profile separately from the saved profiles. This
		// says nothing about simultaneous Windows logon sessions.
		const both = `[{"ID":"one"},{"ID":"two"}]`
		ctx, c := contractClient(t,
			clientExchange{"GET", "profiles/current", 200, `{"ID":"one"}`},
			clientExchange{"GET", "profiles/", 200, both},
			clientExchange{"POST", "profiles/two", 204, ""},
			clientExchange{"GET", "profiles/current", 200, `{"ID":"two"}`},
			clientExchange{"GET", "profiles/", 200, both},
		)
		old, profiles, err := c.ProfileStatus(ctx)
		if err != nil || old.ID != "one" || len(profiles) != 2 || profiles[1].ID != "two" {
			t.Fatal("synthetic profile inventory mismatch")
		}
		if err := c.SwitchProfile(ctx, profiles[1].ID); err != nil {
			t.Fatal("synthetic profile switch failed")
		}
		active, profiles, err := c.ProfileStatus(ctx)
		if err != nil || active.ID != "two" || len(profiles) != 2 {
			t.Fatal("synthetic profile readback mismatch")
		}
	})
	t.Run("WindowsSSHServerUnavailable", func(t *testing.T) {
		if featureknob.CanRunTailscaleSSH() == nil {
			t.Fatal("upstream platform support changed, review PRD 7.4 before exposing SSH")
		}
	})
}
