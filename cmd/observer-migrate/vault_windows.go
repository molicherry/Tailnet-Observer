package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

const (
	winJournal    = "trial.record"
	winHeartbeat  = "recovery.pulse"
	winLock       = "writer.lock"
	winWizardLock = "wizard.lock"
	maxWinState   = 8 << 20
	maxProtected  = maxWinState + 16384
)

var (
	errPrivate   = errors.New("Windows recovery storage or its permissions could not be verified")
	errExclusive = errors.New("another local migration command holds the lock")
	errBackup    = errors.New("original store or its protected backups failed verification")
)

// The recovery service and an elevated administrator must both be able to
// recover. Machine DPAPI alone is insufficient: deny every other principal
// access to the directory and each file, even on a local machine.
type winAccess struct{ principal *windows.SID }

func adminAccess() (winAccess, error) {
	sid, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return winAccess{}, errPrivate
	}
	return winAccess{sid}, nil
}

func (a winAccess) attributes(dir bool) (*windows.SecurityAttributes, error) {
	if a.principal == nil {
		return nil, errPrivate
	}
	flags := ""
	if dir {
		flags = "OICI"
	}
	who := a.principal.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + who + "D:P(A;" + flags + ";FA;;;SY)(A;" + flags + ";FA;;;" + who + ")")
	if err != nil {
		return nil, errPrivate
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

func (a winAccess) allows(sd *windows.SECURITY_DESCRIPTOR, dir bool) bool {
	return a.checkAccess(sd, dir, false)
}

// An upstream state file may inherit its two ACEs from the already
// verified, protected Tailscale directory. Never relax vault permissions.
func (a winAccess) stateFile(h windows.Handle) bool {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	return err == nil && a.checkAccess(sd, false, true)
}

func (a winAccess) checkAccess(sd *windows.SECURITY_DESCRIPTOR, dir, stock bool) bool {
	if sd == nil || a.principal == nil {
		return false
	}
	owner, _, e1 := sd.Owner()
	acl, _, e2 := sd.DACL()
	control, _, e3 := sd.Control()
	// Match the dedicated provider. Inherited ACEs are only valid on
	// an unprotected file inheriting from the checked parent directory.
	protected := control&windows.SE_DACL_PROTECTED != 0
	if e1 != nil || e2 != nil || e3 != nil || owner == nil || !owner.Equals(a.principal) && !owner.IsWellKnown(windows.WinLocalSystemSid) ||
		acl == nil || !protected && (dir || !stock) {
		return false
	}
	if dir && stock && acl.AceCount == 4 {
		return splitStockDirectoryACL(acl, a.principal)
	}
	if acl.AceCount != 2 {
		return false
	}
	flags := byte(0)
	if dir {
		flags = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	} else if !protected {
		flags = windows.INHERITED_ACE
	}
	var system, principal bool
	for i := uint32(0); i < 2; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace == nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			ace.Header.AceFlags != flags || ace.Mask != 0x1f01ff {
			return false
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		system = system || sid.IsWellKnown(windows.WinLocalSystemSid)
		principal = principal || sid.Equals(a.principal)
	}
	return system && principal
}

// The stock client requests inheritable GENERIC_ALL for SYSTEM and
// Administrators. Windows can expand each grant into an effective ACE
// and an inherit-only ACE. Accept exactly one of each per principal.
func splitStockDirectoryACL(acl *windows.ACL, principal *windows.SID) bool {
	if acl == nil || acl.AceCount != 4 || principal == nil {
		return false
	}
	const children = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE | windows.INHERIT_ONLY_ACE
	var seen [2][2]bool
	for i := uint32(0); i < 4; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace == nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		who, grant := 0, 0
		if !sid.IsWellKnown(windows.WinLocalSystemSid) {
			if !sid.Equals(principal) {
				return false
			}
			who = 1
		}
		switch {
		case ace.Header.AceFlags == children && ace.Mask == windows.GENERIC_ALL:
			grant = 1
		case ace.Header.AceFlags == 0 && ace.Mask == 0x1f01ff:
			grant = 0
		default:
			return false
		}
		if seen[who][grant] {
			return false
		}
		seen[who][grant] = true
	}
	return true
}

