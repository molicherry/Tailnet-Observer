//go:build integration && msireadback

package winmsi

import (
	"archive/zip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

var (
	readbackZIP = flag.String("readback-zip", "", "absolute path to the private MSI test archive")
	readbackKey = flag.String("readback-key", "", "independently supplied ephemeral public key in hex")
)

// The archive contains no authority. The test operator supplies the public
// key separately. Only this fixed layout is copied to a fresh test directory.
var transferParts = []struct {
	name string
	max  int64
}{
	{release.Manifest, 512},
	{release.Signature, ed25519.SignatureSize},
	{release.Sums, 32768},
	{"BUILD.txt", 1 << 20},
	{inventoryName, 1 << 20},
	{fileName, 64 << 20},
}

func unpackTransfer(ctx context.Context, z *zip.Reader, dir string) error {
	if len(z.File) != len(transferParts) {
		return errInventory
	}
	for i, part := range transferParts {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := z.File[i]
		if f.Name != part.name || f.Method != zip.Store || !f.Mode().IsRegular() ||
			f.UncompressedSize64 == 0 || f.UncompressedSize64 > uint64(part.max) || f.CompressedSize64 != f.UncompressedSize64 {
			return errInventory
		}
		src, err := f.Open()
		if err != nil {
			return errInventory
		}
		dst, err := os.OpenFile(filepath.Join(dir, part.name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return errors.Join(errInventory, src.Close())
		}
		n, copyErr := io.Copy(dst, io.LimitReader(src, part.max+1))
		if err := errors.Join(copyErr, src.Close(), dst.Close()); err != nil || n != int64(f.UncompressedSize64) {
			return errInventory
		}
	}
	return ctx.Err()
}

func readTransfer(ctx context.Context, path, dir string) (err error) {
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 || filepath.Clean(path) != path {
		return errInventory
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 64<<20 {
		return errInventory
	}
	f, err := os.Open(path)
	if err != nil {
		return errInventory
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	cur, err := f.Stat()
	if err != nil || !os.SameFile(st, cur) || cur.Size() != st.Size() {
		return errInventory
	}
	z, err := zip.NewReader(f, st.Size())
	if err != nil {
		return errInventory
	}
	return unpackTransfer(ctx, z, dir)
}

// Only run on a builder-produced test package after verifying its signature.
// Open the database read-only. Neither the MSI nor any extracted binary runs.
func readSignedMSI(ctx context.Context, dist, scratch string, key ed25519.PublicKey) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Keep the exact MSI in the fresh, private test directory stable from
	// signature verification until the database and cabinet check finishes.
	path := filepath.Join(dist, fileName)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return errInventory
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return errInventory
	}
	defer func() { err = errors.Join(err, windows.CloseHandle(h)) }()
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return errInventory
	}
	target := release.Target{Version: kitVersion, Arch: "amd64"}
	ref, err := release.VerifiedFiles(ctx, dist, target, key)
	if err != nil || len(ref) != 3 || ref[fileName] == ([32]byte{}) {
		return ErrRelease
	}
	db, err := open(path, false)
	if err != nil {
		return err
	}
	defer db.close(&err)
	cab := filepath.Join(scratch, "readback.cab")
	sql := "SELECT `Data` FROM `_Streams` WHERE `Name`='" + cabinet + "'"
	if err := query(ctx, db, sql, func(row handle) error { return saveCabinet(ctx, row, cab) }); err != nil {
		return err
	}
	if err := expandCabinet(ctx, scratch); err != nil {
		return err
	}
	tree := filepath.Join(scratch, "checked")
	entries, err := os.ReadDir(tree)
	if err != nil || len(entries) != len(payload) {
		return errInventory
	}
	// Never take file names or paths from the inventory document.
	for i, name := range payload {
		id := fmt.Sprintf("F%03d", i+1)
		if entries[i].Name() != id || !entries[i].Type().IsRegular() {
			return errInventory
		}
		if err := os.Rename(filepath.Join(tree, id), filepath.Join(tree, name)); err != nil {
			return errInventory
		}
	}
	build := sha256.New()
	files, err := measurePayload(ctx, tree, build)
	if err != nil {
		return err
	}
	if err := comparePayload(ctx, ref, files, build); err != nil {
		return err
	}
	if err := checkLayout(ctx, db, files); err != nil {
		return err
	}
	return VerifyPayload(ctx, dist, tree, kitVersion, key)
}

func TestSignedMSIReadback(t *testing.T) {
	key, err := hex.DecodeString(*readbackKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		t.Fatal("pass the test public key from the build machine")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	dist, scratch := t.TempDir(), t.TempDir()
	if err := readTransfer(ctx, *readbackZIP, dist); err != nil {
		t.Fatal("unpack fixed release layout", err)
	}
	other := append([]byte(nil), key...)
	other[0] ^= 1
	if err := readSignedMSI(ctx, dist, scratch, other); !errors.Is(err, ErrRelease) {
		t.Fatal("unexpected key accepted")
	}
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
		t.Fatal("unverified data reached cabinet extraction")
	}
	t.Log("untrusted test key rejected before extraction")
	// Flip a byte in the scratch MSI only, with the correct key supplied.
	// The original ZIP must stay unchanged throughout the test.
	flip := func() {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(dist, fileName), os.O_RDWR, 0)
		if err != nil {
			t.Fatal("open private installer copy")
		}
		var b [1]byte
		_, readErr := f.ReadAt(b[:], 0)
		var writeErr error
		if readErr == nil {
			b[0] ^= 1
			_, writeErr = f.WriteAt(b[:], 0)
		}
		if errors.Join(readErr, writeErr, f.Close()) != nil {
			t.Fatal("change private installer copy")
		}
	}
	flip()
	if err := readSignedMSI(ctx, dist, scratch, key); !errors.Is(err, ErrRelease) {
		t.Fatal("changed installer reached the reader", err)
	}
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
		t.Fatal("changed installer reached cabinet extraction")
	}
	t.Log("changed installer rejected before extraction")
	flip()
	if err := readSignedMSI(ctx, dist, scratch, key); err != nil {
		t.Fatal("read-only signed MSI check", err)
	}
	tree := filepath.Join(scratch, "checked")
	t.Logf("verified test signature, %d MSI tables and %d payload members", len(tables(nil)), len(payload))
	t.Run("PayloadChange", func(t *testing.T) {
		path := filepath.Join(tree, "BUILD.txt")
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) == 0 {
			t.Fatal("missing payload record")
		}
		raw[0] ^= 1
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal("modify isolated copy")
		}
		if err := VerifyPayload(ctx, dist, tree, kitVersion, key); !errors.Is(err, errInventory) {
			t.Fatal("unmatched payload was accepted", err)
		}
		raw[0] ^= 1
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal("restore isolated copy")
		}
		if err := VerifyPayload(ctx, dist, tree, kitVersion, key); err != nil {
			t.Fatal("restored payload rejected", err)
		}
	})
	t.Run("CachedDriverTrust", func(t *testing.T) {
		if err := windowsfull.CheckPackageDriver(ctx, tree); err != nil {
			t.Fatal("Wintun verification", err)
		}
	})
}
