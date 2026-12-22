//go:build windows && amd64 && integration && observer_setup_pairs

package winsetup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func copyFixturePart(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.Mkdir(dst, 0700); err != nil {
		t.Fatal(err)
	}
	if err := CopyPart(t.Context(), os.DirFS(src), dst); err != nil {
		t.Fatal(err)
	}
}

func TestPreparedGenerationCompatibility(t *testing.T) {
	payload := fstest.MapFS{}
	first := signedFixture(t, payload, *previousDir, "Previous")
	stable := signedFixture(t, payload, *otherDir, "Stable")
	current := signedFixture(t, payload, *currentDir, "")
	k := Keys{Migration: *authority}
	i := observed(preserve)
	i.private, i.recovery, i.stock.Destination = "present", "present", "present"
	i.stock.FileVersion = "1.106.6"
	i.supplement, i.noGuard, i.evidence = "missing", true, preparedOnly
	for _, tc := range []struct {
		name            string
		existing, wrong windowsfull.TrialPaths
		generation      generation
	}{
		{"first", first, stable, previousKit}, {"stable", stable, first, stableKit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := windowsfull.TrialPaths{FullDir: filepath.Join(t.TempDir(), "Full"), Private: t.TempDir()}.RecoverySlot(false)
			after := p.RecoverySlot(true)
			copyFixturePart(t, tc.existing.FullDir, p.FullDir)
			copyFixturePart(t, filepath.Dir(tc.existing.Recovery), filepath.Dir(p.Recovery))
			// The old operator remains valid for old trials. Only an
			// explicit, separately authenticated update may use the new slot.
			check := func(p windowsfull.TrialPaths, kind generation, ok bool) {
				t.Helper()
				var l windowsfull.TrialLock
				defer func() {
					if e := l.Close(); e != nil {
						t.Error(e)
					}
				}()
				got, e := k.operator(t.Context(), &l, p, i, payload)
				if e != nil || got != kind || k.matchFull(t.Context(), &l, p, payload, got) != ok {
					t.Fatal("unexpected kit pairing", got, e)
				}
			}
			check(p, tc.generation, true)
			needed, e := k.needsUpdate(t.Context(), p, i, payload, true)
			if !needed || e != nil {
				t.Fatal("update not offered", e)
			}
			var r diagnosticLog
			a, b := localFixture(t, msi1066Stamp), localFixture(t, msi1066Stamp)
			r.measuredLive(a, b, "1.106.6", msi1066Service, time.Now())
			r.recovery(t.Context(), k, p, i, payload)
			out := r.view(time.Now()).text
			assertSafe(t, out)
			if r.first != nil || !strings.Contains(out, "[通过] VER02") || !strings.Contains(out, "[提示] KIT04") {
				t.Fatal("could not explain the required update")
			}
			if entries, e := os.ReadDir(p.Private); e != nil || len(entries) != 0 {
				t.Fatal("read-only review created recovery state")
			}
			copyFixturePart(t, filepath.Dir(current.Recovery), filepath.Dir(after.Recovery))
			check(after, currentKit, true)
			check(p, tc.generation, true)
			sig := payload[string(tc.generation)+"Full/"+release.Signature]
			sig.Data[0] ^= 1
			check(after, currentKit, false)
			sig.Data[0] ^= 1
			oldOperator := payload[string(tc.generation)+"Recovery/"+release.Signature]
			oldOperator.Data[0] ^= 1
			check(after, currentKit, false)
			oldOperator.Data[0] ^= 1
			wrong := p
			wrong.FullDir = tc.wrong.FullDir
			check(wrong, tc.generation, false)
			// A corrupted future slot must not prevent selecting the
			// still present authentic original for its prior journal.
			bad := payload["Recovery/"+release.Signature]
			bad.Data[0] ^= 1
			var lock windowsfull.TrialLock
			_, err := k.operator(t.Context(), &lock, after, i, payload)
			if !errors.Is(err, errPair) || lock.Close() != nil {
				t.Fatal("damaged new slot accepted")
			}
			bad.Data[0] ^= 1
			var oldLock windowsfull.TrialLock
			kind, err := k.operator(t.Context(), &oldLock, p, observed(resume), payload)
			if err != nil || kind != tc.generation || oldLock.Close() != nil {
				t.Fatal("legacy recovery unavailable")
			}
			if err := os.Remove(filepath.Join(filepath.Dir(p.Recovery), release.Signature)); err != nil {
				t.Fatal(err)
			}
			check(after, currentKit, false)
		})
	}
}
