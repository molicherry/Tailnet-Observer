//go:build windows && amd64

package winsetup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/migrationcheck"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestRecoveryEvidenceAndCounts(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name  string
		files []string
		want  recoveryEvidence
	}{
		{"empty", nil, preparedOnly},
		{"cancelled", []string{"wizard.lock", "writer.lock"}, preparedOnly},
		{"prior preflight", []string{"recovery.pulse", "wizard.lock", "writer.lock"}, preparedOnly},
		{"only backup", []string{id + "-before.bin"}, incomplete},
		{"only stopped", []string{id + "-stopped.bin"}, incomplete},
		{"only receipt", []string{id + ".handoff"}, incomplete},
		{"only closed", []string{id + ".closed"}, incomplete},
		{"unknown", []string{"unexpected"}, incomplete},
		{"pending write", []string{"write-" + id}, incomplete},
		{"case mismatch", []string{"TRIAL.RECORD"}, incomplete},
		{"journal", []string{"trial.record"}, journalPresent},
		{"transaction", []string{id + "-before.bin", "trial.record", id + "-stopped.bin", id + ".handoff"}, journalPresent},
		{"restored", []string{"trial.record", id + ".closed", id + "-before.bin", id + "-stopped.bin", "recovery.pulse"}, journalPresent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("dummy"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if got := recoveryFiles(t.Context(), dir); got != tc.want {
				t.Fatalf("got %d want %d", got, tc.want)
			}
			counts := countBackups(t.Context(), dir)
			if counts == "" || strings.Contains(counts, id) || strings.Contains(counts, "dummy") {
				t.Fatal("missing or unredacted counts")
			}
			if tc.name == "transaction" && counts != "备份文件　停服前 1 份，停服后 1 份\n交接文件　未关闭 1 份，已关闭 0 份" {
				t.Fatal(counts)
			}
			if tc.name == "restored" && !strings.Contains(counts, "未关闭 0 份，已关闭 1 份") {
				t.Fatal(counts)
			}
		})
	}
	dir := t.TempDir()
	for _, name := range []string{"trial.record", "writer.lock"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if recoveryFiles(t.Context(), dir) != incomplete || recoveryFiles(t.Context(), filepath.Join(dir, "absent")) != undetermined {
		t.Fatal("unreadable or invalid inventory accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if recoveryFiles(ctx, dir) != undetermined || countBackups(ctx, dir) != "" {
		t.Fatal("cancelled inventory")
	}
}

func TestPreparedSelectionDoesNotImplyApproval(t *testing.T) {
	i := observed(preserve)
	i.recovery, i.private, i.stock.Destination = "present", "present", "present"
	i.evidence = preparedOnly
	for _, noGuard := range []bool{true, false} {
		i.noGuard = noGuard
		r := report(i, nil)
		if r.Action != preserve || !r.Prepared || !strings.Contains(r.Message(), "不会重复部署") {
			t.Fatal(r)
		}
		for _, preview := range []bool{true, false} {
			s := newSetupSteps(r, preview, "")
			if s.canCheck() == preview {
				t.Fatal("unexpected diagnostics on welcome page")
			}
			nextPage(t, &s, methodStep)
			if s.canCheck() == preview || !s.choose(preserve) {
				t.Fatal("wrong prepared methods")
			}
			for _, other := range []route{clean, resume} {
				if s.choose(other) || s.chosen != "" || s.viewing != other || s.text().footer == s.finding {
					t.Fatal("ineligible selection retained permission")
				}
				nextPage(t, &s, methodStep)
				if !s.choose(preserve) {
					t.Fatal("retry unavailable")
				}
			}
			nextPage(t, &s, reviewStep)
			if s.canCheck() == preview || !strings.Contains(s.text().body, "不会覆盖") || !strings.Contains(s.text().body, "15 分钟") {
				t.Fatal("unsafe resume or missing warning")
			}
		}
	}
	for _, change := range []func(*inspection){
		func(i *inspection) { i.stock.FileVersion = "1.104.3" },
		func(i *inspection) { i.stock.Destination = "missing" },
		func(i *inspection) { i.profile = "present" },
		func(i *inspection) { i.stock.Service = "missing" },
		func(i *inspection) { i.stock.Signature = "invalid" },
		func(i *inspection) { i.stock.StateFile = "unknown" },
	} {
		after := i
		change(&after)
		if after.choice() != blocked || report(after, nil).Prepared {
			t.Fatal("incomplete candidate treated as a prepared pair")
		}
	}
}

type prefTransport func(*http.Request) (*http.Response, error)

func (rt prefTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

func TestLiveUnattendedIsRequiredBeforeStaging(t *testing.T) {
	const (
		on  = `{"WantRunning":true,"LoggedOut":false,"ForceDaemon":true,"Unrelated":"private-marker"}`
		off = `{"WantRunning":true,"LoggedOut":false}`
	)
	for _, tc := range []struct {
		name, body string
		code       int
		want       error
	}{
		{"enabled", on, 200, nil},
		{"omitted false", off, 200, windowsfull.ErrUnattendedOff},
		{"disabled", strings.Replace(on, `"ForceDaemon":true`, `"ForceDaemon":false`, 1), 200, windowsfull.ErrUnattendedOff},
		{"stopped", strings.Replace(on, `"WantRunning":true`, `"WantRunning":false`, 1), 200, windowsfull.ErrStateProfile},
		{"logged out", strings.Replace(on, `"LoggedOut":false`, `"LoggedOut":true`, 1), 200, windowsfull.ErrStateProfile},
		{"missing fields", `{"ForceDaemon":true}`, 200, windowsfull.ErrUnattendedQuery},
		{"invalid field", `{"WantRunning":true,"LoggedOut":false,"ForceDaemon":"true"}`, 200, windowsfull.ErrUnattendedQuery},
		{"malformed", "private-marker", 200, windowsfull.ErrUnattendedQuery},
		{"oversize", on + strings.Repeat(" ", 1<<20), 200, windowsfull.ErrUnattendedQuery},
		{"redirect", on, 302, windowsfull.ErrUnattendedQuery},
		{"forbidden", on, 403, windowsfull.ErrUnattendedQuery},
		{"failed", on, 0, windowsfull.ErrUnattendedQuery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			rt := prefTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != http.MethodGet || req.URL.String() != "http://local-tailscaled.sock/localapi/v0/prefs" || req.Body != nil {
					t.Fatal("unexpected prefs request")
				}
				if tc.code == 0 {
					return nil, errors.New("private-marker")
				}
				return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			check := func(ctx context.Context) error {
				p, err := localPrefs(ctx, rt)
				if err != nil {
					return err
				}
				var log diagnosticLog
				log.login(migrationcheck.CheckPreferences(p), p.ForceDaemon)
				return log.first
			}
			if err := check(t.Context()); !errors.Is(err, tc.want) || calls != 1 {
				t.Fatal("unexpected setting", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := check(ctx); !errors.Is(err, context.Canceled) || calls != 1 {
				t.Fatal("cancelled request reached service")
			}
		})
	}
}

func TestDiagnosticPhaseAllowlist(t *testing.T) {
	const prefix = "Run 0123456789abcdef0123456789abcdef  phase="
	const tail = "  original=1.106.6  automatic=true"
	for _, phase := range []string{"switching", "awaiting-login", "awaiting-identity", "awaiting-business-check", "committing", "committed", "recovering", "console-required", "restored"} {
		for _, ending := range []string{"\n", "\r\n"} {
			p := phaseFromStatus([]byte(prefix + phase + tail + ending + "private-marker"))
			if p == "" || p != phases[phase] || strings.Contains(p, "private-marker") || strings.Contains(p, "0123456789") {
				t.Fatal("unexpected status", phase)
			}
		}
	}
	for _, raw := range []string{"", "No trial recorded.", "x" + prefix + "restored" + tail, prefix + "restored" + tail + " private-marker", prefix + "unknown" + tail, prefix + "restored", prefix + "private-marker" + tail} {
		if phaseFromStatus([]byte(raw)) != "" {
			t.Fatal("ambiguous operator result accepted")
		}
	}
	var b statusBuffer
	if _, err := b.Write(bytes.Repeat([]byte("x"), len(b.b)+1)); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal("unbounded output")
	}
	for _, err := range []error{errChanged, errPair, errPriorVersion, preflightProblem{windowsfull.ErrUnattendedOff}, preflightProblem{errors.New("private-marker")}} {
		msg := problemMessage(errors.Join(err, errors.New("private-marker")))
		if msg == "" || strings.Contains(msg, "private-marker") {
			t.Fatal("unsafe message")
		}
	}
	if problemMessage(ErrExplained) != "" || problemMessage(nil) != "" {
		t.Fatal("duplicate or invented failure")
	}
}
