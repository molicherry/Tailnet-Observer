package windowsfull

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"fmt"
	"github.com/molicherry/Tailnet-Observer/internal/release"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// These are the sorted 15-file inventories from the independently verified
// development x64 MSIs. The identical ProductVersion is not an identity.
const (
	CleanFirst                    = "2590df48021a05ffad397e0f1cc7c19f048a7e3f97f5e995924ef845d5c131fa"
	CleanDesktop                  = "6663f28dbc8671ce35fdc1a048dc9a6696c9136e30d271adfc4fa70ef1fbcde9"
	CleanQuality                  = "a9dd0c9ad381fb1a9c7b538f4cbee4a18daf85a47d5f8735a254e19d43421987"
	CleanQualityMSI               = "247f35703a4b49dd75ed27683d4d8b19f997654668893851202be0db811a8849"
	CleanPath                     = "b6f53e8a519ea20cf68ec1e346bb75d9e7d7e911f5374138d7a6ce920014a5a8"
	CleanPathMSI                  = "d73722d110fbac03dc9e631601de938dddd206aae9c43550985e8262d2acaaba"
	Clean25d                      = "5b6e1514398fe877fc43604f8f873e6dbac57352da4c262e1cc6e1d38815b25c"
	Clean25dMSI                   = "91d0d9cb59076d30336e95d6dbf22e9238a486dccf7630f1a00bb65609b5b7c3"
	Release25dMaintenanceManifest = "7179b481fbc4789350b334bd2976ac120e8002d2436fa1b7d3063497ffd94c90"
	ManagedPathFull               = release.ManagedPathFull
	PathMaintenanceManifest       = "31c892cc5802472169268c05eb68e44020b3f2242fbe83958e4c0306c4d3190e"
	ManagedQualityFull            = release.ManagedQualityFull
	MaintenanceService            = "TailnetObserverMaintenance"
	MaintenancePending            = "managed-update.pending"
	QualityCommitted              = "quality-update.committed"
	PathCommitted                 = "path-update.committed"
	Release25dCommitted           = "25d-update.committed"
	MaintenanceCommitted          = "25h-update.committed"
	MaintenanceMark               = release.MaintenanceMark
)

func (p TrialPaths) QualityMaintenance() TrialPaths {
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), "Tailnet Observer Maintenance", "observer-migrate.exe")
	return p
}
func (p TrialPaths) QualityMaintenanceVault() string {
	return filepath.Join(filepath.Dir(p.Private), "Tailnet Observer Maintenance")
}
func (p TrialPaths) PathMaintenance() TrialPaths {
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), "Tailnet Observer Maintenance 25c", "observer-migrate.exe")
	return p
}
func (p TrialPaths) PathMaintenanceVault() string {
	return filepath.Join(filepath.Dir(p.Private), "Tailnet Observer Maintenance 25c")
}

func (p TrialPaths) Release25dMaintenance() TrialPaths {
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), "Tailnet Observer Maintenance 25d", "observer-migrate.exe")
	return p
}
func (p TrialPaths) Release25dMaintenanceVault() string {
	return filepath.Join(filepath.Dir(p.Private), "Tailnet Observer Maintenance 25d")
}

// Keep the previous binary for its pending transactions. Both revisions
// operate on the same signed target, writer lock and protected receipts.
func (p TrialPaths) CollectorMaintenance() TrialPaths {
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), "Tailnet Observer Maintenance 25h", "observer-migrate.exe")
	return p
}

func (p TrialPaths) Maintenance() TrialPaths {
	p.Recovery = filepath.Join(filepath.Dir(p.FullDir), "Tailnet Observer Maintenance 25h R2", "observer-migrate.exe")
	return p
}
func (p TrialPaths) MaintenanceVault() string {
	return filepath.Join(filepath.Dir(p.Private), "Tailnet Observer Maintenance 25h")
}

func CleanFiles() []string { return slices.Clone(trialPayload) }

func CleanSource(id string) bool {
	return id == Clean25d || EarlierClean(id, Clean25d)
}

func EarlierClean(source, target string) bool {
	switch target {
	case CleanQuality:
		return source == CleanFirst || source == CleanDesktop
	case CleanPath:
		return source == CleanQuality || EarlierClean(source, CleanQuality)
	case Clean25d:
		return source == CleanPath || EarlierClean(source, CleanPath)
	}
	return false
}

func validCleanToolchain(id, target, toolchain string) bool {
	switch {
	case EarlierClean(id, Clean25d):
		return toolchain == release.WindowsLegacyGo
	case id == Clean25d || (id != "" && id == target):
		return toolchain == release.WindowsGo
	default:
		return false
	}
}

// CleanInventory covers every file, including notices and BUILD.txt, with
// exact file names. It does not establish trust on its own.
func CleanInventory(ctx context.Context, dir fs.FS) (id, kit, daemon string, err error) {
	files, e := fs.ReadDir(dir, ".")
	if e != nil || len(files) != len(trialPayload) {
		return "", "", "", errTrial
	}
	names := CleanFiles()
	slices.Sort(names)
	hashes := make(map[string][sha256.Size]byte, len(names))
	h := sha256.New()
	for i, name := range names {
		if files[i].Name() != name || files[i].Type() != 0 {
			return "", "", "", errTrial
		}
		sum, e := desktopDigest(ctx, dir, name)
		if e != nil {
			return "", "", "", errTrial
		}
		hashes[name] = sum
		if _, e = fmt.Fprintf(h, "%x  %s\n", sum, name); e != nil {
			return "", "", "", errTrial
		}
	}
	measure, e := trialInventory(hashes)
	if e != nil || ctx.Err() != nil {
		return "", "", "", errTrial
	}
	d := hashes["tailscaled.exe"]
	return hex.EncodeToString(h.Sum(nil)), measure, hex.EncodeToString(d[:]), nil
}

// VerifyClean holds a non-writable pin on the complete MSI installation.
// ACL checks are done against these same handles before an elevated switch.
// The caller supplies the current inventory pin from the independent
// installation/maintenance program. The measured image must not contain
// its own expected digest.
func (l *TrialLock) VerifyClean(ctx context.Context, p TrialPaths, target string) (id, kit, daemon string, err error) {
	if l == nil || len(l.files) != 0 || l.pinInventory(ctx, p.FullDir, trialPayload, true) != nil {
		return "", "", "", errTrial
	}
	l.full = p.FullDir
	if !l.protectedFiles(len(trialPayload), true) {
		return "", "", "", errTrial
	}
	id, kit, daemon, err = CleanInventory(ctx, os.DirFS(p.FullDir))
	if err != nil || (!CleanSource(id) && (id == "" || id != target)) {
		return "", "", "", errTrial
	}
	// The inventory above includes BUILD.txt, held with the same no-write
	// pins as the daemon. 25d is a source built with the current compiler.
	digest, e := desktopDigest(ctx, os.DirFS(p.FullDir), "BUILD.txt")
	if e != nil {
		return "", "", "", errTrial
	}
	record, e := release.BuildRecord(ctx, p.FullDir, digest)
	toolchain := release.WindowsBuildToolchain(record, release.WindowsDevelopment)
	if e != nil || !validCleanToolchain(id, target, toolchain) {
		return "", "", "", errTrial
	}
	info, e := buildinfo.ReadFile(p.Core(true))
	if e != nil || info.GoVersion != toolchain || !kitBuild(info, "tailscale.com/cmd/tailscaled", "ts_omit_logtail,observer_full") || CheckPackageDriver(ctx, p.FullDir) != nil || ctx.Err() != nil {
		return "", "", "", errTrial
	}
	return id, kit, daemon, nil
}
