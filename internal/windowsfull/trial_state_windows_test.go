package windowsfull

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func TestPreservedStateGuide(t *testing.T) {
	const ordinary = `{"_machinekey":"opaque","_profiles":"opaque","profile-0001":"opaque","server-mode-start-key":"opaque"}`
	const sealed = `{"key":{"Private":"opaque","Public":"opaque"},"nonce":"opaque","data":"opaque"}`
	for _, tc := range []struct {
		name, sample string
		policy       bool
		want         error
		calls        int
	}{
		{"good", ordinary, false, nil, 1},
		{"tpm", sealed, true, nil, 1},
		{"no force daemon", strings.Replace(ordinary, `,"server-mode-start-key":"opaque"`, "", 1), false, ErrStateStartup, 0},
		{"empty force daemon", strings.Replace(ordinary, `"server-mode-start-key":"opaque"`, `"server-mode-start-key":""`, 1), false, ErrStateStartup, 0},
		{"no profile", strings.Replace(ordinary, "profile-0001", "no-profile", 1), false, ErrStateProfile, 0},
		{"missing index", strings.Replace(ordinary, "_profiles", "_missing", 1), true, ErrStateProfile, 0},
		{"bad", `{"_machinekey":false}`, false, ErrStateFormat, 0},
		{"duplicate", strings.Replace(ordinary, `"profile-0001"`, `"profile-0001":"opaque","profile-0001"`, 1), false, ErrStateFormat, 0},
		{"oversize", strings.Repeat("x", MaxTrialState+1), false, ErrStateFormat, 0},
		{"extra tpm property", strings.Replace(sealed, `"nonce"`, `"extra":"opaque","nonce"`, 1), true, ErrStateFormat, 0},
		{"unexpected tpm", sealed, false, ErrStateMismatch, 1},
		{"unexpected file", ordinary, true, ErrStateMismatch, 1},
		{"policy unavailable", ordinary, false, ErrStatePolicy, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			policy := func(context.Context) (bool, error) {
				calls++
				if tc.want == ErrStatePolicy {
					return false, errors.New("private-marker")
				}
				return tc.policy, nil
			}
			err := inspectPreservedState(t.Context(), []byte(tc.sample), policy)
			if !errors.Is(err, tc.want) || calls != tc.calls {
				t.Fatal("bad classification", err, calls)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if !errors.Is(inspectPreservedState(ctx, []byte(tc.sample), policy), context.Canceled) || calls != tc.calls {
				t.Fatal("ignored cancellation")
			}
			if tc.want != nil && tc.calls == 0 && StateEnvelope([]byte(tc.sample), true) != "" {
				t.Fatal("rejected format accepted")
			}
		})
	}
	seen := map[string]bool{}
	for _, cause := range []error{ErrStateDirectory, ErrStateAccess, ErrStatePermissions, ErrStateFormat, ErrStateProfile, ErrStateStartup, ErrStatePolicy, ErrStateMismatch, ErrUnattendedOff, ErrUnattendedQuery, errors.New("unknown")} {
		s := StateGuidance(errors.Join(cause, errors.New("private-marker")))
		if s == "" || strings.Contains(s, "private-marker") || seen[s] {
			t.Fatal("unexpected message", cause)
		}
		seen[s] = true
	}
}

func TestSignedOriginalsRecord(t *testing.T) {
	previous := []byte("build\n" + release.WindowsWizard + "\n")
	current := append(append([]byte{}, previous...), []byte(release.WindowsOriginalRecord()+"\n")...)
	measured := string(current) + release.WindowsRevisionRecord + "\n" + release.WindowsPreparedRecord + "\n"
	for gen, header := range []string{string(previous), string(current), measured} {
		for want := previousWizard; want <= revisionWizard; want++ {
			if wizardRecord([]byte(header), want) != (wizardGeneration(gen) == want) {
				t.Fatal("recovery generation interchange", gen, want)
			}
		}
	}
	for _, bad := range []string{
		measured + release.WindowsRevisionRecord + "\n",
		measured + release.WindowsPreparedRecord + "\n",
		strings.Replace(measured, release.WindowsPreparedRecord, "", 1),
		strings.Replace(measured, release.WindowsStock1066Service, "x", 1),
		strings.Replace(measured, release.WindowsStock1066Stamp, "1.106.6-2", 1),
		string(previous) + release.WindowsRevisionRecord + "\n",
	} {
		for want := previousWizard; want <= revisionWizard; want++ {
			if wizardRecord([]byte(bad), want) {
				t.Fatal("ambiguous stock capability")
			}
		}
	}
	if !matchesOriginalRecord(previous, true) || matchesOriginalRecord(previous, false) || !matchesOriginalRecord(current, false) || matchesOriginalRecord(current, true) {
		t.Fatal("previous and current compatibility scopes interchanged")
	}
	for _, r := range []string{strings.Replace(string(current), "1.104.0", "1.104.3", 1), string(current) + release.WindowsOriginalRecord() + "\n", strings.Replace(string(current), "1.106.6,", "x,", 1) + "\nSame-device originals: unknown\n"} {
		if matchesOriginalRecord([]byte(r), false) || matchesOriginalRecord([]byte(r), true) {
			t.Fatal("ambiguous or unknown compatibility list accepted")
		}
	}
}
