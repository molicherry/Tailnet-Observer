package windowsfull

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// A parsed security descriptor alone cannot show whether the pinned
// directory handle grants the access that ProtectedFull actually uses.
func TestPinnedFullSecurityHandles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Full")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	names := OwnershipFiles()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var lock TrialLock
	defer func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := lock.pinFull(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	checkFullSecurityHandles(t, &lock, dir)
	moved := dir + ".moved"
	if err := os.Rename(dir, moved); err == nil {
		t.Fatal("directory moved while pinned")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, moved); err != nil {
		t.Fatalf("directory still blocked after closing pins: %v", err)
	}
}

func checkFullSecurityHandles(t *testing.T, lock *TrialLock, dir string) {
	t.Helper()
	if len(lock.files) != 1+len(OwnershipFiles()) || lock.files[0].Name() != dir {
		t.Fatal("missing pinned Full directory or file")
	}
	for i, file := range lock.files {
		sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatalf("Full handle %d: %v", i, err)
		}
		if owner, _, err := sd.Owner(); err != nil || owner == nil {
			t.Fatalf("Full handle %d: missing owner", i)
		}
		if acl, _, err := sd.DACL(); err != nil || acl == nil {
			t.Fatalf("Full handle %d: missing DACL", i)
		}
	}
}

func TestProtectedProgram(t *testing.T) {
	const trusted = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	for _, tc := range []struct {
		s  string
		ok bool
	}{
		{trusted, true}, {trusted + "(A;OICI;0x1200a9;;;BU)", true},
		{trusted + "(A;OICI;GA;;;BU)", false}, {trusted + "(A;;WD;;;WD)", false},
		{trusted + "(A;OICI;0x1200ef;;;BU)", false}, {"O:BUD:P(A;;FA;;;SY)(A;;FA;;;BA)", false},
		{"O:SYD:P(A;;FA;;;SY)", false}, {trusted + "(A;;0x10000;;;BU)", false},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.s)
		if err != nil {
			t.Fatal(tc.s, err)
		}
		if protectedProgram(sd) != tc.ok {
			t.Errorf("unexpected program access %s", tc.s)
		}
	}
	if protectedProgram(nil) || new(TrialLock).ProtectedFull() {
		t.Fatal("empty lock")
	}
}
