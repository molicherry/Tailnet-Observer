package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/lite"
)

func TestDoctorCommands(t *testing.T) {
	for _, tc := range []struct {
		args     []string
		state    string
		code     int
		contains string
	}{
		{[]string{"doctor"}, "ready", 0, "Visible peers 0"},
		{[]string{"status", "--json"}, "ready", 0, `"visible_peers":0`},
		{[]string{"doctor", "--json"}, "cli_missing", 1, `"visible_peers":null`},
		{[]string{"--help"}, "", 0, "usage"},
		{[]string{"status", "--bad"}, "", 2, "usage"},
		{nil, "", 2, "usage"},
	} {
		var out bytes.Buffer
		rc := run(t.Context(), tc.args, &out, func(context.Context) lite.LocalReport {
			if tc.state == "" {
				t.Fatal("invalid arguments attempted status read")
			}
			if tc.state != "ready" {
				return lite.LocalReport{State: tc.state}
			}
			n := 0
			return lite.LocalReport{State: tc.state, Visible: &n, Active: &n, Observed: &n, Expired: &n}
		})
		if rc != tc.code || !strings.Contains(out.String(), tc.contains) {
			t.Fatal(rc, out.String())
		}
	}
}
