package windowsfull

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// CheckPackageDriver verifies a local build directory supplied by the
// Windows x64 packager. This is never a request from a remote caller.
func CheckPackageDriver(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(dir) || len(filepath.VolumeName(dir)) != 2 || filepath.Clean(dir) != dir {
		return errors.New("invalid driver directory")
	}
	d, s, err := inspectDriver(ctx, dir, "amd64")
	if err != nil {
		return err
	}
	return packageDriverResult(d, s)
}

// A missing revocation record and a mismatched binary require different
// investigation. Only a matching pin and verified cached trust can pass.
func packageDriverResult(digest, signature string) error {
	if digest != "match" {
		return errors.New("pinned driver unavailable or mismatched")
	}
	switch signature {
	case "verified_cached":
		return nil
	case "revocation_unknown":
		return errors.New("driver revocation status unknown in local cache")
	case "untrusted":
		return errors.New("driver signature untrusted by local Windows policy")
	default:
		return errors.New("driver cached Authenticode check unavailable")
	}
}

// inspectDriver limits trust evaluation to the exact pinned release. Keep
// the handle open without write/delete sharing through hashing and WinTrust.
// No path search, DLL loading, user prompts or network retrieval.
func inspectDriver(ctx context.Context, dir, arch string) (digest, signature string, err error) {
	pin := wintun[arch]
	digest, err = inspectDLL(ctx, dir, pin)
	if err != nil || digest != "match" {
		return digest, "not_checked", err
	}
	return verifyPinned(ctx, dir, pin)
}

func verifyPinned(ctx context.Context, dir string, pin dllPin) (digest, signature string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(dir) || !strings.EqualFold(real, dir) || len(filepath.VolumeName(dir)) != 2 {
		return "unreadable", "not_checked", nil
	}
	file := filepath.Join(dir, "wintun.dll")
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return "unreadable", "not_checked", nil
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "unreadable", "not_checked", nil
	}
	f := os.NewFile(uintptr(h), file)
	defer func() {
		if f.Close() != nil {
			err = errors.Join(err, errors.New("driver inspection close failed"))
		}
	}()
	var info windows.ByHandleFileInformation
	fi, statErr := f.Stat()
	if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		statErr != nil || !fi.Mode().IsRegular() {
		return "unreadable", "not_checked", nil
	}
	if fi.Size() != pin.size || pin.size <= 0 {
		return "mismatch", "not_checked", nil
	}
	sum := sha256.New()
	n, readErr := io.Copy(sum, io.LimitReader(f, pin.size+1))
	if readErr != nil {
		return "unreadable", "not_checked", nil
	}
	if n != pin.size || hex.EncodeToString(sum.Sum(nil)) != pin.digest {
		return "mismatch", "not_checked", nil
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "unreadable", "not_checked", nil
	}
	signature = authenticode(name, h)
	runtime.KeepAlive(f)
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	return "match", signature, nil
}

func authenticode(name *uint16, h windows.Handle) string {
	info := windows.WinTrustFileInfo{Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: name, File: h}
	data := windows.WinTrustData{
		Size: uint32(unsafe.Sizeof(windows.WinTrustData{})), UIChoice: windows.WTD_UI_NONE, UnionChoice: windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&info),
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
		RevocationChecks:                windows.WTD_REVOKE_WHOLECHAIN,
		ProvFlags:                       windows.WTD_CACHE_ONLY_URL_RETRIEVAL | windows.WTD_DISABLE_MD2_MD4 | windows.WTD_REVOCATION_CHECK_CHAIN_EXCLUDE_ROOT,
	}
	result := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	if windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data) != nil {
		return "verification_error"
	}
	return signatureResult(result)
}

func signatureResult(result error) string {
	if result == nil {
		return "verified_cached"
	}
	var code syscall.Errno
	if errors.As(result, &code) {
		switch windows.Handle(code) {
		case windows.CERT_E_REVOCATION_FAILURE, windows.CRYPT_E_NO_REVOCATION_CHECK, windows.CRYPT_E_REVOCATION_OFFLINE:
			return "revocation_unknown"
		}
	}
	return "untrusted"
}
