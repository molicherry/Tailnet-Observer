package windowsfull

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// OriginalEvidence describes only the fixed local installation. No raw
// service configuration, paths, timestamps, state contents or IDs leave here.
type OriginalEvidence struct {
	Workstation  bool   `json:"windows_10_11_x64_target"`
	ServerX64    bool   `json:"windows_server_x64_target"`
	Service      string `json:"service"`
	Startup      string `json:"startup"`
	Layout       string `json:"service_layout"`
	RunningImage string `json:"running_image"`
	FileVersion  string `json:"file_version,omitempty"`
	Signature    string `json:"cached_signature"`
	StateFile    string `json:"state_file"`
	Destination  string `json:"full_directory"`
}

func originalConfig(cfg *mgr.Config, programs string) (layout, startup string) {
	if cfg == nil {
		return "unknown", "unknown"
	}
	startup = serviceStartup(cfg)
	if !fixedPath(programs) {
		return "unknown", startup
	}
	exe := filepath.Join(programs, "Tailscale", "tailscaled.exe")
	if cfg.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS || !strings.EqualFold(cfg.ServiceStartName, "LocalSystem") ||
		!strings.EqualFold(cfg.BinaryPathName, `"`+exe+`"`) {
		return "other", startup
	}
	return "standard", startup
}

func fixedPath(path string) bool {
	vol := filepath.VolumeName(path)
	return len(vol) == 2 && vol[1] == ':' && filepath.IsAbs(path) && filepath.Clean(path) == path && !strings.Contains(path[2:], ":")
}

