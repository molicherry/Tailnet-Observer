//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

func TestSeparateAuthorities(t *testing.T) {
	k := sampleKeys()
	if !k.Valid() || !k.supports(clean) || !k.supports(preserve) || !k.supports(resume) || k.supports(blocked) {
		t.Fatal("unexpected key selection")
	}
	for _, bad := range []Keys{
		{}, {Setup: k.Setup}, {Setup: k.Setup, Migration: k.Setup}, {Setup: k.Setup, Installer: k.Setup},
		{Setup: k.Setup, Migration: k.Migration, Installer: k.Migration},
		{Setup: k.Setup, Migration: strings.Repeat("00", 32)}, {Setup: k.Setup, Installer: "typo"},
		{Setup: strings.ToUpper(k.Setup), Migration: k.Migration},
	} {
		if bad.Valid() || CheckPayload(t.Context(), t.TempDir(), bad) == nil {
			t.Fatal("ambiguous trust")
		}
	}
	if CheckPayload(t.Context(), t.TempDir(), k) == nil {
		t.Fatal("unsigned input accepted")
	}
}

func makeTestDir(ctx context.Context, path string, _ bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Mkdir(path, 0700)
}

func TestPublishCompensatesOnlyItsOwnMoves(t *testing.T) {
	for _, failure := range []string{"ok", "canceled", "Full", "Recovery", "private", "swapped"} {
		t.Run(failure, func(t *testing.T) {
			root := t.TempDir()
			stage := filepath.Join(root, "stage")
			p := windowsfull.TrialPaths{FullDir: filepath.Join(root, "full"), Recovery: filepath.Join(root, "recovery", "observer-migrate.exe"), Private: filepath.Join(root, "vault")}
			targets := map[string]string{"Full": p.FullDir, "Recovery": filepath.Dir(p.Recovery), "private": p.Private}
			write := func(dir, content string) {
				t.Helper()
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "marker"), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			check := func(dir, content string) {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(dir, "marker"))
				if err != nil || string(data) != content {
					t.Fatal("directory replaced or removed", err)
				}
			}
			missing := func(dir string) {
				t.Helper()
				if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
					t.Fatal("unexpected residue", dir)
				}
			}
			write(filepath.Join(stage, "Full"), "payload")
			write(filepath.Join(stage, "Recovery"), "helper")
			if old, ok := targets[failure]; ok {
				write(old, "untouched")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if failure == "canceled" {
				cancel()
			}
			makeDir := makeTestDir
			if failure == "swapped" {
				makeDir = func(context.Context, string, bool) error {
					if err := os.Rename(p.FullDir, p.FullDir+"-old"); err != nil {
						t.Fatal(err)
					}
					write(p.FullDir, "unrelated")
					return errPackage
				}
			}
			err := publish(ctx, stage, p, makeDir)
			if failure == "ok" {
				if err != nil {
					t.Fatal(err)
				}
				check(p.FullDir, "payload")
				check(targets["Recovery"], "helper")
				if st, e := os.Stat(p.Private); e != nil || !st.IsDir() {
					t.Fatal("vault missing")
				}
				return
			}
			if err == nil {
				t.Fatal("published invalid deployment")
			}
			check(filepath.Join(stage, "Recovery"), "helper")
			if failure == "swapped" {
				check(p.FullDir, "unrelated")
				check(p.FullDir+"-old", "payload")
				missing(targets["Recovery"])
				return
			}
			check(filepath.Join(stage, "Full"), "payload")
			for target, dest := range targets {
				if target == failure {
					check(dest, "untouched")
				} else {
					missing(dest)
				}
			}
		})
	}
}

func TestCopyRejectsExtrasAndClobber(t *testing.T) {
	valid := fstest.MapFS{"signed.bin": {Data: []byte("one")}}
	dir := t.TempDir()
	if err := CopyPart(t.Context(), valid, dir); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]fstest.MapFS{
		"exists":        {"signed.bin": {Data: []byte("replacement")}},
		"collision":     {"SIGNED.BIN": {Data: []byte("different case")}},
		"link":          {"redirect": {Data: []byte("signed.bin"), Mode: fs.ModeSymlink}},
		"empty":         {"empty": {}},
		"nested":        {"sub/file": {Data: []byte("inner")}},
		"stream":        {"signed.bin:stream": {Data: []byte("ads")}},
		"reserved":      {"CON": {Data: []byte("device")}},
		"trailing dot":  {"other.": {Data: []byte("bad")}},
		"empty release": {},
	} {
		if CopyPart(t.Context(), bad, dir) == nil {
			t.Fatal(name)
		}
	}
	b, e := os.ReadFile(filepath.Join(dir, "signed.bin"))
	if e != nil || string(b) != "one" {
		t.Fatal("overwritten")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(CopyPart(ctx, valid, t.TempDir()), context.Canceled) {
		t.Fatal("cancellation lost")
	}
}

func TestStageSelectsOneRouteAndRequiresSignatures(t *testing.T) {
	raw := fstest.MapFS{"Clean/a": {Data: []byte("x")}, "Full/b": {Data: []byte("y")}, "Recovery/c": {Data: []byte("z")}}
	for _, r := range []route{blocked, resume, clean, preserve} {
		root := t.TempDir()
		var made []string
		mkdir := func(ctx context.Context, path string, desktop bool) error {
			if desktop != (filepath.Base(path) == "Full") {
				t.Fatal("unexpected visibility")
			}
			made = append(made, filepath.Base(path))
			return makeTestDir(ctx, path, desktop)
		}
		if stageFiles(t.Context(), raw, root, r, sampleKeys(), mkdir) == nil {
			t.Fatal("unsigned material passed")
		}
		if strings.Join(made, ",") != map[route]string{clean: "Clean", preserve: "Full,Recovery"}[r] {
			t.Fatal("wrong components", made)
		}
	}
}
