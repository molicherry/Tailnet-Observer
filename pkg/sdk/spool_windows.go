//go:build windows

package sdk

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	spoolAdvapi = syscall.NewLazyDLL("advapi32.dll")
	parseSD     = spoolAdvapi.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	getFileSD   = spoolAdvapi.NewProc("GetSecurityInfo")
)

func spoolUser() (*syscall.SID, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return nil, fmt.Errorf("open process token: %w", err)
	}
	user, err := token.GetTokenUser()
	if err := errors.Join(err, token.Close()); err != nil {
		return nil, fmt.Errorf("read process user: %w", err)
	}
	return user.User.Sid, nil
}

// Set the protected, single-user DACL at creation, before any handle can
// acquire inherited access. CREATE_NEW never opens an existing file.
func createSpoolTemp(dir string) (*os.File, error) {
	user, err := spoolUser()
	if err != nil {
		return nil, err
	}
	sid, err := user.String()
	if err != nil {
		return nil, fmt.Errorf("encode spool user: %w", err)
	}
	sddl, err := syscall.UTF16PtrFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	if err := parseSD.Find(); err != nil {
		return nil, err
	}
	var sa syscall.SecurityAttributes
	sa.Length = uint32(unsafe.Sizeof(sa))
	ok, _, callErr := parseSD.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&sa.SecurityDescriptor)), 0)
	if ok == 0 {
		return nil, fmt.Errorf("build spool security descriptor: %w", callErr)
	}
	defer syscall.LocalFree(syscall.Handle(sa.SecurityDescriptor))

	path := filepath.Join(dir, ".spool-"+rand.Text()+".tmp")
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, &sa, syscall.CREATE_NEW, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// A volume may ignore the requested ACL. Read it back on the same handle
// before writing any telemetry and fail closed if it was not applied.
func protectSpoolTemp(f *os.File) error {
	return checkSpoolPermissions(f)
}

func checkSpoolPermissions(f *os.File) error {
	const (
		seFileObject  = 1
		ownerAndDACL  = 0x01 | 0x04
		daclProtected = 0x1000
		fileAllAccess = 0x1f01ff
	)
	user, err := spoolUser()
	if err != nil {
		return err
	}
	if err := getFileSD.Find(); err != nil {
		return err
	}
	// SECURITY_DESCRIPTOR prefix and ACL followed by one ACCESS_ALLOWED_ACE.
	var sd *struct {
		revision, reserved byte
		control            uint16
	}
	var acl *struct {
		revision, reserved   byte
		size, count, padding uint16
		aceType, aceFlags    byte
		aceSize              uint16
		mask                 uint32
	}
	var owner *syscall.SID
	status, _, _ := getFileSD.Call(f.Fd(), seFileObject, ownerAndDACL, uintptr(unsafe.Pointer(&owner)), 0,
		uintptr(unsafe.Pointer(&acl)), 0, uintptr(unsafe.Pointer(&sd)))
	runtime.KeepAlive(f)
	if status != 0 {
		return fmt.Errorf("read spool security descriptor: %w", syscall.Errno(status))
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(sd)))
	const sidOffset = unsafe.Sizeof(*acl)
	const aceHeaderSize = int(sidOffset - unsafe.Offsetof(acl.aceType))
	sidLen := user.Len()
	if sd == nil || sd.control&daclProtected == 0 || owner == nil || acl == nil || acl.count != 1 ||
		int(acl.size) < int(sidOffset)+sidLen || acl.aceType != 0 || acl.aceFlags != 0 ||
		int(acl.aceSize) != aceHeaderSize+sidLen || acl.mask != fileAllAccess {
		return errors.New("expected a protected spool DACL with one explicit full-access entry")
	}
	expected := unsafe.Slice((*byte)(unsafe.Pointer(user)), sidLen)
	grantee := unsafe.Slice((*byte)(unsafe.Add(unsafe.Pointer(acl), sidOffset)), sidLen)
	fileOwner := unsafe.Slice((*byte)(unsafe.Pointer(owner)), owner.Len())
	if !bytes.Equal(expected, grantee) || !bytes.Equal(expected, fileOwner) {
		return errors.New("spool owner or DACL does not match the process user")
	}
	return nil
}
