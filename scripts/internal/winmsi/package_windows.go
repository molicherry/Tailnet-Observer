package winmsi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// StageDriver extracts and verifies only the pinned x64 DLL and its notice.
// The caller supplies a new, private build directory.
func StageDriver(ctx context.Context, archive, stage string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	st, err := os.Lstat(archive)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 4<<20 {
		return errors.New("expected regular Wintun 0.14.1 zip")
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	data, readErr := io.ReadAll(io.LimitReader(f, (4<<20)+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != archiveHash {
		return errors.New("Wintun archive checksum mismatch")
	}
	zipFile, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	for _, part := range []struct{ name, dest string }{{"wintun/bin/amd64/wintun.dll", "wintun.dll"}, {"wintun/LICENSE.txt", "Wintun-LICENSE.txt"}} {
		if err := ctx.Err(); err != nil {
			return err
		}
		src, err := zipFile.Open(part.name)
		if err != nil {
			return err
		}
		raw, readErr := io.ReadAll(io.LimitReader(src, 1<<20))
		if err := errors.Join(readErr, src.Close()); err != nil {
			return err
		}
		if len(raw) == 0 || len(raw) >= 1<<20 {
			return errors.New("unexpected Wintun member")
		}
		if err := os.WriteFile(filepath.Join(stage, part.dest), raw, 0644); err != nil {
			return err
		}
	}
	return windowsfull.CheckPackageDriver(ctx, stage)
}

func cabinetFile(ctx context.Context, stage string, files []file) error {
	var ddf strings.Builder
	for _, v := range []string{".OPTION EXPLICIT", ".Set CabinetNameTemplate=" + cabinet, ".Set DiskDirectory1=.", ".Set MaxDiskSize=0", ".Set MaxCabinetSize=0", ".Set Cabinet=on", ".Set Compress=on", ".Set CompressionType=MSZIP", ".Set InfFileName=build.inf", ".Set RptFileName=build.rpt"} {
		ddf.WriteString(v + "\r\n")
	}
	for _, f := range files {
		fmt.Fprintf(&ddf, "%s %s\r\n", f.Name, f.ID)
	}
	if err := os.WriteFile(filepath.Join(stage, "package.ddf"), []byte(ddf.String()), 0600); err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(system, "makecab.exe"), "/V1", "/F", "package.ddf")
	cmd.Dir = stage
	if result, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("makecab failed: %w: %.420s", err, result)
	}
	return ctx.Err()
}

// Build is called only after validating every freshly built PE in a new,
// builder-owned staging directory. The installer never accesses client files.
func Build(ctx context.Context, stage, output, archive string) error {
	if err := StageDriver(ctx, archive, stage); err != nil {
		return err
	}
	if err := os.Mkdir(output, 0755); err != nil {
		return err
	}
	build := filepath.Join(stage, "BUILD.txt")
	original, err := os.ReadFile(build)
	if err != nil {
		return err
	}
	info := strings.Replace(string(original), "No driver, installer or release approval.", "Isolated x64 test installer. No release approval.", 1)
	info += "\nWintun 0.14.1 original zip SHA-256 " + archiveHash + "\nWintun amd64 pinned and cached Authenticode checks passed at build time.\n"
	if err := os.WriteFile(build, []byte(info), 0644); err != nil {
		return err
	}
	files := make([]file, 0, len(payload))
	for i, name := range payload {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := os.ReadFile(filepath.Join(stage, name))
		if err != nil {
			return err
		}
		if len(data) == 0 || len(data) > 128<<20 {
			return errors.New("invalid package member size")
		}
		files = append(files, file{ID: fmt.Sprintf("F%03d", i+1), Name: name, Size: int64(len(data)), Sum: sha256.Sum256(data)})
	}
	if err := cabinetFile(ctx, stage, files); err != nil {
		return err
	}
	path := filepath.Join(output, fileName)
	if err := writeDatabase(ctx, stage, path, tables(files)); err != nil {
		return err
	}
	if err := checkDatabase(ctx, path, stage, files); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(output, "BUILD.txt"), []byte(info+proofSuffix(files)), 0644); err != nil {
		return err
	}
	if err := writeInventory(ctx, output, files); err != nil {
		return err
	}
	return release.Prepare(ctx, output, release.Target{Arch: "amd64", Version: kitVersion})
}
