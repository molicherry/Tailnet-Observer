package windowsfull

import (
	"golang.org/x/sys/windows"
	"testing"
)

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
