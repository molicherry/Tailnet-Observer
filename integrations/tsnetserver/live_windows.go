package main

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openApproval(link string) error {
	if !approvalURL.MatchString(link) {
		return errors.New("unexpected Tailscale authorization destination")
	}
	u, err := windows.UTF16PtrFromString(link)
	if err != nil || windows.ShellExecute(0, nil, u, nil, nil, windows.SW_SHOWNORMAL) != nil {
		return errors.New("cannot open the Tailscale approval page in the local browser")
	}
	return nil
}

// Apply a protected, inheritable DACL at creation. A generic temporary
// directory on Windows need not be private to the interactive account.
func liveDir() (string, error) {
	failure := errors.New("cannot create a private local check directory")
	parent, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil || !localRoot(parent) {
		return "", failure
	}
	return makeUserDirectory(filepath.Join(parent, "observer-session-"+rand.Text()))
}

func makeUserDirectory(path string) (string, error) {
	failure := errors.New("cannot create a private local directory")
	parent := filepath.Dir(path)
	volume, err := windows.UTF16PtrFromString(filepath.VolumeName(parent) + "\\")
	if err != nil || windows.GetDriveType(volume) != windows.DRIVE_FIXED {
		return "", failure
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", failure
	}
	sid := user.User.Sid
	sd, err := windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P(A;OICI;FA;;;" + sid.String() + ")")
	if err != nil {
		return "", failure
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil || windows.CreateDirectory(ptr, &sa) != nil {
		return "", failure
	}
	if !sessionPrivate(path, sid) {
		if os.Remove(path) != nil {
			return "", errors.New("cannot clean up rejected check directory")
		}
		return "", failure
	}
	return path, nil
}

func sessionPrivate(path string, sid *windows.SID) bool {
	info, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := info.Owner()
	if err != nil || owner == nil || !owner.Equals(sid) {
		return false
	}
	flags, _, err := info.Control()
	if err != nil || flags&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	acl, _, err := info.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		return false
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	return windows.GetAce(acl, 0, &ace) == nil && ace != nil &&
		ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE &&
		ace.Header.AceFlags == windows.CONTAINER_INHERIT_ACE|windows.OBJECT_INHERIT_ACE &&
		(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid)
}
