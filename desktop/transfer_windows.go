package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"
)

// No alternate data streams, reserved devices, normalization aliases or
// path input supplied by another machine. Reject shortcuts and ADS paths
// rather than silently renaming them on receipt.
func safeFileName(v string) bool {
	if !visibleText(v, 255) || strings.ContainsAny(v, `\/:*?"<>|`) || strings.HasSuffix(v, ".") || !filepath.IsLocal(v) || filepath.Base(v) != v {
		return false
	}
	// filepath.IsLocal can depend on the current device namespace for
	// names with extensions. Apply the Win32 reservation rules explicitly.
	stem, _, _ := strings.Cut(v, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "CONIN$", "CONOUT$", "AUX", "PRN", "NUL", "CLOCK$":
		return false
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		suffix := []rune(stem[3:])
		if len(suffix) == 1 && strings.ContainsRune("0123456789¹²³", suffix[0]) {
			return false
		}
	}
	switch strings.ToLower(filepath.Ext(v)) {
	case ".lnk", ".url", ".scf", ".library-ms", ".search-ms":
		return false
	}
	return true
}

func localPath(path string) bool {
	if len(path) < 4 || len(path) > 248 || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		len(filepath.VolumeName(path)) != 2 || path[1] != ':' || path[2] != '\\' || !visibleText(path, 248) {
		return false
	}
	for _, s := range strings.Split(path[3:], `\`) {
		if !safeFileName(s) {
			return false
		}
	}
	root, e := windows.UTF16PtrFromString(path[:3])
	return e == nil && windows.GetDriveType(root) == windows.DRIVE_FIXED
}

type lockedDirectory struct {
	path    string
	handles []windows.Handle
}

func (l *lockedDirectory) close() error {
	var err error
	for i := len(l.handles) - 1; i >= 0; i-- {
		err = errors.Join(err, windows.CloseHandle(l.handles[i]))
	}
	l.handles = nil
	return err
}

const unsafeAttributes = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_DEVICE | windows.FILE_ATTRIBUTE_OFFLINE

// Hold each component without delete sharing until the file is saved or
// the session is closed. Do not follow directory junctions or cloud stubs.
func lockDirectory(ctx context.Context, path string) (*lockedDirectory, error) {
	if !localPath(path) {
		return nil, errControl
	}
	lock := &lockedDirectory{path: path}
	base := path[:3]
	for _, part := range strings.Split(path[3:], `\`) {
		if ctx.Err() != nil {
			return nil, errors.Join(errControl, lock.close())
		}
		base = filepath.Join(base, part)
		p, err := windows.UTF16PtrFromString(base)
		if err != nil {
			return nil, errors.Join(errControl, lock.close())
		}
		h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			return nil, errors.Join(errControl, lock.close())
		}
		lock.handles = append(lock.handles, h)
		var info windows.ByHandleFileInformation
		if windows.GetFileInformationByHandle(h, &info) != nil || info.FileAttributes&(unsafeAttributes|windows.FILE_ATTRIBUTE_DIRECTORY) != windows.FILE_ATTRIBUTE_DIRECTORY {
			return nil, errors.Join(errControl, lock.close())
		}
	}
	return lock, nil
}

func regularHandle(f *os.File) bool {
	var info windows.ByHandleFileInformation
	return f != nil && windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil &&
		info.NumberOfLinks == 1 && info.FileAttributes&(unsafeAttributes|windows.FILE_ATTRIBUTE_DIRECTORY) == 0
}

func openSource(ctx context.Context, path string) (*os.File, int64, error) {
	if !localPath(path) {
		return nil, 0, errControl
	}
	dir, err := lockDirectory(ctx, filepath.Dir(path))
	if err != nil {
		return nil, 0, errControl
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, 0, errors.Join(errControl, dir.close())
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	closeErr := dir.close()
	if err != nil {
		return nil, 0, errors.Join(errControl, closeErr)
	}
	f := os.NewFile(uintptr(h), "transfer")
	info, err := f.Stat()
	if err != nil || closeErr != nil || ctx.Err() != nil || !regularHandle(f) || !info.Mode().IsRegular() || info.Size() < 0 {
		return nil, 0, errors.Join(errControl, f.Close())
	}
	return f, info.Size(), nil
}

type transferReader struct {
	ctx    context.Context
	source io.Reader
	report func(int64)
	n      atomic.Int64
}

func (s *transferReader) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := s.source.Read(p)
	s.report(s.n.Add(int64(n)))
	return n, err
}

type fileDestination struct {
	id   tailcfg.StableNodeID
	name string
}

func targets(ctx context.Context, api toolAPI, s controlState) ([]fileDestination, bool) {
	items, err := api.FileTargets(ctx)
	if err != nil || len(items) > 512 || s.owner == 0 || ctx.Err() != nil {
		return nil, false
	}
	var out []fileDestination
	names := map[string]int{}
	seen := map[tailcfg.StableNodeID]bool{}
	for _, target := range items {
		p := target.Node
		if p == nil || p.User != s.owner || len(p.Tags) != 0 || p.StableID == s.node || !safePeerID(string(p.StableID)) || p.Expired ||
			p.Online == nil || !*p.Online || (!p.KeyExpiry.IsZero() && !p.KeyExpiry.After(time.Now())) {
			continue
		}
		if seen[p.StableID] {
			return nil, false
		}
		seen[p.StableID] = true
		name, _, _ := strings.Cut(p.Name, ".")
		if !safeShortName(name) {
			continue
		}
		name = strings.ToLower(name)
		names[name]++
		out = append(out, fileDestination{p.StableID, name})
	}
	out = slices.DeleteFunc(out, func(f fileDestination) bool { return names[f.name] != 1 })
	slices.SortFunc(out, func(a, b fileDestination) int { return strings.Compare(a.name, b.name) })
	return out, true
}

func (x toolRun) pickPath(title string, folder bool) (string, string) {
	if x.ui.pick == nil || !x.ui.foreground(x.ctx) {
		return "", "tool-window"
	}
	p, err := x.ui.pick(x.ctx, title, folder)
	if err != nil {
		return "", "tool-window"
	}
	if p == "" {
		return "", "cancelled"
	}
	if !localPath(p) {
		return "", "unsafe-path"
	}
	return p, ""
}

func (x toolRun) sendFile() (result string) {
	dest, ok := targets(x.ctx, x.api, x.o.state)
	if !ok {
		return "drop-denied"
	}
	if len(dest) == 0 {
		return "drop-empty"
	}
	request := choiceRequest{title: "发送文件", intro: "选择自己的可接收设备。发送前可再次核对文件和设备。", accept: "选择文件"}
	for _, p := range dest {
		request.items = append(request.items, choiceItem{p.name, "Taildrop  ·  个人设备"})
	}
	i, reason := x.pickOne(request)
	if reason != "" {
		return reason
	}
	selected := dest[i]
	path, reason := x.pickPath("选择要发送的文件", false)
	if reason != "" {
		return reason
	}
	f, size, err := openSource(x.ctx, path)
	if err != nil {
		return "unsafe-path"
	}
	defer func() {
		if f.Close() != nil {
			result = "drop-unknown"
		}
	}()
	if reason = x.confirm(fmt.Sprintf("发送给「%s」？\n\n%s\n\n%d 字节。仅发送此文件。", selected.name, path, size)); reason != "" {
		return reason
	}
	if x.ui.transfer == nil {
		return "tool-window"
	}
	return x.ui.transfer(x.ctx, "正在发送文件", size, func(ctx context.Context, report func(int64)) string {
		if _, ok := x.read(ctx); !ok {
			return "refresh"
		}
		next, ok := targets(ctx, x.api, x.o.state)
		if !ok || !slices.Contains(next, selected) || !regularHandle(f) || ctx.Err() != nil {
			return "refresh"
		}
		src := &transferReader{ctx: ctx, source: f, report: report}
		if x.api.PushFile(ctx, selected.id, size, filepath.Base(path), src) != nil || src.n.Load() != size || ctx.Err() != nil {
			return "drop-unknown"
		}
		if _, ok := x.read(ctx); !ok {
			return "drop-unknown"
		}
		return "drop-sent"
	})
}

func waiting(ctx context.Context, api toolAPI) ([]apitype.WaitingFile, bool) {
	queue, err := api.WaitingFiles(ctx)
	if err != nil || len(queue) > 512 || ctx.Err() != nil {
		return nil, false
	}
	seen := map[string]bool{}
	for _, v := range queue {
		key := strings.ToLower(v.Name)
		if v.Size < 0 || !safeFileName(v.Name) || seen[key] {
			return nil, false
		}
		seen[key] = true
	}
	return queue, true
}

func (x toolRun) receiveFile() (result string) {
	queue, ok := waiting(x.ctx, x.api)
	if !ok {
		return "drop-inbox"
	}
	if len(queue) == 0 {
		return "inbox-empty"
	}
	req := choiceRequest{title: "接收文件", intro: "选择一个待收文件，再选择本机保存目录。已有文件不会被覆盖。", accept: "选择目录"}
	for _, file := range queue {
		req.items = append(req.items, choiceItem{file.Name, fmt.Sprintf("%d 字节", file.Size)})
	}
	i, reason := x.pickOne(req)
	if reason != "" {
		return reason
	}
	entry := queue[i]
	folder, reason := x.pickPath("保存到本机文件夹", true)
	if reason != "" {
		return reason
	}
	dest := filepath.Join(folder, entry.Name)
	if !localPath(dest) {
		return "unsafe-path"
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return "file-exists"
	}
	if reason = x.confirm(fmt.Sprintf("接收文件并保存到此处？\n\n%s\n\n%d 字节。保存成功后将从待收队列移除。请核对来源，文件不会自动打开。", dest, entry.Size)); reason != "" {
		return reason
	}
	if x.ui.transfer == nil {
		return "tool-window"
	}
	return x.ui.transfer(x.ctx, "正在接收文件", entry.Size, func(ctx context.Context, report func(int64)) string {
		recheck := func() bool {
			if _, ok := x.read(ctx); !ok {
				return false
			}
			list, ok := waiting(ctx, x.api)
			return ok && slices.Contains(list, entry) && ctx.Err() == nil
		}
		if !recheck() {
			return "refresh"
		}
		body, size, err := x.api.GetWaitingFile(ctx, entry.Name)
		if err != nil || body == nil {
			return "receive-failed"
		}
		if size != entry.Size || size < 0 || size == 1<<63-1 {
			if body.Close() != nil {
				return "drop-unknown"
			}
			return "receive-failed"
		}
		r := &transferReader{ctx: ctx, source: body, report: report}
		saved := receiveLocal(ctx, folder, entry, r, recheck)
		closeErr := body.Close()
		if saved != "" {
			return saved
		}
		if closeErr != nil || !recheck() || x.api.DeleteWaitingFile(ctx, entry.Name) != nil {
			return "receipt-unknown"
		}
		if left, err := x.api.WaitingFiles(ctx); err != nil || slices.ContainsFunc(left, func(v apitype.WaitingFile) bool { return v.Name == entry.Name }) {
			return "receipt-unknown"
		}
		return "drop-saved"
	})
}

// Commit from an exclusive handle. Never overwrite an existing file, even
// if a different process creates one between selection and completion.
func receiveLocal(ctx context.Context, folder string, entry apitype.WaitingFile, src io.Reader, ready func() bool) (result string) {
	if !safeFileName(entry.Name) || entry.Size < 0 || entry.Size == 1<<63-1 || !localPath(filepath.Join(folder, entry.Name)) {
		return "unsafe-path"
	}
	dir, err := lockDirectory(ctx, folder)
	if err != nil {
		return "unsafe-path"
	}
	defer func() {
		if dir.close() != nil {
			result = "receipt-unknown"
		}
	}()
	tmp, err := windows.UTF16PtrFromString(filepath.Join(folder, ".observer-"+rand.Text()+".partial"))
	if err != nil {
		return "receive-failed"
	}
	h, err := windows.CreateFile(tmp, windows.GENERIC_WRITE|windows.DELETE, 0, nil, windows.CREATE_NEW, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "receive-failed"
	}
	f := os.NewFile(uintptr(h), "receive")
	committed := false
	defer func() {
		if !committed {
			mark := byte(1)
			if windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &mark, 1) != nil {
				result = "partial-file"
			}
		}
		if f.Close() != nil {
			result = "receipt-unknown"
		}
	}()
	n, err := io.Copy(f, io.LimitReader(src, entry.Size+1))
	if err != nil || n != entry.Size || ctx.Err() != nil || f.Sync() != nil || !regularHandle(f) {
		return "receive-failed"
	}
	info, err := f.Stat()
	if err != nil || info.Size() != entry.Size || !ready() || ctx.Err() != nil {
		return "receive-failed"
	}
	if !renameTransferFile(h, filepath.Join(folder, entry.Name)) {
		if _, err := os.Lstat(filepath.Join(folder, entry.Name)); err == nil {
			return "file-exists"
		}
		return "receive-failed"
	}
	committed = true
	return ""
}

// FILE_RENAME_INFO with ReplaceIfExists=false and a full local name.
func renameTransferFile(h windows.Handle, dest string) bool {
	type renameInfo struct {
		flags uint32
		root  windows.Handle
		size  uint32
		name  [260]uint16
	}
	var rename renameInfo
	path := utf16.Encode([]rune(dest))
	rename.size = uint32(copy(rename.name[:], path) * 2)
	return len(path) > 0 && len(path) <= len(rename.name) && windows.SetFileInformationByHandle(h, windows.FileRenameInfo, (*byte)(unsafe.Pointer(&rename)), uint32(unsafe.Sizeof(rename))) == nil
}

func transferLimit(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 14*time.Minute)
}
