package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func newWinVault(t *testing.T) winVault {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	d := winVault{filepath.Join(t.TempDir(), "isolated"), winAccess{user.User.Sid}}
	if err := d.access.directory(t.Context(), d.dir, true); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestWinEnvelopeFormats(t *testing.T) {
	for data, want := range map[string]string{
		`{"_machinekey":"opaque","profile":"other"}`:                                           "file",
		`{"data":"opaque","nonce":"nonce","key":{"Public":"a","Private":"b"}}`:                 "tpm",
		`{"key":{"Private":"b","Public":"a"},"nonce":"nonce","data":"opaque","extra":"other"}`: "",
		`{"_machinekey":"x","nonce":"y"}`:                                                      "", `{"_machinekey":""}`: "", `{"_machinekey":"x","_machinekey":"y"}`: "",
		`{"data":"opaque","nonce":"nonce","key":{"Public":"a","Public":"b"}}`: "",
		`{"nonce":"nonce","key":{},"data":"x"}`:                               "", `{"_machinekey":"a"}true`: "", `{"_machinekey":"x","public":1}`: "",
		`{"key":{"Private":"p","Public":"u"},"data":"d","nonce":null}`: "", `[]`: "", `null`: "", `{}`: "",
	} {
		if got := windowsFormat([]byte(data)); got != want {
			t.Errorf("shape %q: %q, expected %q", data, got, want)
		}
	}
}

func TestWinRecoveryAccess(t *testing.T) {
	a, err := adminAccess()
	if err != nil {
		t.Fatal(err)
	}
	for _, directory := range []bool{true, false} {
		sa, e := a.attributes(directory)
		if e != nil || !a.allows(sa.SecurityDescriptor, directory) || a.allows(sa.SecurityDescriptor, !directory) {
			t.Fatal("wrong intended ACL", e)
		}
	}
	for _, s := range []string{
		"O:BAD:P(A;;FA;;;SY)(A;;FA;;;WD)",
		"O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)",
		"O:WDD:P(A;;FA;;;SY)(A;;FA;;;BA)",
		"O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;WD)",
		"O:BAD:P(A;;FA;;;BA)(A;;FA;;;BA)",
		"O:BAD:P(D;;FA;;;SY)(A;;FA;;;BA)",
		"O:BAD:P(A;;FR;;;SY)(A;;FA;;;BA)",
	} {
		sd, err := windows.SecurityDescriptorFromString(s)
		if err != nil || a.allows(sd, false) {
			t.Error("untrusted ACL", err)
		}
	}
}

func TestWinSharedStateAccess(t *testing.T) {
	a, err := adminAccess()
	if err != nil {
		t.Fatal(err)
	}
	for acl, want := range map[string]bool{
		"O:BAD:(A;ID;FA;;;SY)(A;ID;FA;;;BA)":  true,
		"O:BUD:(A;ID;FA;;;SY)(A;ID;FA;;;BA)":  false,
		"O:BAD:P(A;ID;FA;;;SY)(A;ID;FA;;;BA)": false,
		"O:BAD:(A;ID;FA;;;SY)(A;;FA;;;BA)":    false,
	} {
		sd, err := windows.SecurityDescriptorFromString(acl)
		if err != nil || a.checkAccess(sd, false, true) != want || a.allows(sd, false) {
			t.Error("unexpected shared file ACL decision", acl, err)
		}
	}
}

// Windows splits each inheritable GENERIC_ALL entry from the stock
// client into an effective file access mask and a generic inherit-only ACE.
func TestWinStockDirectoryACL(t *testing.T) {
	a, err := adminAccess()
	if err != nil {
		t.Fatal(err)
	}
	const system = "(A;;FA;;;SY)(A;OICIIO;GA;;;SY)"
	const admins = "(A;;FA;;;BA)(A;OICIIO;GA;;;BA)"
	for _, tc := range []struct {
		name, descriptor string
		want             bool
	}{
		{"stock", "O:SYD:P" + system + admins, true},
		{"reordered", "O:BAD:P" + admins + system, true},
		{"not protected", "O:SYD:" + system + admins, false},
		{"wrong owner", "O:BUD:P" + system + admins, false},
		{"third trustee", "O:SYD:P" + system + admins + "(A;;FR;;;BU)", false},
		{"missing inheritance", "O:SYD:P" + system + "(A;;FA;;;BA)(A;;FA;;;BA)", false},
		{"wrong child", "O:SYD:P" + system + "(A;;FA;;;BA)(A;OICIIO;GA;;;BU)", false},
		{"not inherit-only", "O:SYD:P" + system + "(A;;FA;;;BA)(A;OICI;GA;;;BA)", false},
		{"parent inherited", "O:SYD:P" + system + "(A;ID;FA;;;BA)(A;OICIIO;GA;;;BA)", false},
		{"wrong mask", "O:SYD:P" + system + "(A;;FR;;;BA)(A;OICIIO;GA;;;BA)", false},
		{"deny", "O:SYD:P" + system + "(D;;FA;;;BA)(A;OICIIO;GA;;;BA)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(tc.descriptor)
			if err != nil {
				t.Fatal(err)
			}
			if a.checkAccess(sd, true, true) != tc.want {
				t.Fatal("unexpected stock directory decision")
			}
			if a.allows(sd, true) {
				t.Fatal("stock permission layout accepted on recovery storage")
			}
			if a.allows(sd, false) || a.checkAccess(sd, false, true) {
				t.Fatal("directory grant accepted on a file")
			}
		})
	}
}

