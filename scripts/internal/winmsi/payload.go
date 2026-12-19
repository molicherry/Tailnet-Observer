package winmsi

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// ErrRelease means there is no authenticated Windows MSI reference for
// this layout. Nothing in the candidate tree should be read in that case.
var ErrRelease = errors.New("signed Windows x64 installer reference unavailable")

// VerifyPayload compares one quiescent, explicitly selected file set with
// the signed installer release. It neither loads nor executes the files.
// A successful comparison says nothing about which service is running.
func VerifyPayload(ctx context.Context, dist, tree, version string, key ed25519.PublicKey) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if version != kitVersion {
		return ErrRelease
	}
	auth, err := release.VerifiedFiles(ctx, dist, release.Target{Version: version, Arch: "amd64"}, key)
	if err != nil {
		return errors.Join(ErrRelease, err)
	}
	if len(auth) != 3 {
		return ErrRelease
	}
	for _, name := range []string{"BUILD.txt", fileName, inventoryName} {
		if _, found := auth[name]; !found {
			return ErrRelease
		}
	}
	build := sha256.New()
	files, err := measurePayload(ctx, tree, build)
	if err != nil {
		return err
	}
	return comparePayload(ctx, auth, files, build)
}

// Reconstruct the exact signed sidecars. No path, size limit or member
// name is ever taken from the JSON, checksum file or the inspected tree.
func comparePayload(ctx context.Context, auth map[string][sha256.Size]byte, files []file, build hash.Hash) error {
	raw, err := packageInventory(ctx, auth[fileName], files)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(build, proofSuffix(files)); err != nil {
		return errInventory
	}
	if sha256.Sum256(raw) != auth[inventoryName] || [sha256.Size]byte(build.Sum(nil)) != auth["BUILD.txt"] {
		return errInventory
	}
	return ctx.Err()
}

func checkNames(ctx context.Context, root *os.Root) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return errInventory
	}
	entries, readErr := dir.ReadDir(len(payload) + 1)
	if err := errors.Join(readErr, dir.Close()); err != nil || len(entries) != len(payload) {
		return errInventory
	}
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		if !e.Type().IsRegular() {
			return errInventory
		}
		seen[e.Name()] = true
	}
	for _, name := range payload {
		if !seen[name] {
			return errInventory
		}
	}
	return ctx.Err()
}

func measurePayload(ctx context.Context, dir string, build io.Writer) (files []file, err error) {
	root, err := payloadRoot(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if err := checkNames(ctx, root); err != nil {
		return nil, err
	}
	files = make([]file, 0, len(payload))
	for i, name := range payload {
		extra := io.Discard
		if name == "BUILD.txt" {
			extra = build
		}
		f, err := measureFile(ctx, root, name, 128<<20, extra)
		if err != nil {
			return nil, err
		}
		f.ID = fmt.Sprintf("F%03d", i+1)
		files = append(files, f)
	}
	if err := checkNames(ctx, root); err != nil {
		return nil, err
	}
	return files, nil
}
