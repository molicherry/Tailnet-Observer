package main

import (
	"strings"
	"testing"
)

func TestSameDeviceLinuxEntryAndLimits(t *testing.T) {
	for mode, valid := range map[string]bool{
		"1.106.4": true, "1.106.4-t495fc46e0-g012345678": true,
		"1.106.2": false, "1.106.4-1": false, "1.106.4-t495fc45": false,
		"1.106.5": false, "1.106.6": false, "1.106.4-t495fc46zz": false,
		"1.106.4-t495fc46e0376ace00c2c941cafd9d43a7be01e73": true,
	} {
		if sameLinuxRelease(mode) != valid {
			t.Errorf("bad release decision for %q", mode)
		}
	}
	l := newLab()
	b := l.base
	b.Version = "1.106.4"
	if b.canPreserveLinux() {
		t.Fatal("incomplete identity accepted")
	}
	b.Identity.Device = hash([]byte("device"))
	b.Identity.Addresses = hash([]byte("addresses"))
	b.Daemon = hash([]byte("daemon"))
	if !b.canPreserveLinux() {
		t.Fatal("consistent baseline rejected")
	}
	for _, line := range []string{"check-original --preserve", "plan --preserve", "begin --recovery-console --baseline-verified --preserve", "verify " + demoRun + " --same-node", "guard-start"} {
		args := strings.Fields(line)
		got, ok := platformCommand("linux", args)
		if !ok || got.sameNode != (args[0] == "verify") || got.preserve != strings.HasSuffix(line, "--preserve") {
			t.Error(line)
		}
		if _, ok = platformCommand("windows", args); ok {
			t.Errorf("cross platform entry %q", line)
		}
	}
	for _, line := range []string{"begin --preserve", "begin --recovery-console --baseline-verified --preserve --relogin", "begin --recovery-console --preserve", "plan --preserve --yes", "guard-start --path /tmp", "verify --same-node"} {
		if _, ok := platformCommand("linux", strings.Fields(line)); ok {
			t.Error(line)
		}
	}
	l.must(t, "begin")
	tx := l.disk
	if err := execute(t.Context(), l, &tx, command{action: "verify", sameNode: true, id: tx.ID}); err != errState || tx != l.disk || tx.Phase != waiting {
		t.Fatal("relogin trial bypassed explicit node verification")
	}
}