// Check each fixed component without opening a store for data access. A
// protected directory is unknown, never equivalent to a missing store.
func originalLocation(ctx context.Context, path string, directory bool) string {
	if ctx.Err() != nil || !fixedPath(path) {
		return "unknown"
	}
	root := filepath.VolumeName(path) + `\`
	p, err := windows.UTF16PtrFromString(root)
	if err != nil || windows.GetDriveType(p) != windows.DRIVE_FIXED {
		return "unknown"
	}
	parts := strings.Split(strings.TrimPrefix(path, root), `\`)
	for i, part := range parts {
		if ctx.Err() != nil || part == "" {
			return "unknown"
		}
		root = filepath.Join(root, part)
		p, err := windows.UTF16PtrFromString(root)
		if err != nil {
			return "unknown"
		}
		var attrs windows.Win32FileAttributeData
		err = windows.GetFileAttributesEx(p, windows.GetFileExInfoStandard, (*byte)(unsafe.Pointer(&attrs)))
		if result := originalAttributes(attrs, err, directory || i != len(parts)-1); result != "present" {
			return result
		}
	}
	return "present"
}

func originalAttributes(attrs windows.Win32FileAttributeData, err error, directory bool) string {
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return "access_denied"
	}
	if errors.Is(err, windows.ERROR_PATH_NOT_FOUND) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return "missing"
	}
	if err != nil {
		return "unknown"
	}
	if attrs.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_OFFLINE|windows.FILE_ATTRIBUTE_DEVICE) != 0 {
		return "conflict"
	}
	dir := attrs.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	if dir != directory {
		return "conflict"
	}
	if !dir && attrs.FileSizeLow == 0 && attrs.FileSizeHigh == 0 {
		return "empty"
	}
	return "present"
}

// Version resources are a compatibility hint only. Never use localized
// strings or treat this evidence as proof of the publisher or state format.
func versionParts(v windows.VS_FIXEDFILEINFO) string {
	const (
		fixedSignature = 0xfeef04bd
		application    = 1
		nonRelease     = 0x01 | 0x02 | 0x08 | 0x20 // debug, prerelease, private, special
	)
	if v.Signature != fixedSignature || v.FileType != application || v.FileVersionMS>>16 == 0 ||
		v.FileFlags&nonRelease != 0 || v.FileVersionLS&0xffff != 0 {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d", v.FileVersionMS>>16, v.FileVersionMS&0xffff, v.FileVersionLS>>16)
}

func readVersion(path string) string {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 || size > 1<<20 {
		return ""
	}
	data := make([]byte, size)
	buf := unsafe.Pointer(&data[0])
	if windows.GetFileVersionInfo(path, 0, size, buf) != nil {
		return ""
	}
	var view *windows.VS_FIXEDFILEINFO
	var length uint32
	if windows.VerQueryValue(buf, `\`, unsafe.Pointer(&view), &length) != nil || view == nil ||
		length != uint32(unsafe.Sizeof(*view)) || length > size ||
		uintptr(unsafe.Pointer(view))-uintptr(buf) > uintptr(size-length) {
		return ""
	}
	result := versionParts(*view)
	runtime.KeepAlive(data)
	return result
}

func originalImage(ctx context.Context, path string, pid uint32) (version, signature, process string) {
	if pid == 0 || ctx.Err() != nil || !strings.EqualFold(filepath.Base(path), "tailscaled.exe") || originalLocation(ctx, path, false) != "present" {
		return "", "not_checked", "unknown"
	}
	// The disk image is an independent observation. Querying a service
	// process may require permissions that reading Program Files does not.
	owner, ownerErr := readProcess(pid, path)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", "not_checked", "unknown"
	}
	// Use the existing service image only. No execution, network retrieval,
	// directory search, lookup of another running client, or elevation.
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", "not_checked", "unknown"
	}
	defer func() {
		if windows.CloseHandle(h) != nil {
			version, signature, process = "", "not_checked", "unknown"
		}
	}()
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return "", "not_checked", "unknown"
	}
	version = readVersion(path)
	if ctx.Err() != nil {
		return "", "not_checked", "unknown"
	}
	signature = authenticode(name, h)
	if ctx.Err() != nil {
		return "", "not_checked", "unknown"
	}
	if errors.Is(ownerErr, windows.ERROR_ACCESS_DENIED) {
		return version, signature, "access_denied"
	}
	if ownerErr != nil {
		return version, signature, "unknown"
	}
	check, err := readProcess(pid, path)
	if err != nil || check != owner || ctx.Err() != nil {
		return "", "not_checked", "unknown"
	}
	return version, signature, "path_matched"
}

type originalInspection struct {
	programs, data string
	read           func(context.Context) (serviceReading, error)
	image          func(context.Context, string, uint32) (string, string, string)
}

func (p originalInspection) check(ctx context.Context, platform Report) (OriginalEvidence, error) {
	if err := ctx.Err(); err != nil {
		return OriginalEvidence{}, err
	}
	first, err := p.read(ctx)
	if err != nil {
		return OriginalEvidence{}, err
	}
	layout, startup := originalConfig(first.config, p.programs)
	e := OriginalEvidence{Workstation: platform.X64Baseline, ServerX64: platform.ServerX64,
		Service: first.State, Layout: layout, Startup: startup, RunningImage: "unknown", Signature: "not_checked", StateFile: "unknown", Destination: "unknown"}
	if fixedPath(p.data) {
		e.StateFile = originalLocation(ctx, filepath.Join(p.data, "Tailscale", "server-state.conf"), false)
	}
	if fixedPath(p.programs) {
		e.Destination = originalLocation(ctx, filepath.Join(p.programs, "Tailnet Observer Full"), true)
	}
	if platform.SupportsFull() && layout == "standard" && first.State == "running" && first.pid != 0 && ctx.Err() == nil {
		e.FileVersion, e.Signature, e.RunningImage = p.image(ctx, filepath.Join(p.programs, "Tailscale", "tailscaled.exe"), first.pid)
	}
	if err := ctx.Err(); err != nil {
		return OriginalEvidence{}, err
	}
	second, err := p.read(ctx)
	if err != nil {
		return OriginalEvidence{}, err
	}
	if !reflect.DeepEqual(first, second) {
		e.Service, e.Startup, e.Layout, e.RunningImage, e.FileVersion, e.Signature = "changed", "unknown", "unknown", "unknown", "", "not_checked"
	}
	if err := ctx.Err(); err != nil {
		return OriginalEvidence{}, err
	}
	return e, nil
}

// InspectOriginal is for the separate local migration CLI. It never inspects
// the contents of the original identity or opens a service control channel.
func InspectOriginal(ctx context.Context) (OriginalEvidence, error) {
	if err := ctx.Err(); err != nil {
		return OriginalEvidence{}, err
	}
	p := originalInspection{read: readService, image: originalImage}
	if dir, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFilesX64, windows.KF_FLAG_DONT_VERIFY); err == nil {
		p.programs = dir
	}
	if dir, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DONT_VERIFY); err == nil {
		p.data = dir
	}
	return p.check(ctx, inspectPlatform())
}