func (a winAccess) valid(h windows.Handle, dir, stock bool) bool {
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_OFFLINE|windows.FILE_ATTRIBUTE_DEVICE|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || !dir && info.NumberOfLinks != 1 {
		return false
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	return err == nil && a.checkAccess(sd, dir, stock)
}

func (a winAccess) directory(ctx context.Context, path string, create bool) error {
	if create {
		ptr, err := windows.UTF16PtrFromString(path)
		if err != nil || ctx.Err() != nil {
			return errPrivate
		}
		sa, err := a.attributes(true)
		if err != nil {
			return err
		}
		if err = windows.CreateDirectory(ptr, sa); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return errPrivate
		}
	}
	return a.checkDirectory(ctx, path, false)
}

func (a winAccess) checkDirectory(ctx context.Context, path string, stock bool) error {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil || ctx.Err() != nil {
		return errPrivate
	}
	if windowsfull.TrialLocation(ctx, path, true) != "present" {
		return errPrivate
	}
	h, err := windows.CreateFile(ptr, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return errPrivate
	}
	ok := a.valid(h, true, stock)
	if windows.CloseHandle(h) != nil || !ok {
		return errPrivate
	}
	return nil
}

type winVault struct {
	dir    string
	access winAccess
}

func (d winVault) open(name string, access, share, disposition uint32) (*os.File, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || strings.ContainsAny(name, ":/\\") || name == "." {
		return nil, errPrivate
	}
	path := filepath.Join(d.dir, name)
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, errPrivate
	}
	sa, err := d.access.attributes(false)
	if err != nil {
		return nil, errPrivate
	}
	h, err := windows.CreateFile(ptr, access|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, share, sa, disposition, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, os.ErrNotExist
		}
		if (name == winLock || name == winWizardLock) && errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, errExclusive
		}
		return nil, errPrivate
	}
	if !d.access.valid(h, false, false) {
		return nil, errors.Join(errPrivate, windows.CloseHandle(h))
	}
	return os.NewFile(uintptr(h), path), nil
}

func (d winVault) lock(ctx context.Context) (*os.File, error) {
	if err := d.access.directory(ctx, d.dir, false); err != nil {
		return nil, err
	}
	return d.open(winLock, windows.GENERIC_WRITE, 0, windows.OPEN_ALWAYS)
}

// A live recovery sweep takes the same writer lock as the operator. Only
// status and identity verification may wait for a short collision. Retry
// acquisition alone, before reading any record or starting any action.
func (d winVault) commandLock(ctx context.Context, action string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := d.lock(ctx)
	if !errors.Is(err, errExclusive) || action != "status" && action != "verify" {
		return f, err
	}
	until := time.Now().Add(2 * time.Second)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !time.Now().Before(until) {
			return nil, errExclusive
		}
		// Revalidate the directory and the opened file on each attempt.
		if f, err := d.lock(ctx); !errors.Is(err, errExclusive) {
			return f, err
		}
	}
}

func (d winVault) read(name string, limit int) ([]byte, error) {
	f, err := d.open(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, windows.OPEN_EXISTING)
	if err != nil {
		return nil, err
	}
	return readWinBounded(f, limit)
}

func readWinBounded(f *os.File, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if f.Close() != nil || err != nil || len(data) == 0 || len(data) > limit {
		clear(data)
		return nil, errPrivate
	}
	return data, nil
}

