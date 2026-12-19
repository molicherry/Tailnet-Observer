package winmsi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func syntheticTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range payload {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPayloadMeasurements(t *testing.T) {
	dir := syntheticTree(t)
	var build bytes.Buffer
	files, err := measurePayload(t.Context(), dir, &build)
	if err != nil || len(files) != 15 || build.String() != "BUILD.txt" {
		t.Fatal("wrong file count or inner record", err)
	}
	for i, member := range files {
		name := payload[i]
		if member.ID != fmt.Sprintf("F%03d", i+1) || member.Name != name || member.Size != int64(len(name)) ||
			member.Sum != sha256.Sum256([]byte(name)) {
			t.Fatal("incorrect measurement")
		}
	}
	// An invented driver must not become eligible just by measuring it.
	if _, err := packageInventory(t.Context(), [32]byte{1}, files); !errors.Is(err, errInventory) {
		t.Fatal("unreviewed driver accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := measurePayload(ctx, dir, io.Discard); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation missed")
	}
}

func TestPayloadTreeBoundaries(t *testing.T) {
	for _, tc := range []string{"missing", "unexpected", "directory", "renamed", "empty", "oversize", "addition-during-read"} {
		t.Run(tc, func(t *testing.T) {
			dir := syntheticTree(t)
			f := filepath.Join(dir, payload[0])
			extra := filepath.Join(dir, "extra")
			var err error
			var build io.Writer = io.Discard
			switch tc {
			case "missing":
				err = os.Remove(f)
			case "unexpected":
				err = os.WriteFile(extra, []byte("extra"), 0600)
			case "directory":
				if err = os.Remove(f); err == nil {
					err = os.Mkdir(f, 0700)
				}
			case "renamed":
				err = os.Rename(f, extra)
			case "empty":
				err = os.Truncate(f, 0)
			case "oversize":
				err = os.Truncate(f, (128<<20)+1)
			case "addition-during-read":
				build = addDuringRead{t, extra}
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := measurePayload(t.Context(), dir, build); !errors.Is(err, errInventory) || got != nil {
				t.Fatal("unexpected payload accepted", err)
			}
		})
	}
}

type addDuringRead struct {
	t     *testing.T
	extra string
}

func (a addDuringRead) Write(b []byte) (int, error) {
	if err := os.WriteFile(a.extra, []byte("unexpected"), 0600); err != nil {
		a.t.Fatal(err)
	}
	return len(b), nil
}

func TestPayloadReconstructSignedDocuments(t *testing.T) {
	ctx := t.Context()
	files := testMembers(t)
	msi := sha256.Sum256([]byte("installer fixture"))
	doc, err := packageInventory(ctx, msi, files)
	if err != nil {
		t.Fatal(err)
	}
	var outer bytes.Buffer
	outer.WriteString("BUILD.txt")
	outer.WriteString("Embedded cabinet, read back from final MSI and checked file by file:\n")
	for _, f := range files {
		fmt.Fprintf(&outer, "%x  %s\n", f.Sum, f.Name)
	}
	auth := map[string][32]byte{fileName: msi, inventoryName: sha256.Sum256(doc), "BUILD.txt": sha256.Sum256(outer.Bytes())}
	compare := func(members []file, inner string) error {
		h := sha256.New()
		if _, err := io.WriteString(h, inner); err != nil {
			t.Fatal(err)
		}
		return comparePayload(ctx, auth, members, h)
	}
	if err := compare(files, "BUILD.txt"); err != nil {
		t.Fatal(err)
	}
	for i := range files {
		changed := slices.Clone(files)
		changed[i].Sum[0] ^= 1
		if !errors.Is(compare(changed, "BUILD.txt"), errInventory) {
			t.Fatal("modified member did not change the comparison", i)
		}
	}
	for _, name := range []string{fileName, inventoryName, "BUILD.txt"} {
		old := auth[name]
		auth[name] = sha256.Sum256([]byte("other"))
		if !errors.Is(compare(files, "BUILD.txt"), errInventory) {
			t.Fatal("inconsistent release accepted")
		}
		auth[name] = old
	}
	if !errors.Is(compare(files, outer.String()), errInventory) {
		t.Fatal("outer record substituted for inner record")
	}
}

func testSignDirectory(t *testing.T, dir string) ed25519.PublicKey {
	t.Helper()
	if err := release.Prepare(t.Context(), dir, release.Target{Version: kitVersion, Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, release.Manifest))
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(priv)
	if err := os.WriteFile(filepath.Join(dir, release.Signature), ed25519.Sign(priv, b), 0600); err != nil {
		t.Fatal(err)
	}
	return pub
}

func TestRequireSignedInstallerBeforeInspectingTree(t *testing.T) {
	ctx := t.Context()
	for _, names := range [][]string{
		{"BUILD.txt", "tailscaled.exe"}, {"BUILD.txt", "other", fileName},
		{"BUILD.txt", fileName, inventoryName, "extra"}, {"BUILD.txt", fileName, inventoryName},
	} {
		dir := t.TempDir()
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
				t.Fatal(err)
			}
		}
		missing := filepath.Join(t.TempDir(), "absent")
		key := testSignDirectory(t, dir)
		bad := slices.Clone(key)
		bad[0] ^= 1
		if !errors.Is(VerifyPayload(ctx, dir, missing, kitVersion, bad), ErrRelease) ||
			!errors.Is(VerifyPayload(ctx, dir, missing, "v1.0.0", key), ErrRelease) {
			t.Fatal("invalid release reached tree check")
		}
		err := VerifyPayload(ctx, dir, missing, kitVersion, key)
		if len(names) == 3 && slices.Contains(names, inventoryName) {
			if !errors.Is(err, errInventory) {
				t.Fatal("missing payload error")
			}
		} else if !errors.Is(err, ErrRelease) {
			t.Fatal("wrong signed layout reached tree check")
		}
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if !errors.Is(VerifyPayload(stop, "", "", kitVersion, nil), context.Canceled) {
		t.Fatal("caller cancellation lost")
	}
}
