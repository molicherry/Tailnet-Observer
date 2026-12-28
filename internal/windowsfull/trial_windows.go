package windowsfull

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"golang.org/x/sys/windows"
)

const (
	TrialName       = "Tailnet Observer Full (development)"
	RecoveryService = "TailnetObserverRecovery"
)

var errTrial = errors.New("unverified Windows trial installation")

// TrialPaths is derived solely from the OS known folders. It never consumes
// environment variables, a manifest destination or a command-line path.
type TrialPaths struct {
	Original, OriginalState       string
	FullDir, ProfileRoot, Profile string
	Recovery, Private             string
}

func LocalTrialPaths() (TrialPaths, error) {
	if !inspectPlatform().SupportsFull() {
		return TrialPaths{}, errTrial
	}
	programs, e1 := windows.KnownFolderPath(windows.FOLDERID_ProgramFilesX64, 0)
	data, e2 := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if e1 != nil || e2 != nil || !fixedPath(programs) || !fixedPath(data) {
		return TrialPaths{}, errTrial
	}
	return TrialPaths{
		Original:      filepath.Join(programs, "Tailscale", "tailscaled.exe"),
		OriginalState: filepath.Join(data, "Tailscale", "server-state.conf"),
		FullDir:       filepath.Join(programs, "Tailnet Observer Full"),
		ProfileRoot:   filepath.Join(data, "Tailnet Observer Full"),
		Profile:       filepath.Join(data, "Tailnet Observer Full", "VPN"),
		Recovery:      filepath.Join(programs, "Tailnet Observer Recovery", "observer-migrate.exe"),
		Private:       filepath.Join(data, "Tailnet Observer Recovery"),
	}, nil
}

func TrialLocation(ctx context.Context, path string, directory bool) string {
	return originalLocation(ctx, path, directory)
}

func (p TrialPaths) Core(full bool) string {
	if full {
		return filepath.Join(p.FullDir, "tailscaled.exe")
	}
	return p.Original
}

// RunningOriginal binds a read-only probe to the standard running service
// and its actual process. The caller pins and authenticates the stock image.
func (p TrialPaths) RunningOriginal(ctx context.Context) (Installation, error) {
	before, err := readService(ctx)
	if err != nil || before.State != "running" || before.pid == 0 {
		return Installation{}, errTrial
	}
	layout, startup := originalConfig(before.config, filepath.Dir(filepath.Dir(p.Original)))
	if layout != "standard" || startup != "manual" && startup != "automatic" {
		return Installation{}, errTrial
	}
	owner, _, err := p.Processes(ctx, before.pid, false)
	if err != nil {
		return Installation{}, errTrial
	}
	after, err := readService(ctx)
	nextLayout, nextStartup := originalConfig(after.config, filepath.Dir(filepath.Dir(p.Original)))
	if err != nil || after.State != before.State || after.pid != before.pid || nextLayout != layout || nextStartup != startup || ctx.Err() != nil {
		return Installation{}, errTrial
	}
	return owner, nil
}

var trialPayload = []string{
	"tailscaled.exe", "tailscale.exe", "observer-agent-full.exe", "Observer-Desktop.exe", "observer-doctor.exe",
	"wintun.dll", "Wintun-LICENSE.txt", "BUILD.txt", "Desktop-Notices.txt", "Go-LICENSE.txt",
	"Tailscale-LICENSE.txt", "Tailscale-Notices.md", "Tailscale-PATENTS.txt", "Tailscale-Windows.md", "Wails-LICENSE.txt",
}

