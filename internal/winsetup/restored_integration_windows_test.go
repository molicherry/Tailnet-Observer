//go:build windows && amd64 && integration && observer_setup_restored

package winsetup

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"github.com/molicherry/Tailnet-Observer/internal/windowsupdate"
)

var (
	restoredOld    = flag.String("restored-old", "", "absolute directory of the original signed 25d pair")
	restoredNew    = flag.String("restored-new", "", "absolute directory of the new signed pair")
	restoredPublic = flag.String("restored-public", "", "approved migration public key, hex")
)

// Exercise both signed pairs on isolated copies only. No real journal,
// installer, recovery executable or service is opened by the fixture.
func TestRestoredSignedPair(t *testing.T) {
	ctx := t.Context()
	keys := Keys{Migration: *restoredPublic}
	if public(*restoredPublic) == nil || !filepath.IsAbs(*restoredOld) || !filepath.IsAbs(*restoredNew) {
		t.Fatal("expected two signed pairs and the independently pinned public key")
	}
	root := t.TempDir()
	p := windowsfull.TrialPaths{FullDir: filepath.Join(root, "Full")}.RecoverySlot(false)
	next := p.RecoverySlot(true)
	payload := os.DirFS(*restoredNew)
	for from, to := range map[string]string{
		filepath.Join(*restoredOld, "Full"):     p.FullDir,
		filepath.Join(*restoredOld, "Recovery"): filepath.Dir(p.Recovery),
		filepath.Join(*restoredNew, "Recovery"): filepath.Dir(next.Recovery),
	} {
		if err := os.Mkdir(to, 0700); err != nil {
			t.Fatal(err)
		}
		if err := CopyPart(ctx, os.DirFS(from), to); err != nil {
			t.Fatal(err)
		}
	}
	check := func(which windowsfull.TrialPaths, evidence recoveryEvidence, want generation, operatorOK, fullOK bool) {
		t.Helper()
		var l windowsfull.TrialLock
		defer func() {
			if err := l.Close(); err != nil {
				t.Error(err)
			}
		}()
		kind, err := keys.operator(ctx, &l, which, inspection{evidence: evidence}, payload)
		if (err == nil) != operatorOK || err != nil && !errors.Is(err, errPair) || err == nil && kind != want {
			t.Fatal("wrong operator", kind, err)
		}
		if err == nil && keys.matchFull(ctx, &l, which, payload, kind) != fullOK {
			t.Fatal("wrong signed predecessor", kind)
		}
	}
	if windowsfull.ManifestDigest(ctx, p.FullDir) != windowsupdate.RestoredFull ||
		windowsfull.ManifestDigest(ctx, filepath.Dir(p.Recovery)) != windowsupdate.RestoredRecovery ||
		windowsfull.ManifestDigest(ctx, filepath.Dir(next.Recovery)) != targetRecovery ||
		!samePart(ctx, payload, "Full", p.FullDir) || samePart(ctx, payload, "Recovery", filepath.Dir(p.Recovery)) {
		t.Fatal("different Full or unexpected recovery generation")
	}
	check(p, journalPresent, guard25d, true, true)
	check(p, preparedOnly, currentKit, false, false)
	check(p, incomplete, currentKit, false, false)
	check(next, journalPresent, currentKit, true, true)
	// A valid signature on a different component is insufficient.
	for _, path := range []string{filepath.Join(filepath.Dir(p.Recovery), release.Signature), filepath.Join(p.FullDir, "BUILD.txt"), next.Recovery} {
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Repeat("x", len(before))), 0600); err != nil {
			t.Fatal(err)
		}
		check(p, journalPresent, guard25d, path != filepath.Join(filepath.Dir(p.Recovery), release.Signature), path == next.Recovery)
		check(next, journalPresent, currentKit, path != next.Recovery, false)
		if err := os.WriteFile(path, before, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check(next, journalPresent, currentKit, true, true)
}
