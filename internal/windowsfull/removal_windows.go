//go:build windows && amd64

package windowsfull

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"golang.org/x/sys/windows"
)

// Every component key path of the two supported x64 products is fixed.
// Uninstall invokes the original GUI. Check the program directory and all
// its registered libraries, including the extra GUI files in 1.106.6.
type stockPart struct {
	id, name, digest string
}

func stockParts(version string) []stockPart {
	var daemon, gui, cli string
	switch version {
	case release.WindowsStock1047Version:
		daemon, gui, cli = release.WindowsStock1047Service, release.WindowsStock1047GUI, release.WindowsStock1047CLI
	case "1.106.6":
		daemon, gui, cli = release.WindowsStock1066Service, release.WindowsStock1066GUI, release.WindowsStock1066CLI
	default:
		return nil
	}
	parts := []stockPart{
		{"{46C4E205-AC5B-484A-99FC-580058FAAC7E}", "tailscaled.exe", daemon},
		{"{D19B2C06-0590-4FE9-9329-51A014EC2C5C}", "tailscale-ipn.exe", gui},
		{"{D220AAEE-DDFD-4AB3-9F6F-1B6AA7BFB672}", "tailscale.exe", cli},
		{"{4466BDBD-2B29-437B-B658-65ADAB332A7D}", "wintun.dll", release.WindowsStockDriver},
	}
	if version == "1.106.6" {
		parts = append(parts,
			stockPart{"{EEBB5F25-E854-5753-8C0B-E1DAD6CEFC32}", "tsgui.dll", "291109b3d0a0a716daabf0bce780bfba33a099a5153c4bffe708431ecc77e409"},
			stockPart{"{7B797ADD-A9CA-5BCF-9A3E-9230217124E0}", "resources.pri", "e84af5154a6e25aab16e4d01c06fa5861e7ab0c8b3c43bcf3defad406dc6c5e2"},
			stockPart{"{C8DE0B14-FACF-50EE-B8EA-79C09FCDE18B}", `Assets\Twemoji.ttf`, "6d90152ee0d29e82fe2a87793af5aa4b7ad13e6538360889e141e81ed299ee8e"},
			stockPart{"{D3D7233A-0DEB-59A9-8ADA-84A929B11C9A}", "Microsoft.WindowsAppRuntime.Bootstrap.dll", "3897f9508065fc278501251b6683195de0099fcfe2d68bebe006107171e9cf29"})
	}
	return parts
}

func measuredStockFile(ctx context.Context, f *os.File, pin string, signed bool) bool {
	if ctx.Err() != nil || f == nil || len(pin) != 64 {
		return false
	}
	if signed {
		name, err := windows.UTF16PtrFromString(f.Name())
		if err != nil || authenticode(name, windows.Handle(f.Fd())) != "verified_cached" {
			return false
		}
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 256<<20 {
		return false
	}
	h := sha256.New()
	reader := io.NewSectionReader(f, 0, info.Size())
	buf := make([]byte, 128<<10)
	for ctx.Err() == nil {
		n, e := reader.Read(buf)
		if _, err := h.Write(buf[:n]); err != nil {
			return false
		}
		if e == io.EOF {
			return ctx.Err() == nil && hex.EncodeToString(h.Sum(nil)) == pin
		}
		if e != nil || n == 0 {
			return false
		}
	}
	return false
}

func (l *TrialLock) pinStockPart(ctx context.Context, dir string, part stockPart, signed bool) bool {
	before := len(l.files)
	if l.pinInventory(ctx, dir, []string{part.name}, true) != nil {
		return false
	}
	for _, f := range l.files[before:] {
		sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err != nil || !programAccess(sd, true) {
			return false
		}
	}
	return measuredStockFile(ctx, l.files[before+1], part.digest, signed)
}

// VerifiedStockRemoval deliberately releases all file pins before the
// actual transaction. The running Full inventory is pinned separately.
func (p TrialPaths) VerifiedStockRemoval(ctx context.Context, version string) (ok bool) {
	product, _ := release.WindowsStockProduct(version)
	actual, e := LocalTrialPaths()
	if product == "" || e != nil || actual.Original != p.Original {
		return false
	}
	var lock TrialLock
	defer func() {
		if lock.Close() != nil {
			ok = false
		}
	}()
	for _, part := range stockParts(version) {
		path := filepath.Join(filepath.Dir(p.Original), part.name)
		if ctx.Err() != nil || !RegisteredPath(product, part.id, path) {
			return false
		}
		app := filepath.Ext(path) == ".exe"
		part.name = filepath.Base(path)
		if !lock.pinStockPart(ctx, filepath.Dir(path), part, app) || app && readVersion(path) != version {
			return false
		}
	}
	return ctx.Err() == nil
}

func (p TrialPaths) StockFilesAbsent(ctx context.Context, version string) bool {
	parts := stockParts(version)
	for _, part := range parts {
		if originalLocation(ctx, filepath.Join(filepath.Dir(p.Original), part.name), false) != "missing" {
			return false
		}
	}
	return len(parts) > 0 && ctx.Err() == nil
}

// PinStockBundle never reads a path from ARP, user input or the environment.
// The MSI cache is mandatory before removal. After commit the vendor may
// already have cleaned that file. Only the verified EXE can then run.
func (l *TrialLock) PinStockBundle(ctx context.Context, requireMSI bool) (string, error) {
	data, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil || l == nil || len(l.files) != 0 || !fixedPath(data) {
		return "", errTrial
	}
	root := filepath.Join(data, "Package Cache")
	dir := filepath.Join(root, release.WindowsStock1047Bundle)
	exe := stockPart{name: "tailscale-setup-1.104.7.exe", digest: release.WindowsStock1047EXE}
	if l.pinInventory(ctx, root, nil, true) != nil || !l.pinStockPart(ctx, dir, exe, true) {
		return "", errTrial
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(l.files[0].Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || !programAccess(sd, true) {
		return "", errTrial
	}
	if requireMSI {
		msi := stockPart{name: "tailscale-setup-1.104.7-amd64.msi", digest: release.WindowsStock1047MSI}
		if !l.pinStockPart(ctx, filepath.Join(root, release.WindowsStock1047Product+"v1.104.7"), msi, true) {
			return "", errTrial
		}
	}
	return filepath.Join(dir, exe.name), ctx.Err()
}
