package windowsfull

import (
	"context"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TrialAccess applies the same descriptor rules in the privileged launcher
// and in recovery. Stock inheritance is never valid for the recovery vault.
func TrialAccess(admin *windows.SID, sd *windows.SECURITY_DESCRIPTOR, dir, stock bool) bool {
	if sd == nil || admin == nil {
		return false
	}
	owner, _, e1 := sd.Owner()
	acl, _, e2 := sd.DACL()
	control, _, e3 := sd.Control()
	// Match the dedicated provider. Inherited ACEs are only valid on
	// an unprotected file inheriting from the checked parent directory.
	protected := control&windows.SE_DACL_PROTECTED != 0
	if e1 != nil || e2 != nil || e3 != nil || owner == nil || !owner.Equals(admin) && !owner.IsWellKnown(windows.WinLocalSystemSid) ||
		acl == nil || !protected && (dir || !stock) {
		return false
	}
	if dir && stock && acl.AceCount == 4 {
		return splitStockDirectoryACL(acl, admin)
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
		principal = principal || sid.Equals(admin)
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

// TrialHandle verifies an already opened file or directory without following
// aliases. A protected state file must have exactly one link.
func TrialHandle(admin *windows.SID, h windows.Handle, dir, stock bool) bool {
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_OFFLINE|windows.FILE_ATTRIBUTE_DEVICE|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || !dir && info.NumberOfLinks != 1 {
		return false
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	return err == nil && TrialAccess(admin, sd, dir, stock)
}

// TrialDirectory checks the existing directory and never creates it.
func TrialDirectory(ctx context.Context, admin *windows.SID, path string, stock bool) bool {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil || ctx.Err() != nil {
		return false
	}
	if TrialLocation(ctx, path, true) != "present" {
		return false
	}
	h, err := windows.CreateFile(ptr, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return false
	}
	ok := TrialHandle(admin, h, true, stock)
	if windows.CloseHandle(h) != nil || !ok {
		return false
	}
	return true
}
