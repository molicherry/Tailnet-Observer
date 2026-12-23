package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func publishExclusive(temp, path string) (bool, error) {
	from, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return false, errProfile
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, errProfile
	}
	err = windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
	return err == nil, err
}

func checkLiteDir(root string, create bool) error {
	if !localRoot(root) || filepath.Clean(root) != root || strings.ContainsAny(root, "\x00\r\n") {
		return errProfile
	}
	volume, err := windows.UTF16PtrFromString(filepath.VolumeName(root) + "\\")
	if err != nil || windows.GetDriveType(volume) != windows.DRIVE_FIXED {
		return errProfile
	}
	parent := filepath.Dir(root)
	real, err := filepath.EvalSymlinks(parent)
	if err != nil || !strings.EqualFold(real, parent) {
		return errProfile
	}
	if _, err := os.Lstat(root); os.IsNotExist(err) && create {
		if _, err := makeUserDirectory(root); err != nil {
			return errProfile
		}
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || !privatePath(root, true) || !sessionPrivate(root, user.User.Sid) {
		return errProfile
	}
	real, err = filepath.EvalSymlinks(root)
	if err != nil || !strings.EqualFold(real, root) {
		return errProfile
	}
	return nil
}

// Share mode zero makes the kernel release the single-writer lock even
// when Task Scheduler stops the process before deferred cleanup can run.
func lockLite(root string) (*os.File, error) {
	path := filepath.Join(root, "lite.lock")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, errProfile
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, errors.New("cannot lock Lite profile, check for another instance")
	}
	return os.NewFile(uintptr(h), path), nil
}

type protectedCredentials struct {
	Writer, Reader []byte
}

func protectWriter(data []byte, root string, seal bool) ([]byte, error) {
	return dpapi(data, root, "collector-writer", seal)
}

func protectReceiver(data []byte, root string, seal bool) ([]byte, error) {
	return dpapi(data, root, "receiver-selection-v1", seal)
}
func replaceReceiver(src, dst string) error {
	from, e1 := windows.UTF16PtrFromString(src)
	to, e2 := windows.UTF16PtrFromString(dst)
	if e1 != nil || e2 != nil {
		return errProfile
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
func syncReceiverDir(string) error { return nil } // write-through renames above

func loadPairedReceiver(ctx context.Context, dir string) (receiverProfile, error) {
	w, err := loadCredential(ctx, dir, "writer")
	if err != nil {
		return receiverProfile{}, err
	}
	r, err := loadCredential(ctx, dir, "reader")
	if err != nil || w.Namespace != r.Namespace || w.AgentID != r.AgentID || w.ServerIP != r.ServerIP ||
		w.LocalIP != r.LocalIP || w.Token == r.Token {
		return receiverProfile{}, errProfile
	}
	return receiverProfile{writer: w, reader: r}, nil
}

func checkWriterFile(path string) error {
	if !privatePath(path, false) {
		return errProfile
	}
	return nil
}

// DPAPI without LOCAL_MACHINE restricts decryption to the interactive
// account. Bind both the role and the directory as additional entropy.
func dpapi(data []byte, root, role string, seal bool) ([]byte, error) {
	if len(data) == 0 || len(data) > 32<<10 {
		return nil, errProfile
	}
	scope := []byte("Tailnet Observer Lite v1/" + role + "/" + strings.ToLower(root))
	salt := windows.DataBlob{Size: uint32(len(scope)), Data: &scope[0]}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, &salt, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &salt, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil || out.Data == nil {
		return nil, errProfile
	}
	buf := unsafe.Slice(out.Data, out.Size)
	result := append([]byte(nil), buf...)
	clear(buf)
	if _, err := windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data)))); err != nil {
		clear(result)
		return nil, errProfile
	}
	return result, nil
}

func saveCredentials(ctx context.Context, root string, p fieldPair) error {
	protect := func(role string) ([]byte, error) {
		c := p.credential(role)
		if !c.valid(role) {
			return nil, errProfile
		}
		raw, err := json.Marshal(c)
		if err != nil {
			return nil, errProfile
		}
		defer clear(raw)
		return dpapi(raw, root, role, true)
	}
	w, err := protect("writer")
	if err != nil {
		return err
	}
	r, err := protect("reader")
	if err != nil {
		return err
	}
	sealed, err := json.Marshal(protectedCredentials{Writer: w, Reader: r})
	if err != nil {
		return errProfile
	}
	return publishPrivate(ctx, filepath.Join(root, "profile.dpapi"), sealed)
}

func loadCredential(ctx context.Context, root, role string) (liteCredential, error) {
	if _, err := os.Lstat(filepath.Join(root, writerFile)); !errors.Is(err, os.ErrNotExist) {
		return liteCredential{}, errProfile
	}
	var sealed protectedCredentials
	data, err := readPrivate(ctx, filepath.Join(root, "profile.dpapi"))
	if err != nil || json.Unmarshal(data, &sealed) != nil {
		return liteCredential{}, errProfile
	}
	payload := sealed.Writer
	if role == "reader" {
		payload = sealed.Reader
	}
	raw, err := dpapi(payload, root, role, false)
	if err != nil {
		return liteCredential{}, errProfile
	}
	defer clear(raw)
	var c liteCredential
	if json.Unmarshal(raw, &c) != nil || !c.valid(role) {
		return liteCredential{}, errProfile
	}
	return c, nil
}