func trialInventory(files map[string][sha256.Size]byte) (string, error) {
	if len(files) != len(trialPayload) {
		return "", errTrial
	}
	h := sha256.New()
	for _, name := range trialPayload {
		sum, ok := files[name]
		if !ok {
			return "", errTrial
		}
		if _, err := h.Write(sum[:]); err != nil {
			return "", errTrial
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// TrialLock pins the programs and parent directories across verification,
// the SCM transition and its postcondition. It never pins the live store.
type TrialLock struct {
	files          []*os.File
	original, full string
}

func (l *TrialLock) Close() error {
	var err error
	for i := len(l.files) - 1; i >= 0; i-- {
		err = errors.Join(err, l.files[i].Close())
	}
	*l = TrialLock{}
	return err
}

func (l *TrialLock) pin(ctx context.Context, dir string, names []string) error {
	return l.pinInventory(ctx, dir, names, false)
}

func (l *TrialLock) pinFull(ctx context.Context, dir string) error {
	return l.pinInventory(ctx, dir, OwnershipFiles(), true)
}

func (l *TrialLock) pinInventory(ctx context.Context, dir string, names []string, readSecurity bool) error {
	if originalLocation(ctx, dir, true) != "present" {
		return errTrial
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return errTrial
	}
	// Attribute-only handles do not reliably participate in Windows share
	// checks. Request directory read access so a concurrent rename cannot
	// move an otherwise empty vault out from under the lock.
	access := uint32(windows.FILE_LIST_DIRECTORY | windows.FILE_READ_ATTRIBUTES)
	if readSecurity {
		// ProtectedFull reads the owner and DACL from this exact handle.
		// File handles already include READ_CONTROL via GENERIC_READ.
		access |= windows.READ_CONTROL
	}
	h, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return errTrial
	}
	l.files = append(l.files, os.NewFile(uintptr(h), dir))
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY {
		return errTrial
	}
	for _, base := range names {
		path := filepath.Join(dir, base)
		if originalLocation(ctx, path, false) != "present" {
			return errTrial
		}
		f, err := openTrialFile(path)
		if err != nil {
			return err
		}
		l.files = append(l.files, f)
	}
	return ctx.Err()
}

func (l *TrialLock) PinOriginal(ctx context.Context, p TrialPaths) error {
	if l == nil {
		return errTrial
	}
	if l.original == "" {
		if err := l.pin(ctx, filepath.Dir(p.Original), []string{"tailscaled.exe"}); err != nil {
			return err
		}
		l.original = filepath.Join(filepath.Dir(p.Original), "tailscaled.exe")
	}
	if l.original != p.Original {
		return errTrial
	}
	return ctx.Err()
}

// PinOwnershipPackage protects the single freshly staged MSI and its
// directory while the launcher compares it with the signed payload.
func (l *TrialLock) PinOwnershipPackage(ctx context.Context, dir string, admin *windows.SID) error {
	if l == nil || !TrialDirectory(ctx, admin, dir, false) {
		return errTrial
	}
	if e := l.pin(ctx, dir, []string{release.WindowsOwnerMSI}); e != nil {
		return e
	}
	if !TrialDirectory(ctx, admin, dir, false) {
		return errTrial
	}
	return ctx.Err()
}

// Require the dedicated tag in addition to signed bytes. A signed clean
// installer is never eligible to open the original identity store.
func (l *TrialLock) VerifyTrial(ctx context.Context, p TrialPaths, key ed25519.PublicKey) (string, error) {
	measurement, _, err := l.verify(ctx, p, key, release.WindowsMigration, release.WindowsTrialTags)
	return measurement, err
}

// VerifyPreservedTrial also pins the daemon digest for the local handoff.
// Neither a fresh-identity build nor a signed installer can open that store.
func (l *TrialLock) VerifyPreservedTrial(ctx context.Context, p TrialPaths, key ed25519.PublicKey) (measurement, daemon string, err error) {
	return l.verify(ctx, p, key, release.WindowsPreserve, release.WindowsPreserveTags)
}

func (l *TrialLock) verify(ctx context.Context, p TrialPaths, key ed25519.PublicKey, target, tags string) (string, string, error) {
	if l == nil || len(key) != ed25519.PublicKeySize || originalLocation(ctx, p.FullDir, true) != "present" {
		return "", "", errTrial
	}
	if l.full == "" {
		if err := l.pinFull(ctx, p.FullDir); err != nil {
			return "", "", errTrial
		}
		l.full = p.FullDir
	}
	if l.full != p.FullDir {
		return "", "", errTrial
	}
	files, err := release.VerifiedFiles(ctx, p.FullDir, release.Target{Version: target, Arch: "amd64"}, key)
	if err != nil {
		return "", "", errTrial
	}
	measurement, err := trialInventory(files)
	if err != nil {
		return "", "", errTrial
	}
	record, err := release.BuildRecord(ctx, p.FullDir, files["BUILD.txt"])
	toolchain := release.WindowsBuildToolchain(record, target)
	if err != nil || toolchain == "" {
		return "", "", errTrial
	}
	info, err := buildinfo.ReadFile(p.Core(true))
	if err != nil || !kitBuild(info, "tailscale.com/cmd/tailscaled", tags) || info.GoVersion != toolchain || CheckPackageDriver(ctx, p.FullDir) != nil || ctx.Err() != nil {
		return "", "", errTrial
	}
	daemon := files["tailscaled.exe"]
	return measurement, hex.EncodeToString(daemon[:]), nil
}

// Deny delete/write sharing while verifying a fixed image or a store.
func openTrialFile(path string) (*os.File, error) {
	return openStateHandle(path, windows.FILE_SHARE_READ)
}

func openStateHandle(path string, share uint32) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, errTrial
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, errTrial
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_OFFLINE|windows.FILE_ATTRIBUTE_DEVICE) != 0 {
		return nil, errors.Join(errTrial, windows.CloseHandle(h))
	}
	return os.NewFile(uintptr(h), path), nil
}

func (p TrialPaths) OriginalFile(ctx context.Context) (*os.File, error) {
	if originalLocation(ctx, p.OriginalState, false) != "present" {
		return nil, errTrial
	}
	return openTrialFile(p.OriginalState)
}

