package winmsi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows Installer database APIs only. No MsiInstallProduct, package
// session, service manager or execution-sequence API is used by this tool.
var installer = windows.NewLazySystemDLL("msi.dll")
var (
	msiOpen        = installer.NewProc("MsiOpenDatabaseW")
	msiClose       = installer.NewProc("MsiCloseHandle")
	msiGetSummary  = installer.NewProc("MsiGetSummaryInformationW")
	msiGetProperty = installer.NewProc("MsiSummaryInfoGetPropertyW")
	msiSetProperty = installer.NewProc("MsiSummaryInfoSetPropertyW")
	msiPersist     = installer.NewProc("MsiSummaryInfoPersist")
	msiImport      = installer.NewProc("MsiDatabaseImportW")
	msiCommit      = installer.NewProc("MsiDatabaseCommit")
	msiOpenView    = installer.NewProc("MsiDatabaseOpenViewW")
	msiExecute     = installer.NewProc("MsiViewExecute")
	msiFetch       = installer.NewProc("MsiViewFetch")
	msiNewRecord   = installer.NewProc("MsiCreateRecord")
	msiSetStream   = installer.NewProc("MsiRecordSetStreamW")
	msiReadStream  = installer.NewProc("MsiRecordReadStream")
	msiGetString   = installer.NewProc("MsiRecordGetStringW")
)

type handle uint32

func check(code uintptr, what string) error {
	if code != 0 {
		return fmt.Errorf("MSI %s: %w", what, windows.Errno(code))
	}
	return nil
}

func (h handle) close(err *error) {
	result, _, _ := msiClose.Call(uintptr(h))
	*err = errors.Join(*err, check(result, "close"))
}

func open(path string, create bool) (handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var db handle
	var mode uintptr
	if create {
		mode = 3
	}
	code, _, _ := msiOpen.Call(uintptr(unsafe.Pointer(p)), mode, uintptr(unsafe.Pointer(&db)))
	return db, check(code, "open database")
}

func summary(db handle) error {
	return summaryFor(db, packageCode(), "Tailnet Observer Full (development)", 2)
}

func summaryFor(db handle, identity, title string, source uintptr) (err error) {
	var h handle
	code, _, _ := msiGetSummary.Call(uintptr(db), 0, 16, uintptr(unsafe.Pointer(&h)))
	if err := check(code, "open summary"); err != nil {
		return err
	}
	defer h.close(&err)
	for _, p := range []struct {
		key, kind, n uintptr
		value        string
	}{
		{1, 2, 1252, ""}, {2, 30, 0, "Installation Database"}, {3, 30, 0, title},
		{4, 30, 0, "Tailnet Observer"}, {7, 30, 0, "x64;1033"}, {9, 30, 0, identity}, {14, 3, 500, ""}, {15, 3, source, ""},
		{18, 30, 0, "Observer Windows development builder"}, {19, 3, 2, ""},
	} {
		var v *uint16
		if p.value != "" {
			v, err = windows.UTF16PtrFromString(p.value)
			if err != nil {
				return err
			}
		}
		code, _, _ = msiSetProperty.Call(uintptr(h), p.key, p.kind, p.n, 0, uintptr(unsafe.Pointer(v)))
		if err := check(code, "summary value"); err != nil {
			return err
		}
	}
	code, _, _ = msiPersist.Call(uintptr(h))
	return check(code, "summary persist")
}

func checkSummary(db handle) (err error) {
	var h handle
	code, _, _ := msiGetSummary.Call(uintptr(db), 0, 0, uintptr(unsafe.Pointer(&h)))
	if err := check(code, "open read-only summary"); err != nil {
		return err
	}
	defer h.close(&err)
	for _, p := range []struct {
		key          uintptr
		kind, number uint32
		value        string
	}{
		{1, 2, 1252, ""}, {7, 30, 0, "x64;1033"}, {14, 3, 500, ""}, {15, 3, 2, ""},
	} {
		var kind, number uint32
		var value [80]uint16
		n := uint32(len(value))
		code, _, _ = msiGetProperty.Call(uintptr(h), p.key, uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&number)), 0, uintptr(unsafe.Pointer(&value[0])), uintptr(unsafe.Pointer(&n)))
		if err := check(code, "get summary value"); err != nil {
			return err
		}
		if kind != p.kind || (kind == 30 && windows.UTF16ToString(value[:]) != p.value) || (kind != 30 && number != p.number) {
			return fmt.Errorf("unexpected MSI summary field %d", p.key)
		}
	}
	return nil
}

