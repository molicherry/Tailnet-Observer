package main

import (
	"strings"
	"testing"
	"time"
)

func TestOnlyInstalledUnit(t *testing.T) {
	raw := "ActiveState=active\nMainPID=810\nLoadState=loaded\nNeedDaemonReload=no\nDropInPaths=\nFragmentPath=/etc/systemd/system/" + core
	if got, e := parseUnit(core, raw); e != nil || got.pid != 810 {
		t.Fatal(got, e)
	}
	for _, bad := range []string{strings.Replace(raw, "active", "inactive", 1), strings.Replace(raw, "810", "0", 1), raw + "\nMainPID=44", strings.Replace(raw, "DropInPaths=", "DropInPaths=/tmp/override", 1), strings.Replace(raw, "Reload=no", "Reload=yes", 1), strings.Replace(raw, "/etc", "/run", 1)} {
		if _, err := parseUnit(core, bad); err == nil {
			t.Error("unsafe unit")
		}
	}
	st, p := fixture()
	args, err := enrollment(st, exampleIP, time.Now())
	if err != nil || len(args) != 9 || args[0] != "-u" || args[1] != "observer-full" || args[7] != string(p.ID) || args[8] != "test-domain" {
		t.Fatal("unbound request", err)
	}
	st.CurrentTailnet = nil
	if _, err := enrollment(st, exampleIP, time.Now()); err == nil {
		t.Fatal("missing proof")
	}
}
