//go:build windows && amd64 && observer_migration

package main

import "testing"

func TestManagedArgs(t *testing.T) {
	id := "1234567890abcdef1234567890abcdef"
	for _, args := range [][]string{
		{"managed-start", id, "--recovery-console"}, {"managed-confirm", id, "--business-verified"}, {"managed-rollback", id, "--recovery-console"}, {"managed-recover", "--recovery-console"}, {"managed-check"}, {"managed-current"},
	} {
		if cmd, ok := trialCommand(args); !ok || cmd.action != args[0] {
			t.Fatal("rejected", args[0])
		}
		if _, ok := trialCommand(append(args, "extra")); ok {
			t.Fatal("accepted extra argument", args[0])
		}
	}
	for _, args := range [][]string{
		{"managed-start"}, {"managed-confirm", "--business-verified"}, {"managed-start", "../other", "--recovery-console"}, {"managed-recover", "--business-verified"}, {"managed-rollback", id, "--business-verified"}, {"managed-confirm", id, "--recovery-console"}, {"managed-confirm", id},
	} {
		if _, ok := trialCommand(args); ok {
			t.Fatal("accepted malformed request", args[0])
		}
	}
}