// Mirror paths.ensureStateDirPermsWindows with the test SID instead of
// Administrators. Refuse to change any directory not created by this test.
func createStockTestDir(t *testing.T, path string, a winAccess) {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(path)
	sa, e := a.attributes(true)
	if err != nil || e != nil || windows.CreateDirectory(ptr, sa) != nil {
		t.Fatal("new stock directory required")
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	var access []windows.EXPLICIT_ACCESS
	for _, who := range []*windows.SID{system, a.principal} {
		access = append(access, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.SET_ACCESS,
			Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_USER,
				TrusteeValue: windows.TrusteeValueFromSID(who),
			},
		})
	}
	acl, err := windows.ACLFromEntries(access, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWinStockDirectoryOnDisk(t *testing.T) {
	d := newWinVault(t)
	path := filepath.Join(t.TempDir(), "stock")
	createStockTestDir(t, path, d.access)
	stock, recovery := d.access.checkDirectory(t.Context(), path, true), d.access.directory(t.Context(), path, false)
	if stock != nil || recovery == nil {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		acl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		for i := uint32(0); i < uint32(acl.AceCount); i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(acl, i, &ace); err != nil {
				t.Fatal(err)
			}
			t.Logf("ACE flags %x mask %x", ace.Header.AceFlags, ace.Mask)
		}
		t.Fatal("stock and recovery ACLs confused", stock, recovery)
	}
	// An elevated token can default to Administrators as the file owner.
	// Pin only the test owner. Windows must still inherit the entire DACL.
	owner, err := windows.SecurityDescriptorFromString("O:" + d.access.principal.String())
	if err != nil {
		t.Fatal(err)
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: owner}
	sa.Length = uint32(unsafe.Sizeof(sa))
	name, err := windows.UTF16PtrFromString(filepath.Join(path, "synthetic-state"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := windows.CloseHandle(h); err != nil {
			t.Error(err)
		}
	}()
	if !d.access.stateFile(h) || !d.access.valid(h, false, true) {
		t.Fatal("state file did not inherit private grants")
	}
	if d.access.valid(h, false, false) {
		t.Fatal("inherited state file accepted as protected recovery storage")
	}
}

func TestWinRecoveryVault(t *testing.T) {
	d := newWinVault(t)
	ctx := t.Context()
	if _, err := d.load(); err != nil {
		t.Fatal(err)
	}
	f, err := d.lock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			other, e := d.lock(ctx)
			if e == nil {
				if err := other.Close(); err != nil {
					t.Error(err)
				}
			}
			if !errors.Is(e, errExclusive) {
				t.Errorf("shared writer: %v", e)
			}
		})
	}
	wg.Wait()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"_machinekey":"synthetic-opaque-snapshot"}`)
	name := winBackupName(demoRun, false)
	if err := d.sealed(name, data, false); err != nil {
		t.Fatal(err)
	}
	raw, err := d.read(name, 4096)
	if err != nil || bytes.Contains(raw, []byte("synthetic-opaque")) {
		t.Fatal("backup not protected", err)
	}
	if d.sealed(name, []byte("overwrite"), false) == nil || d.sealed(name, data, true) == nil {
		t.Fatal("overwrote backup")
	}
	other := winBackupName(demoRun, true)
	if err := d.write(other, raw, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.unseal(other, 4096); err == nil {
		t.Fatal("swapped snapshots")
	}
	if d.write("../outside", data, false) == nil || d.write(`C:\outside`, data, false) == nil || d.write("file:ads", data, false) == nil {
		t.Fatal("unsafe name")
	}
	if err := os.Link(filepath.Join(d.dir, name), filepath.Join(d.dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.read(name, 4096); err == nil {
		t.Fatal("multiple links")
	}
	if err := os.WriteFile(filepath.Join(d.dir, "public"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.read("public", 4096); err == nil {
		t.Fatal("inherited permissions substituted for protected ACL")
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := d.lock(c); err == nil {
		t.Fatal("cancelled lock")
	}
}

func TestWinBootAndRecoveryPulse(t *testing.T) {
	now, err := (nativeWindows{}).clock()
	next, e := (nativeWindows{}).clock()
	if err != nil || e != nil || !now.live(next) {
		t.Fatal("unable to identify same boot", err, e)
	}
	first := winPulse{Instance: demoRun, Nonce: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Time: now}
	if first.fresh(demoRun, "", next) {
		t.Fatal("legacy service cannot recover new journals")
	}
	first.MaxSchema = preserveSchema
	if !first.fresh(demoRun, "", next) || first.fresh(demoRun, first.Nonce, next) || first.fresh(first.Nonce, "", next) {
		t.Fatal("replay accepted")
	}
	next.UTC += 11
	if first.fresh(demoRun, "", next) {
		t.Fatal("stale wall time")
	}
	next = now
	next.Uptime += time.Minute
	if first.fresh(demoRun, "", next) {
		t.Fatal("stale monotonic time")
	}
	next = now
	next.Boot = hash([]byte("different boot"))
	if first.fresh(demoRun, "", next) {
		t.Fatal("pulse across boots")
	}
}
