package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

var errInspection = errors.New("cannot complete read-only Windows inventory, no changes made")

// Even complete metadata cannot authorize a service change. No migration
// action, state material, node ID, raw path or free-form diagnostic is emitted.
type windowsInventory struct {
	windowsfull.OriginalEvidence
	StateFormat  string   `json:"state_format"`
	VersionCheck string   `json:"version_check"`
	Ready        bool     `json:"ready"`
	Blockers     []string `json:"blockers"`
}

var versionResource = regexp.MustCompile(`^[1-9][0-9]{0,4}\.(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})$`)

func redactedEvidence(e windowsfull.OriginalEvidence) bool {
	oneOf := func(value string, allowed ...string) bool { return slices.Contains(allowed, value) }
	return oneOf(e.Service, "running", "missing", "stopped", "paused", "changing", "changed", "unknown") &&
		oneOf(e.Startup, "automatic", "delayed", "manual", "disabled", "unknown") &&
		oneOf(e.Layout, "standard", "other", "unknown") &&
		oneOf(e.RunningImage, "path_matched", "access_denied", "unknown") &&
		(e.FileVersion == "" || versionResource.MatchString(e.FileVersion)) &&
		oneOf(e.Signature, "not_checked", "verified_cached", "untrusted", "revocation_unknown", "verification_error") &&
		oneOf(e.StateFile, "access_denied", "missing", "empty", "conflict", "present", "unknown") &&
		oneOf(e.Destination, "access_denied", "missing", "conflict", "present", "unknown")
}

func assessOriginal(e windowsfull.OriginalEvidence) windowsInventory {
	r := windowsInventory{OriginalEvidence: e, StateFormat: "not_read", VersionCheck: "unknown"}
	require := func(ok bool, reason string) {
		if !ok {
			r.Blockers = append(r.Blockers, reason)
		}
	}
	require(e.Workstation != e.ServerX64, "supported_windows_x64_required")
	require(e.Service == "running", "running_service_unverified")
	require(e.Layout == "standard", "service_layout_unverified")
	require(e.Startup == "automatic" || e.Startup == "manual", "startup_policy_unverified")
	require(e.RunningImage == "path_matched", "process_unverified")
	if e.FileVersion != "" {
		if nativeVersion(e.FileVersion) {
			r.VersionCheck = "within_pinned_range"
		} else {
			r.VersionCheck = "outside_pinned_range"
		}
	}
	require(r.VersionCheck == "within_pinned_range", "unsupported_or_unknown_version")
	require(e.Signature == "verified_cached", "file_signature_unverified")
	require(e.StateFile == "present", "original_store_unverified")
	require(e.Destination == "missing", "destination_not_clear")
	// These are independent requirements even if every outer check succeeded.
	r.Blockers = append(r.Blockers, "state_format_unverified", "release_and_recovery_unverified", "windows_switch_unavailable")
	return r
}

type originalReader func(context.Context) (windowsfull.OriginalEvidence, error)

func inventory(ctx context.Context, cmd command, w io.Writer, read originalReader) error {
	if cmd != (command{action: "check-original"}) || ctx.Err() != nil {
		return errInspection
	}
	check, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	facts, err := read(check)
	if err != nil || check.Err() != nil || !redactedEvidence(facts) {
		return errInspection
	}
	report := assessOriginal(facts)
	if json.NewEncoder(w).Encode(report) != nil {
		return errInspection
	}
	return errReadOnly
}

func runLocal(ctx context.Context, cmd command, w io.Writer) error {
	return inventory(ctx, cmd, w, windowsfull.InspectOriginal)
}
