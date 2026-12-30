package main

import (
	"strings"
	"testing"
)

func TestStrictLinuxUpdateCommands(t *testing.T) {
	const id = "a1234567890a1234567890a123456789"
	for _, line := range []string{
		"update check", "update status", "update prepare --recovery-console", "update begin " + id + " --recovery-console --baseline-verified",
		"update confirm " + id + " --business-verified", "update rollback " + id + " --recovery-console", "update watch " + id, "update-idle",
	} {
		args := strings.Fields(line)
		if _, ok := platformCommand("linux", args); !ok {
			t.Fatal("rejected", line)
		}
		if _, ok := platformCommand("windows", args); ok {
			t.Fatal("Windows accepted", line)
		}
		for _, invalid := range [][]string{args[:len(args)-1], append(args, "--force"), strings.Fields(strings.ReplaceAll(line, id, "./../active")), strings.Fields(strings.ReplaceAll(line, id, strings.ToUpper(id)))} {
			if strings.Join(invalid, " ") == line {
				continue
			}
			if _, ok := platformCommand("linux", invalid); ok {
				t.Fatal("accepted", invalid)
			}
		}
	}
}
func TestLinuxStrictFileStore(t *testing.T) {
	if !fileStore([]byte(`{"_machinekey":"test","a":"test"}`)) {
		t.Fatal("valid synthetic file")
	}
	for _, s := range []string{`{"_machinekey":"a","_machinekey":"b"}`, `{"_machinekey":"a","\u005fmachinekey":"b"}`, `{"_machinekey":"a","key":""}`, `{"_machinekey":"a"}null`, `["a"]`, `{"_machinekey":null}`, `{"_machinekey":"a","other":0}`} {
		if fileStore([]byte(s)) {
			t.Fatal("ambiguous state accepted")
		}
	}
}
