package windowsfull

import (
	"golang.org/x/sys/windows"
	"unsafe"
)

// ProtectedFull checks a standalone, already signed Full inventory while its
// handles are pinned. Desktop users may read and execute but never write,
// rename or take ownership of an image between verification and activation.
func (l *TrialLock) ProtectedFull() bool {
	return l.protectedFiles(len(OwnershipFiles()), false)
}
func (l *TrialLock) protectedFiles(count int, msi bool) bool {
	if l == nil || l.full == "" || len(l.files) != count+1 {
		return false
	}
	for _, f := range l.files {
		sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err != nil || !programAccess(sd, msi) {
			return false
		}
	}
	return true
}

func protectedProgram(sd *windows.SECURITY_DESCRIPTOR) bool {
	return programAccess(sd, false)
}
func programAccess(sd *windows.SECURITY_DESCRIPTOR, msi bool) bool {
	if sd == nil {
		return false
	}
	owner, _, err := sd.Owner()
	privileged := func(s *windows.SID) bool {
		return s != nil && (s.IsWellKnown(windows.WinBuiltinAdministratorsSid) || s.IsWellKnown(windows.WinLocalSystemSid) || msi && s.String() == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464")
	}
	if err != nil || !privileged(owner) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return false
	}
	var admin, system bool
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var a *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &a) != nil || a == nil || a.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		s := (*windows.SID)(unsafe.Pointer(&a.SidStart))
		if msi && a.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 && s.IsWellKnown(windows.WinCreatorOwnerSid) {
			// Inherited Program Files ACL. The effective owner on every file is
			// checked separately. No unprivileged principal may create children.
			continue
		}
		if !privileged(s) {
			const rx = 0x1200a9 | windows.GENERIC_READ | windows.GENERIC_EXECUTE
			if a.Mask&^rx != 0 {
				return false
			}
		} else if a.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 && a.Mask&0x1f01ff == 0x1f01ff {
			admin = admin || s.IsWellKnown(windows.WinBuiltinAdministratorsSid)
			system = system || s.IsWellKnown(windows.WinLocalSystemSid)
		}
	}
	return admin && system
}
