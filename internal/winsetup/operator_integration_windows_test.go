//go:build windows && amd64 && integration && observer_setup_pairs

package winsetup

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

var (
	previousDir = flag.String("previous-pair", "", "absolute path to the preceding signed Full/Recovery pair")
	otherDir    = flag.String("stable-pair", "", "absolute path to the signed 14-version Full/Recovery pair")
	currentDir  = flag.String("current-pair", "", "absolute path to the new signed Full/Recovery pair")
	authority   = flag.String("migration-public", "", "independent migration public key, hexadecimal")
)

// Read only pinned, pre-reviewed local releases. This fixture cannot launch
// an operator, load drivers, query a real service or access current state.
func signedFixture(t *testing.T, payload fstest.MapFS, root, prefix string) windowsfull.TrialPaths {
	t.Helper()
	if !filepath.IsAbs(root) || public(*authority) == nil {
		t.Fatal("expected a release directory and public key")
	}
	for _, part := range []string{"Full", "Recovery"} {
		raw, err := os.ReadFile(filepath.Join(root, part, release.Signature))
		if err != nil || len(raw) != 64 {
			t.Fatal("missing signature", part)
		}
		payload[prefix+part+"/"+release.Signature] = &fstest.MapFile{Data: raw}
	}
	return windowsfull.TrialPaths{FullDir: filepath.Join(root, "Full"), Recovery: filepath.Join(root, "Recovery", "observer-migrate.exe")}
}

func withVerifiedOperator(t *testing.T, k Keys, p windowsfull.TrialPaths, i inspection, payload fstest.MapFS, wantPrior, wantFull bool, wantErr error) {
	t.Helper()
	ctx := t.Context()
	var lock windowsfull.TrialLock
	defer func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	}()
	prior, err := k.operator(ctx, &lock, p, i, payload)
	if !errors.Is(err, wantErr) || (prior == previousKit) != wantPrior {
		t.Fatalf("operator previous=%v error=%v", prior, err)
	}
	if err == nil && k.matchFull(ctx, &lock, p, payload, prior) != wantFull {
		t.Fatal("wrong pairing")
	}
}

func TestPriorOperator(t *testing.T) {
	payload := fstest.MapFS{}
	old := signedFixture(t, payload, *previousDir, "Previous")
	k := Keys{Migration: *authority}
	i := observed(preserve)
	i.private, i.recovery, i.stock.Destination = "present", "present", "present"
	i.evidence = preparedOnly
	if i.choice() != preserve {
		t.Fatal("prepared route missing")
	}
	withVerifiedOperator(t, k, old, i, payload, true, true, nil)
	withVerifiedOperator(t, k, old, observed(resume), payload, true, true, nil)
	withVerifiedOperator(t, k, old, observed(preserve), payload, false, false, errPair)
	i.stock.FileVersion = "1.106.5"
	withVerifiedOperator(t, k, old, i, payload, true, false, errPriorVersion)
	i.stock.FileVersion = "1.106.6"
	untrusted := payload["PreviousRecovery/"+release.Signature]
	untrusted.Data[0] ^= 1
	withVerifiedOperator(t, k, old, i, payload, false, false, errPair)
	untrusted.Data[0] ^= 1
	delete(payload, "PreviousFull/"+release.Signature)
	withVerifiedOperator(t, k, old, i, payload, true, false, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if samePart(ctx, payload, "PreviousRecovery", filepath.Dir(old.Recovery)) {
		t.Fatal("cancelled verification")
	}
	if strings.Contains(problemMessage(errPair), old.Recovery) {
		t.Fatal("path exposed")
	}
}

func TestSignedPairs(t *testing.T) {
	payload := fstest.MapFS{}
	old := signedFixture(t, payload, *previousDir, "Previous")
	current := signedFixture(t, payload, *currentDir, "")
	k := Keys{Migration: *authority}
	i := observed(preserve)
	i.private, i.recovery, i.stock.Destination = "present", "present", "present"
	i.evidence = preparedOnly
	withVerifiedOperator(t, k, current, i, payload, false, true, nil)
	withVerifiedOperator(t, k, old, i, payload, true, true, nil)
	mixed := current
	mixed.FullDir = old.FullDir
	withVerifiedOperator(t, k, mixed, i, payload, false, false, nil)
	mixed = old
	mixed.FullDir = current.FullDir
	withVerifiedOperator(t, k, mixed, i, payload, true, false, nil)
	i.stock.FileVersion = "1.106.5"
	withVerifiedOperator(t, k, current, i, payload, false, true, nil)
	withVerifiedOperator(t, k, old, i, payload, true, false, errPriorVersion)
}

func TestDiagnosticSignedPairs(t *testing.T) {
	payload := fstest.MapFS{}
	old := signedFixture(t, payload, *previousDir, "Previous")
	current := signedFixture(t, payload, *currentDir, "")
	k := Keys{Migration: *authority}
	i := observed(preserve)
	i.private, i.recovery, i.stock.Destination = "present", "present", "present"
	i.noGuard, i.evidence = true, preparedOnly
	mixed := current
	mixed.FullDir = old.FullDir
	for _, tc := range []struct {
		name string
		p    windowsfull.TrialPaths
		want string
		ok   bool
	}{
		{"previous", old, "上一批恢复程序", true},
		{"current", current, "本批恢复程序", true},
		{"mixed", mixed, "[检查] KIT02", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.p
			p.Private = t.TempDir()
			var r diagnosticLog
			r.recovery(t.Context(), k, p, i, payload)
			out := r.view(time.Now()).text
			if !strings.Contains(out, tc.want) || !strings.Contains(out, "[通过] KIT01") || !strings.Contains(out, "没有迁移记录") || strings.Contains(out, "REC03") || (r.first == nil) != tc.ok || strings.Contains(out, "[通过] KIT02") != tc.ok {
				t.Fatal("inconsistent diagnosis")
			}
			if entries, err := os.ReadDir(p.Private); err != nil || len(entries) != 0 {
				t.Fatal("created recovery files without a record")
			}
			assertSafe(t, out)
		})
	}
}