func view(db handle, sql string) (handle, error) {
	p, err := windows.UTF16PtrFromString(sql)
	if err != nil {
		return 0, err
	}
	var h handle
	code, _, _ := msiOpenView.Call(uintptr(db), uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&h)))
	return h, check(code, "prepare view")
}

func addCabinet(db handle, dir string) (err error) {
	h, err := view(db, "INSERT INTO `_Streams` (`Name`, `Data`) VALUES ('"+cabinet+"', ?)")
	if err != nil {
		return err
	}
	defer h.close(&err)
	rec, _, _ := msiNewRecord.Call(1)
	if rec == 0 {
		return errors.New("MSI record unavailable")
	}
	defer handle(rec).close(&err)
	p, err := windows.UTF16PtrFromString(filepath.Join(dir, cabinet))
	if err != nil {
		return err
	}
	code, _, _ := msiSetStream.Call(rec, 1, uintptr(unsafe.Pointer(p)))
	if err := check(code, "set embedded cabinet"); err != nil {
		return err
	}
	code, _, _ = msiExecute.Call(uintptr(h), rec)
	return check(code, "embed cabinet")
}

func writeDatabase(ctx context.Context, dir, path string, plan []table) (err error) {
	return writePlan(ctx, dir, path, plan, "")
}

// An adoption plan claims verified, existing files. Never embed a cabinet
// or accept a caller-selected file source for that plan.
func writePlan(ctx context.Context, dir, path string, plan []table, owner string) (err error) {
	db, err := open(path, true)
	if err != nil {
		return err
	}
	defer db.close(&err)
	if owner != "" {
		err = summaryFor(db, owner, "Tailnet Observer Full", 0)
	} else {
		err = summary(db)
	}
	if err != nil {
		return err
	}
	folder, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	for _, t := range plan {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := t.text()
		if err != nil {
			return err
		}
		name := t.Name + ".idt"
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
			return err
		}
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return err
		}
		code, _, _ := msiImport.Call(uintptr(db), uintptr(unsafe.Pointer(folder)), uintptr(unsafe.Pointer(p)))
		if err := check(code, "import "+t.Name); err != nil {
			return err
		}
	}
	if owner == "" {
		if err := addCabinet(db, dir); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	code, _, _ := msiCommit.Call(uintptr(db))
	return check(code, "commit")
}

// Each fetched record is closed before continuing. The caller may stop
// early, but must not retain handles or raw process pointers.
func query(ctx context.Context, db handle, sql string, visit func(handle) error) (err error) {
	h, err := view(db, sql)
	if err != nil {
		return err
	}
	defer h.close(&err)
	code, _, _ := msiExecute.Call(uintptr(h), 0)
	if err := check(code, "execute query"); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var row handle
		code, _, _ = msiFetch.Call(uintptr(h), uintptr(unsafe.Pointer(&row)))
		if code == uintptr(windows.ERROR_NO_MORE_ITEMS) {
			return nil
		}
		if err := check(code, "fetch record"); err != nil {
			return err
		}
		err = visit(row)
		row.close(&err)
		if err != nil {
			return err
		}
	}
}

func field(record handle, column int) (string, error) {
	buf := make([]uint16, 2048)
	n := uint32(len(buf))
	code, _, _ := msiGetString.Call(uintptr(record), uintptr(column), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if err := check(code, "get record field"); err != nil {
		return "", err
	}
	if n >= uint32(len(buf)) {
		return "", errors.New("overlong MSI field")
	}
	return windows.UTF16ToString(buf[:n]), nil
}

func saveCabinet(ctx context.Context, record handle, path string) (err error) {
	f, err := os.OpenFile(path, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	buf := make([]byte, 64<<10)
	var total uint64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := uint32(len(buf))
		code, _, _ := msiReadStream.Call(uintptr(record), 1, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
		runtime.KeepAlive(buf)
		if err := check(code, "read embedded cabinet"); err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		total += uint64(n)
		if n > uint32(len(buf)) || total > 512<<20 {
			return errors.New("MSI cabinet exceeds maximum size")
		}
		if size, err := f.Write(buf[:n]); err != nil || size != int(n) {
			return errors.Join(err, io.ErrShortWrite)
		}
	}
}
