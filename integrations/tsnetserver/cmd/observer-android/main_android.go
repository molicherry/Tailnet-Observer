//go:build android && observer_full && cgo

// Command observer-android is loaded only inside the Full Android application.
package main

/*
#include <stdlib.h>
int observerProtect(int fd);
*/
import "C"

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"runtime/debug"
	"sync"
	"unsafe"

	"github.com/molicherry/Tailnet-Observer/integrations/tsnetserver/androidfull"
	"github.com/molicherry/Tailnet-Observer/internal/buildversion"
	"github.com/molicherry/Tailnet-Observer/internal/joinkey"
)

var (
	worker sync.Mutex
	client *androidfull.Client
)

func init() {
	log.SetOutput(io.Discard)
	debug.SetTraceback("none")
	androidfull.Configure(func(fd int) bool { return C.observerProtect(C.int(fd)) == 1 })
}
func main() {}

type command struct {
	Action, Value string
	ID            uint64
	Link          json.RawMessage
}

func handle(data []byte, fd int) string {
	worker.Lock()
	defer worker.Unlock()
	var cmd command
	malformed := json.Unmarshal(data, &cmd) != nil
	if fd >= 0 {
		if !malformed && cmd.Action == "file" && client != nil {
			if client.Transfer(cmd.Value, os.NewFile(uintptr(fd), "document")) != nil {
				return "failed"
			}
			return "ok"
		}
		f := androidfull.AcceptFD(fd)
		if f == nil {
			return "failed"
		}
		if malformed || cmd.Action != "attach" || client == nil {
			if f.Close() != nil {
				return "failed"
			}
			return "invalid"
		}
		if client.Attach(cmd.ID, f) != nil {
			return "failed"
		}
		return "ok"
	}
	if malformed {
		return "invalid"
	}
	switch cmd.Action {
	case "version":
		return buildversion.Current
	case "open":
		if client != nil {
			return "busy"
		}
		online := androidfull.UpdateLink(cmd.Link)
		if !online {
			return "offline"
		}
		c, err := androidfull.OpenWithDocuments(context.Background(), cmd.Value, documents{})
		if err != nil {
			return "failed"
		}
		client = c
		c.LinkChanged(true)
		return "ok"
	case "close":
		if client != nil {
			err := client.Close()
			client = nil
			if err != nil {
				return "failed"
			}
		}
		return "ok"
	}
	if client == nil {
		return "closed"
	}
	switch cmd.Action {
	case "link":
		client.LinkChanged(androidfull.UpdateLink(cmd.Link))
	case "view":
		data, err := json.Marshal(client.Refresh())
		if err != nil {
			return "failed"
		}
		return string(data)
	case "tools":
		data, err := json.Marshal(client.Tools())
		if err != nil {
			return "failed"
		}
		return string(data)
	case "login":
		return client.LoginPage(cmd.Value)
	case "loginOpened":
		if !client.LoginOpened(cmd.Value) {
			return "stale"
		}
	case "control":
		if client.Control(cmd.Value) != nil {
			return "failed"
		}
	case "logout":
		if client.Logout() != nil {
			return "failed"
		}
	case "report":
		if client.StartReport(cmd.Value) != nil {
			return "failed"
		}
	case "pause":
		if client.StopReport() != nil {
			return "failed"
		}
	default:
		return "invalid"
	}
	return "ok"
}

//export observerCall
func observerCall(data unsafe.Pointer, size, fd C.int) *C.char {
	return C.CString(handle(C.GoBytes(data, size), int(fd)))
}

//export observerEnroll
func observerEnroll(session unsafe.Pointer, n C.int, data unsafe.Pointer, size C.int) C.int {
	if session == nil || data == nil || n <= 0 || n > 64 || size <= 0 || size > joinkey.Limit {
		return 0
	}
	input := C.GoBytes(data, size)
	defer clear(input)
	worker.Lock()
	defer worker.Unlock()
	if client == nil || client.SubmitKey(string(C.GoBytes(session, n)), input) != nil {
		return 0
	}
	return 1
}
