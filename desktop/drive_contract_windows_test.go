//go:build windows && integration && clientcontract

package main

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"tailscale.com/drive"
	"tailscale.com/drive/driveimpl"
	"tailscale.com/safesocket"
)

// Exercise the exact pinned daemon-side proxy against the local, unprivileged
// server. No external Drive or LocalAPI service, user directory, policy or
// account is consulted. Requests go through the session's real Windows pipe.
func TestDriveProxyAndDesktopAgree(t *testing.T) {
	if drive.AllowShareAs() {
		t.Fatal("unexpected per-user subprocess contract on Windows")
	}
	for _, mode := range []string{"readonly", "readwrite"} {
		t.Run(mode, func(t *testing.T) {
			m := shareFixture(t)
			if mode == "readwrite" {
				m.choices = []int{1}
			}
			if got := m.command("drive-share"); got != "drive-enabled" {
				t.Fatalf("enable: %s", got)
			}
			proxy := driveimpl.NewFileSystemForRemote(func(string, ...any) {})
			defer func() {
				if err := proxy.Close(); err != nil {
					t.Error("close proxy")
				}
			}()
			proxy.SetFileServerAddr(m.address)
			proxy.SetShares(m.shares)
			request := func(method, path string, permission drive.Permission) *httptest.ResponseRecorder {
				req := httptest.NewRequestWithContext(t.Context(), method, "http://fixture.invalid/docs/"+path, strings.NewReader("payload"))
				if method == "PROPFIND" {
					req.Body = nil
					req.ContentLength = 0
					req.Header.Set("Depth", "1")
				}
				w := httptest.NewRecorder()
				proxy.ServeHTTPWithPerms(drive.Permissions{"docs": permission}, w, req)
				if bytes.Contains(w.Body.Bytes(), []byte(m.d.sharing.Load().token)) || bytes.Contains(w.Body.Bytes(), []byte(m.pick)) {
					t.Fatal("private data in WebDAV response")
				}
				return w
			}
			read := request("GET", "sample.txt", drive.PermissionReadOnly)
			if read.Code != 200 || read.Body.String() != "hello" {
				t.Fatalf("read: %d", read.Code)
			}
			if w := request("GET", "sample.txt", drive.PermissionNone); w.Code < 400 {
				t.Fatalf("forbidden read: %d", w.Code)
			}
			if w := request("PROPFIND", "", drive.PermissionReadOnly); w.Code != 207 || !strings.Contains(w.Body.String(), "sample.txt") {
				t.Fatalf("listing: %d", w.Code)
			}
			if w := request("PUT", "new.txt", drive.PermissionReadOnly); w.Code != 403 {
				t.Fatalf("tailnet readonly: %d", w.Code)
			}
			w := request("PUT", "new.txt", drive.PermissionReadWrite)
			actual, err := os.ReadFile(filepath.Join(m.pick, "new.txt"))
			if mode == "readwrite" {
				if w.Code != 201 || err != nil || string(actual) != "payload" {
					t.Fatalf("permitted PUT: %d", w.Code)
				}
			} else if w.Code != 403 || !os.IsNotExist(err) {
				t.Fatalf("local readonly: %d", w.Code)
			}
			if got := m.command("drive-stop"); got != "drive-stopped" {
				t.Fatal("stop")
			}
		})
	}
}

// Verify the actual pipe, not just the descriptor passed to the constructor.
func TestDrivePipeIdentityAndDACL(t *testing.T) {
	m := shareFixture(t)
	if got := m.command("drive-share"); got != "drive-enabled" {
		t.Fatal(got)
	}
	s := m.d.sharing.Load()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c, err := safesocket.ConnectContext(ctx, s.addr)
	if err != nil {
		t.Fatal("cannot open the session pipe")
	}
	defer func() {
		if err := c.Close(); err != nil {
			t.Error("closing local pipe")
		}
	}()
	fd, ok := c.(interface{ Fd() uintptr })
	if !ok {
		t.Fatal("unexpected pipe type")
	}
	h := windows.Handle(fd.Fd())
	var pid uint32
	if windows.GetNamedPipeServerProcessId(h, &pid) != nil || pid != windows.GetCurrentProcessId() {
		t.Fatal("wrong pipe owner process")
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal("cannot read session pipe ACL", err)
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal("no local user")
	}
	owner, _, err := sd.Owner()
	if err != nil || !owner.Equals(u.User.Sid) {
		t.Fatal("pipe owner differs from desktop user")
	}
	a, _, err := sd.DACL()
	if err != nil || a == nil || a.AceCount != 2 {
		t.Fatal("unexpected session pipe ACL")
	}
	var user, system bool
	for i := range uint32(a.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(a, i, &ace) != nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Fatal("unexpected grant")
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		user = user || sid.Equals(u.User.Sid)
		system = system || sid.IsWellKnown(windows.WinLocalSystemSid)
	}
	if !user || !system {
		t.Fatal("unexpected pipe principal")
	}
}
