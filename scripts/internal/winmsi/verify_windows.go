package winmsi

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func checkTable(ctx context.Context, db handle, t table) error {
	fields := strings.Fields(t.Columns)
	expected := map[string]int{}
	for _, row := range t.Rows {
		expected[strings.Join(row, "\x00")]++
	}
	sql := "SELECT `" + strings.Join(fields, "`, `") + "` FROM `" + t.Name + "`"
	if err := query(ctx, db, sql, func(rec handle) error {
		values := make([]string, len(fields))
		for i := range values {
			v, err := field(rec, i+1)
			if err != nil {
				return err
			}
			values[i] = v
		}
		k := strings.Join(values, "\x00")
		if expected[k] == 0 {
			return fmt.Errorf("unexpected MSI row in %s", t.Name)
		}
		expected[k]--
		return nil
	}); err != nil {
		return fmt.Errorf("verify %s: %w", t.Name, err)
	}
	for _, n := range expected {
		if n != 0 {
			return fmt.Errorf("missing MSI row in %s", t.Name)
		}
	}
	return nil
}

func checkLayout(ctx context.Context, db handle, files []file) error {
	if err := checkSummary(db); err != nil {
		return err
	}
	plan := tables(files)
	names := table{Name: "_Tables", Columns: "Name"}
	for _, t := range plan {
		names.Rows = append(names.Rows, []string{t.Name})
	}
	if err := checkTable(ctx, db, names); err != nil {
		return err
	}
	for _, t := range plan {
		if err := checkTable(ctx, db, t); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func checkDatabase(ctx context.Context, path, dir string, files []file) (err error) {
	db, err := open(path, false)
	if err != nil {
		return err
	}
	defer db.close(&err)
	if err := checkLayout(ctx, db, files); err != nil {
		return err
	}
	copyPath := filepath.Join(dir, "readback.cab")
	if err := query(ctx, db, "SELECT `Data` FROM `_Streams` WHERE `Name`='"+cabinet+"'", func(row handle) error { return saveCabinet(ctx, row, copyPath) }); err != nil {
		return err
	}
	a, err := os.ReadFile(copyPath)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, cabinet))
	if err != nil || len(a) == 0 || sha256.Sum256(a) != sha256.Sum256(b) {
		return errors.New("MSI cabinet mismatch")
	}
	if err := expandCabinet(ctx, dir); err != nil {
		return err
	}
	target := filepath.Join(dir, "checked")
	members, err := os.ReadDir(target)
	if err != nil || len(members) != len(files) {
		return errors.New("unexpected extracted cabinet file set")
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := os.ReadFile(filepath.Join(target, f.ID))
		if err != nil || int64(len(raw)) != f.Size || sha256.Sum256(raw) != f.Sum {
			return fmt.Errorf("MSI file mismatch: %s", f.Name)
		}
	}
	fmt.Printf("Verified all MSI tables and %d embedded files. No installation performed.\n", len(files))
	return ctx.Err()
}

// Only use a builder-verified cabinet or an authenticated copy of that
// cabinet. The input and output names stay fixed in a new private directory.
func expandCabinet(ctx context.Context, dir string) error {
	if err := os.Mkdir(filepath.Join(dir, "checked"), 0700); err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	c := exec.CommandContext(ctx, filepath.Join(system, "expand.exe"), "readback.cab", "-F:*", "checked")
	c.Dir = dir
	if err := c.Run(); err != nil {
		return fmt.Errorf("expand MSI payload: %w", err)
	}
	return ctx.Err()
}
