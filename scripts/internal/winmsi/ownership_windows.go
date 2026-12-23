package winmsi

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

// BuildOwnership accepts only the launcher's previously verified Full
// directory. Import the MSI into empty storage and check every row again.
func BuildOwnership(ctx context.Context, full, dest string) (err error) {
	items, err := os.ReadDir(full)
	names := ownershipNames()
	if err != nil || len(items) != len(names) {
		return release.ErrInvalid
	}
	var files []file
	for j, name := range names {
		fi, e := os.Lstat(filepath.Join(full, name))
		if e != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > 128<<20 {
			return release.ErrInvalid
		}
		files = append(files, file{ID: fmt.Sprintf("Owned%02d", j), Name: name, Size: fi.Size()})
	}
	plan := ownershipTables(files)
	key, err := ownershipCode(plan)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dest, 0700); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(filepath.Dir(dest), ".ownership-idt-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(temp)) }()
	path := filepath.Join(dest, release.WindowsOwnerMSI)
	if err = writePlan(ctx, temp, path, plan, key); err != nil {
		return err
	}
	if err = normalizeOwnerStorage(path); err != nil {
		return err
	}
	db, err := open(path, false)
	if err != nil {
		return err
	}
	defer db.close(&err)
	manifest := table{Name: "_Tables", Columns: "Name"}
	for _, t := range plan {
		manifest.Rows = append(manifest.Rows, []string{t.Name})
		if err := checkTable(ctx, db, t); err != nil {
			return err
		}
	}
	return checkTable(ctx, db, manifest)
}

// MS-CFB 2.6.2 permits a zero Modified Time for Root Entry. Only touch
// that field in the new unsigned, locally generated storage, BEFORE
// readback and signature. Signed MSI inputs are never passed here.
func normalizeOwnerStorage(path string) (err error) {
	f, e := os.OpenFile(path, os.O_RDWR, 0)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	var hdr [512]byte
	if _, e := f.ReadAt(hdr[:], 0); e != nil {
		return e
	}
	u := binary.LittleEndian
	major, shift := u.Uint16(hdr[26:]), u.Uint16(hdr[30:])
	if !bytes.Equal(hdr[:8], []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}) ||
		u.Uint16(hdr[28:]) != 0xfffe || !((major == 3 && shift == 9) || (major == 4 && shift == 12)) {
		return fmt.Errorf("unsupported storage header %d/%d: %w", major, shift, release.ErrInvalid)
	}
	pos := (1 + int64(u.Uint32(hdr[48:]))) << shift
	var entry [128]byte
	if _, e := f.ReadAt(entry[:], pos); e != nil {
		return e
	}
	if string(entry[:22]) != "R\x00o\x00o\x00t\x00 \x00E\x00n\x00t\x00r\x00y\x00\x00\x00" ||
		u.Uint16(entry[64:]) != 22 || entry[66] != 5 || u.Uint64(entry[100:]) != 0 {
		return fmt.Errorf("unexpected storage directory %d %d %d: %w", pos, u.Uint16(entry[64:]), entry[66], release.ErrInvalid)
	}
	if _, e := f.WriteAt(make([]byte, 8), pos+108); e != nil {
		return e
	}
	return f.Sync()
}