// SharedStateFile observes one immutable snapshot. Allow a concurrent
// atomic replacement, but never in-place writes to the opened handle.
func (p TrialPaths) SharedStateFile(ctx context.Context) (*os.File, error) {
	if originalLocation(ctx, p.OriginalState, false) != "present" {
		return nil, errTrial
	}
	return openStateHandle(p.OriginalState, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE)
}

// Keep one handle across version, cached trust and content measurements.
func (p TrialPaths) VerifyOriginal(ctx context.Context) (version, digest string, err error) {
	return verifyOriginalImage(ctx, p.Original)
}

// VerifiedStockRemoval checks the specific original service and the GUI
// image invoked by the stock MSI during driver removal. Do not keep those
// files locked across removal or attempt to run either program here.
func (p TrialPaths) VerifiedStockRemoval(ctx context.Context) bool {
	actual, e := LocalTrialPaths()
	if e != nil || actual.Original != p.Original {
		return false
	}
	v, hash, e := p.VerifyOriginal(ctx)
	if e != nil || v != release.WindowsCoreBase || hash != release.WindowsStock1066Service {
		return false
	}
	gui := filepath.Join(filepath.Dir(p.Original), "tailscale-ipn.exe")
	v, hash, e = verifyOriginalImage(ctx, gui)
	return e == nil && v == release.WindowsCoreBase && hash == release.WindowsStock1066GUI && ctx.Err() == nil
}

func verifyOriginalImage(ctx context.Context, image string) (version, digest string, err error) {
	if originalLocation(ctx, image, false) != "present" {
		return "", "", errTrial
	}
	f, err := openTrialFile(image)
	if err != nil {
		return "", "", errTrial
	}
	defer func() {
		if f.Close() != nil {
			version, digest, err = "", "", errTrial
		}
	}()
	name, err := windows.UTF16PtrFromString(image)
	if err != nil || authenticode(name, windows.Handle(f.Fd())) != "verified_cached" {
		return "", "", errTrial
	}
	version = readVersion(image)
	if version == "" {
		return "", "", errTrial
	}
	h := sha256.New()
	buf := make([]byte, 128<<10)
	for total := 0; ; {
		if ctx.Err() != nil {
			return "", "", errTrial
		}
		n, e := f.Read(buf)
		total += n
		if total > 256<<20 {
			return "", "", errTrial
		}
		if _, err := h.Write(buf[:n]); err != nil {
			return "", "", errTrial
		}
		if e == io.EOF && total > 0 {
			break
		}
		if e != nil || n == 0 {
			return "", "", errTrial
		}
	}
	return version, hex.EncodeToString(h.Sum(nil)), nil
}

// Only the fixed Windows service and its paired subprocess may be present.
// Treat a third core, a remaining child, or an ambiguous snapshot as busy.
func (p TrialPaths) Processes(ctx context.Context, pid uint32, full bool) (Installation, string, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return Installation{}, "", errTrial
	}
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var child uint32
	seen := false
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if ctx.Err() != nil {
			err = ctx.Err()
			break
		}
		name := windows.UTF16ToString(entry.ExeFile[:])
		if !strings.EqualFold(name, "tailscaled.exe") {
			continue
		}
		switch {
		case pid == 0:
			err = errTrial
		case entry.ProcessID == pid:
			seen = true
		case child == 0 && entry.ParentProcessID == pid:
			child = entry.ProcessID
		default:
			err = errTrial
		}
		if err != nil {
			break
		}
	}
	if windows.CloseHandle(snapshot) != nil || !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return Installation{}, "", errTrial
	}
	if pid == 0 {
		return Installation{}, "", nil
	}
	if !seen || child == 0 {
		return Installation{}, "", errTrial
	}
	path := p.Core(full)
	owner, e1 := readProcess(pid, path)
	peer, e2 := readProcess(child, path)
	instance := Installation{image: path, pid: pid, created: owner.started}
	if e1 != nil || e2 != nil || !instance.matches(child, owner, peer) || ctx.Err() != nil {
		return Installation{}, "", errTrial
	}
	return instance, invocation(pid, owner, child, peer), nil
}

func invocation(pid uint32, owner processIdentity, child uint32, peer processIdentity) string {
	b := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%d", pid, owner.started.Nanoseconds(), child, peer.started.Nanoseconds())))
	return hex.EncodeToString(b[:16])
}

func (p TrialPaths) RecoveryInstance(ctx context.Context, pid uint32) (string, error) {
	if pid == 0 || originalLocation(ctx, p.Recovery, false) != "present" {
		return "", errTrial
	}
	owner, err := readProcess(pid, p.Recovery)
	if err != nil {
		return "", errTrial
	}
	return invocation(pid, owner, 0, processIdentity{}), nil
}
