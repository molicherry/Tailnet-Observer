package embedded

import (
	"strings"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"golang.org/x/sys/windows"
)

// User-scoped DPAPI only. Additional entropy prevents moving the file to a
// different profile, app directory, ticket or backup destination.
func protectMachine(data []byte, dir, scope string, seal bool) ([]byte, error) {
	if len(data) == 0 || len(data) > maxMachineFile {
		return nil, ingest.ErrEmbeddedBinding
	}
	salt := []byte(scope + strings.ToLower(dir))
	entropy := windows.DataBlob{Size: uint32(len(salt)), Data: &salt[0]}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if seal {
		err = windows.CryptProtectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil || out.Data == nil {
		return nil, ingest.ErrEmbeddedBinding
	}
	buf := unsafe.Slice(out.Data, out.Size)
	result := append([]byte(nil), buf...)
	clear(buf)
	if _, err := windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data)))); err != nil {
		clear(result)
		return nil, ingest.ErrEmbeddedBinding
	}
	return result, nil
}
