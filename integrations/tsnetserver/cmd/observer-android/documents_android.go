//go:build android && observer_full && cgo

package main

/*
int observerDocument(void *data, int size, void *out, int capacity);
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/androidfull"
)

type documents struct{}

func (documents) Query(ctx context.Context, r androidfull.DocumentRequest) ([]androidfull.Document, error) {
	input, err := json.Marshal(r)
	if err != nil || ctx.Err() != nil {
		return nil, os.ErrPermission
	}
	output := make([]byte, 256<<10)
	n := C.observerDocument(unsafe.Pointer(&input[0]), C.int(len(input)), unsafe.Pointer(&output[0]), C.int(len(output)))
	if n <= 0 || int(n) > len(output) || ctx.Err() != nil {
		return nil, os.ErrPermission
	}
	var rows []androidfull.Document
	if json.Unmarshal(output[:n], &rows) != nil {
		return nil, os.ErrPermission
	}
	if r.Op == "stat" && len(rows) == 0 {
		return nil, os.ErrNotExist
	}
	return rows, nil
}
func (documents) Open(ctx context.Context, r androidfull.DocumentRequest) (*os.File, error) {
	input, err := json.Marshal(r)
	if err != nil || ctx.Err() != nil {
		return nil, os.ErrPermission
	}
	fd := C.observerDocument(unsafe.Pointer(&input[0]), C.int(len(input)), nil, 0)
	if fd < 0 {
		return nil, os.ErrPermission
	}
	f := os.NewFile(uintptr(fd), "document")
	if ctx.Err() != nil {
		return nil, errors.Join(ctx.Err(), f.Close())
	}
	return f, nil
}
