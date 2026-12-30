package windowsfull

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The interactive user can query SCM even when Windows denies both
// SYNCHRONIZE and PROCESS_QUERY_LIMITED_INFORMATION on LocalSystem. Use
// the kernel's service-process metadata in that case. No debug rights,
// process memory, token access or ACL changes. Only the installed desktop
// and its authenticated read-only collector use this proof, never migration.
type servicePair struct{ owner, peer processIdentity }

func processPair(buf []byte, owner, peer uint32) (servicePair, bool) {
	var zero, out servicePair
	if owner == 0 || peer == 0 {
		return zero, false
	}
	const size = int(unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{}))
	for len(buf) >= size {
		if uintptr(unsafe.Pointer(&buf[0]))%unsafe.Alignof(windows.SYSTEM_PROCESS_INFORMATION{}) != 0 {
			return zero, false
		}
		p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&buf[0]))
		if p.UniqueProcessID == uintptr(owner) || p.UniqueProcessID == uintptr(peer) {
			// Both the supervisor and the holder of the protected service
			// pipe must belong to Session 0. A terminated process can remain
			// in the system table while an unrelated handle is still open.
			if p.SessionID != 0 || p.CreateTime <= 0 || p.NumberOfThreads == 0 || p.HandleCount == 0 || p.InheritedFromUniqueProcessID == 0 {
				return zero, false
			}
			item := processIdentity{parent: p.InheritedFromUniqueProcessID, started: windows.Filetime{LowDateTime: uint32(p.CreateTime), HighDateTime: uint32(p.CreateTime >> 32)}}
			if p.UniqueProcessID == uintptr(owner) {
				if out.owner != (processIdentity{}) {
					return zero, false
				}
				out.owner = item
			}
			if p.UniqueProcessID == uintptr(peer) {
				if out.peer != (processIdentity{}) {
					return zero, false
				}
				out.peer = item
			}
		}
		if p.NextEntryOffset == 0 {
			if out.owner == (processIdentity{}) || out.peer == (processIdentity{}) || !isProcessPair(owner, peer, out.owner, out.peer) {
				return zero, false
			}
			return out, true
		}
		next := int(p.NextEntryOffset)
		if next < size || next > len(buf)-size || next%int(unsafe.Alignof(*p)) != 0 {
			return zero, false
		}
		buf = buf[next:]
	}
	return zero, false
}

const maxServiceSnapshot = 16 << 20

// Reuse only cleared scratch buffers between requests. Never
// cache process identities across calls or keep an OS snapshot for reporting.
var processScratch = sync.Pool{New: func() any { return new([]byte) }}

func serviceProcesses(ctx context.Context, owner, peer uint32, scratch *[]byte) (servicePair, bool) {
	for attempt := 0; attempt < 4 && ctx.Err() == nil; attempt++ {
		var size uint32
		var buf unsafe.Pointer
		if len(*scratch) > 0 {
			buf = unsafe.Pointer(&(*scratch)[0])
		}
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, buf, uint32(len(*scratch)), &size)
		if size > maxServiceSnapshot {
			return servicePair{}, false
		}
		if errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) && size > uint32(len(*scratch)) {
			clear(*scratch)
			*scratch = make([]byte, min(size+(128<<10), maxServiceSnapshot))
			continue
		}
		if err != nil || size == 0 || size > uint32(len(*scratch)) || ctx.Err() != nil {
			return servicePair{}, false
		}
		return processPair((*scratch)[:size], owner, peer)
	}
	return servicePair{}, false
}

// Compare full native device paths. Neither the process basename, a drive
// letter mapping nor a parent PID alone authenticates an image.
func systemImage(pid uint32, path string) bool {
	var buf [4096]uint16
	q := struct {
		pid   uintptr
		image windows.NTUnicodeString
	}{pid: uintptr(pid)}
	q.image.MaximumLength = uint16(len(buf) * 2)
	q.image.Buffer = &buf[0]
	var size uint32
	err := windows.NtQuerySystemInformation(windows.SystemProcessIdInformation, unsafe.Pointer(&q), uint32(unsafe.Sizeof(q)), &size)
	if err != nil || q.pid != uintptr(pid) || q.image.Buffer != &buf[0] || q.image.Length == 0 || q.image.Length%2 != 0 || int(q.image.Length) > len(buf)*2 {
		return false
	}
	n := q.image.Length / 2
	return !slices.Contains(buf[:n], 0) && strings.EqualFold(windows.UTF16ToString(buf[:n]), path)
}

func serviceImagePair(ctx context.Context, path string, owner, peer uint32) (pair servicePair, ok bool) {
	var zero servicePair
	if ctx.Err() != nil || owner == 0 || peer == 0 {
		return zero, false
	}
	f, err := openTrialFile(path)
	if err != nil {
		return zero, false
	}
	defer func() {
		if f.Close() != nil {
			pair, ok = zero, false
		}
	}()
	var buf [4096]uint16
	const volumeNameNT = 2
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), volumeNameNT)
	if err != nil || n == 0 || n >= uint32(len(buf)) {
		return zero, false
	}
	name := windows.UTF16ToString(buf[:n])
	if !strings.HasPrefix(name, `\Device\HarddiskVolume`) {
		return zero, false
	}
	scratch := processScratch.Get().(*[]byte)
	defer func() {
		clear(*scratch)
		if len(*scratch) <= 4<<20 {
			processScratch.Put(scratch)
		}
	}()
	first, valid := serviceProcesses(ctx, owner, peer, scratch)
	if !valid || ctx.Err() != nil || !systemImage(owner, name) || (peer != owner && !systemImage(peer, name)) {
		return zero, false
	}
	last, valid := serviceProcesses(ctx, owner, peer, scratch)
	if !valid || first != last || ctx.Err() != nil {
		return zero, false
	}
	return first, true
}

func metadataInstallation(ctx context.Context, path string, pid uint32) Installation {
	pair, ok := serviceImagePair(ctx, path, pid, pid)
	target := Installation{image: path, pid: pid, created: pair.owner.started, systemMetadata: true}
	if !ok || !target.sameService(ctx) {
		return Installation{}
	}
	return target
}

func (i Installation) sameService(ctx context.Context) bool {
	r, err := readService(ctx)
	if err != nil || r.pid != i.pid || r.State != "running" || r.config == nil || r.Location != "companion" {
		return false
	}
	c := r.config
	return ctx.Err() == nil && c.ServiceType == windows.SERVICE_WIN32_OWN_PROCESS && c.DisplayName == TrialName &&
		strings.EqualFold(c.ServiceStartName, "LocalSystem") && strings.EqualFold(c.BinaryPathName, `"`+i.image+`"`)
}
