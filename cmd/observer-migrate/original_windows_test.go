package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func fixtureOriginal() windowsfull.OriginalEvidence {
	return windowsfull.OriginalEvidence{Workstation: true, Service: "running", Startup: "automatic", Layout: "standard", RunningImage: "path_matched", FileVersion: "1.106.4", Signature: "verified_cached", StateFile: "present", Destination: "missing"}
}

func TestWindowsOriginalCannotAuthorizeMigration(t *testing.T) {
	good := fixtureOriginal()
	r := assessOriginal(good)
	if r.Ready || r.StateFormat != "not_read" || r.VersionCheck != "within_pinned_range" || !slices.Equal(r.Blockers, []string{"state_format_unverified", "release_and_recovery_unverified", "windows_switch_unavailable"}) {
		t.Fatal("metadata authorized a switch")
	}
	for _, tc := range []struct {
		condition string
		edit      func(*windowsfull.OriginalEvidence)
	}{
		{"supported_windows_x64_required", func(e *windowsfull.OriginalEvidence) { e.Workstation = false }},
		{"supported_windows_x64_required", func(e *windowsfull.OriginalEvidence) { e.ServerX64 = true }},
		{"running_service_unverified", func(e *windowsfull.OriginalEvidence) { e.Service = "stopped" }},
		{"service_layout_unverified", func(e *windowsfull.OriginalEvidence) { e.Layout = "other" }},
		{"startup_policy_unverified", func(e *windowsfull.OriginalEvidence) { e.Startup = "delayed" }},
		{"process_unverified", func(e *windowsfull.OriginalEvidence) { e.RunningImage = "unknown" }},
		{"process_unverified", func(e *windowsfull.OriginalEvidence) { e.RunningImage = "access_denied" }},
		{"original_store_unverified", func(e *windowsfull.OriginalEvidence) { e.StateFile = "access_denied" }},
		{"unsupported_or_unknown_version", func(e *windowsfull.OriginalEvidence) { e.FileVersion = "1.106.7" }},
		{"unsupported_or_unknown_version", func(e *windowsfull.OriginalEvidence) { e.FileVersion = "1.105.3" }},
		{"unsupported_or_unknown_version", func(e *windowsfull.OriginalEvidence) { e.FileVersion = "" }},
		{"file_signature_unverified", func(e *windowsfull.OriginalEvidence) { e.Signature = "revocation_unknown" }},
		{"original_store_unverified", func(e *windowsfull.OriginalEvidence) { e.StateFile = "empty" }},
		{"destination_not_clear", func(e *windowsfull.OriginalEvidence) { e.Destination = "unknown" }},
		{"destination_not_clear", func(e *windowsfull.OriginalEvidence) { e.Destination = "present" }},
	} {
		e := good
		tc.edit(&e)
		r := assessOriginal(e)
		if !redactedEvidence(e) || r.Ready || len(r.Blockers) != 4 || r.Blockers[0] != tc.condition {
			t.Fatalf("ambiguous %s", tc.condition)
		}
	}
}

func TestWindowsServerInventoryDoesNotAuthorizeTrial(t *testing.T) {
	var out bytes.Buffer
	err := inventory(t.Context(), command{action: "check-original"}, &out, func(context.Context) (windowsfull.OriginalEvidence, error) {
		e := fixtureOriginal()
		e.Workstation, e.ServerX64 = false, true
		return e, nil
	})
	var r windowsInventory
	if err != errReadOnly || json.Unmarshal(out.Bytes(), &r) != nil || !r.ServerX64 || r.Workstation ||
		r.Ready || r.StateFormat != "not_read" || r.VersionCheck != "within_pinned_range" ||
		!slices.Equal(r.Blockers, []string{"state_format_unverified", "release_and_recovery_unverified", "windows_switch_unavailable"}) {
		t.Fatal("expected a supported Server and an independent, blocked migration")
	}
}

type inventoryFailWriter struct{}

func (inventoryFailWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestWindowsOriginalReadOnlyCommand(t *testing.T) {
	var out bytes.Buffer
	calls := 0
	read := func(ctx context.Context) (windowsfull.OriginalEvidence, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("unbounded inspection")
		}
		return fixtureOriginal(), nil
	}
	for _, line := range []string{"plan", "status", "watch", "begin --recovery-console --baseline-verified --relogin", "verify " + demoRun + " " + demoNode, "confirm " + demoRun + " --business-verified", "rollback " + demoRun + " --recovery-console", "check-original extra", "check-original --apply", ""} {
		args := strings.Fields(line)
		if _, ok := platformCommand("windows", args); ok {
			t.Fatal("accepted invalid Windows command")
		}
		if len(args) > 0 && args[0] != "check-original" {
			if _, ok := platformCommand("linux", args); !ok {
				t.Fatal("Linux command regression")
			}
		}
		cmd, _ := parse(args)
		if cmd.action == "check-original" {
			cmd.id = "unexpected"
		}
		if inventory(t.Context(), cmd, &out, read) != errInspection || out.Len() != 0 || calls != 0 {
			t.Fatal("inventory attempted for mutation")
		}
	}
	cmd, ok := platformCommand("windows", []string{"check-original"})
	if !ok || inventory(t.Context(), cmd, &out, read) != errReadOnly || calls != 1 {
		t.Fatal("read-only command")
	}
	var result windowsInventory
	if json.Unmarshal(out.Bytes(), &result) != nil || result.Ready || result.VersionCheck != "within_pinned_range" || result.Service != "running" || len(result.Blockers) != 3 {
		t.Fatal("report shape")
	}
	out.Reset()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if runLocal(ctx, cmd, &out) != errInspection || out.Len() != 0 {
		t.Fatal("canceled command produced output")
	}
	if inventory(t.Context(), cmd, inventoryFailWriter{}, read) != errInspection {
		t.Fatal("ignored output error")
	}
	for _, mode := range []string{"error", "cancel", "path", "detail", "version"} {
		ctx, stop := context.WithCancel(t.Context())
		bad := func(context.Context) (windowsfull.OriginalEvidence, error) {
			facts := fixtureOriginal()
			switch mode {
			case "error":
				return facts, errors.New("private")
			case "cancel":
				stop()
			case "path":
				facts.Destination = "private"
			case "detail":
				facts.Service = "private"
			case "version":
				facts.FileVersion += "private"
			}
			return facts, nil
		}
		err := inventory(ctx, cmd, &out, bad)
		stop()
		if err != errInspection || out.Len() != 0 || strings.Contains(err.Error(), "private") {
			t.Fatal("private diagnostic")
		}
	}
}