func (d winVault) write(name string, data []byte, replace bool) (err error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." || strings.ContainsAny(name, ":/\\") || len(data) == 0 || len(data) > maxProtected {
		return errPrivate
	}
	if replace && name != winJournal && name != winHeartbeat {
		return errPrivate
	}
	var nonce [16]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return errPrivate
	}
	f, e := d.open("write-"+hex.EncodeToString(nonce[:]), windows.GENERIC_WRITE, 0, windows.CREATE_NEW)
	if e != nil {
		return errPrivate
	}
	pending := f.Name()
	defer func() {
		if pending != "" {
			if e := os.Remove(pending); e != nil {
				err = errPrivate
			}
		}
	}()
	n, e := f.Write(data)
	if errors.Join(e, f.Sync(), f.Close()) != nil || n != len(data) {
		return errPrivate
	}
	src, e1 := windows.UTF16PtrFromString(pending)
	dst, e2 := windows.UTF16PtrFromString(filepath.Join(d.dir, name))
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if replace {
		current, e := d.open(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, windows.OPEN_EXISTING)
		if e == nil {
			if current.Close() != nil {
				return errPrivate
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return errPrivate
		}
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	if e1 != nil || e2 != nil || windows.MoveFileEx(src, dst, flags) != nil {
		return errPrivate
	}
	pending = ""
	check, e := d.read(name, len(data))
	defer clear(check)
	if e != nil || !bytes.Equal(data, check) {
		return errPrivate
	}
	return nil
}

func protectWin(data []byte, role string, seal bool) ([]byte, error) {
	if len(data) == 0 || len(data) > maxProtected || role == "" {
		return nil, errPrivate
	}
	salt := []byte("Tailnet Observer Windows trial v1/" + role)
	entropy := windows.DataBlob{Size: uint32(len(salt)), Data: &salt[0]}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN|windows.CRYPTPROTECT_LOCAL_MACHINE, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil || out.Data == nil {
		return nil, errPrivate
	}
	b := unsafe.Slice(out.Data, out.Size)
	result := bytes.Clone(b)
	clear(b)
	if _, err := windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data)))); err != nil || len(result) == 0 || len(result) > maxProtected {
		clear(result)
		return nil, errPrivate
	}
	return result, nil
}

func (d winVault) sealed(name string, plain []byte, replace bool) error {
	data, err := protectWin(plain, name, true)
	if err != nil {
		return err
	}
	defer clear(data)
	if err := d.write(name, data, replace); err != nil {
		return err
	}
	check, err := d.unseal(name, len(plain))
	defer clear(check)
	if err != nil || !bytes.Equal(plain, check) {
		return errPrivate
	}
	return nil
}

func (d winVault) unseal(name string, limit int) ([]byte, error) {
	data, err := d.read(name, limit+16384)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	b, err := protectWin(data, name, false)
	if err != nil || len(b) > limit {
		clear(b)
		return nil, errPrivate
	}
	return b, nil
}

// Bind the trial payload independently of the original installation proof.
// Recovery must still work if the candidate directory is later lost.
type winRecord struct {
	Trial transaction
	Kit   string
}

func (r winRecord) valid() bool {
	return r.Trial.valid() && digest.MatchString(r.Kit)
}

func (d winVault) load() (winRecord, error) {
	b, err := d.unseal(winJournal, 8192)
	if errors.Is(err, os.ErrNotExist) {
		return winRecord{}, nil
	}
	if err != nil {
		return winRecord{}, errInvalid
	}
	defer clear(b)
	var r winRecord
	if json.Unmarshal(b, &r) != nil || !r.valid() {
		return winRecord{}, errInvalid
	}
	raw, err := json.Marshal(r)
	if err != nil || !bytes.Equal(b, raw) {
		return winRecord{}, errInvalid
	}
	return r, nil
}

func (d winVault) save(r winRecord) error {
	if !r.valid() {
		return errInvalid
	}
	b, err := json.Marshal(r)
	if err != nil || len(b) > 8192 {
		return errInvalid
	}
	return d.sealed(winJournal, b, true)
}

func winBackupName(id string, stopped bool) string {
	if !runID.MatchString(id) {
		return ""
	}
	if stopped {
		return id + "-stopped.bin"
	}
	return id + "-before.bin"
}
