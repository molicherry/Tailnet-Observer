//go:build windows && amd64

package winsetup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// Standard local Shell Links only. Do not load or resolve any existing
// shortcut with COM. Reject network links and commands with extra arguments.
// This check permits archiving an existing shortcut, never executing it.
func knownTrayLink(b []byte, exe, argument string) bool {
	if len(b) < 82 || len(b) > 64<<10 || binary.LittleEndian.Uint32(b) != 76 ||
		!bytes.Equal(b[4:20], []byte{1, 20, 2, 0, 0, 0, 0, 0, 192, 0, 0, 0, 0, 0, 0, 70}) {
		return false
	}
	flags := binary.LittleEndian.Uint32(b[20:])
	if flags&0x82 != 0x82 || (flags&0x20 != 0) != (argument != "") || flags & ^uint32(0x4000|0xff) != 0 {
		return false
	}
	pos := 76
	if flags&1 != 0 {
		pos += 2 + int(binary.LittleEndian.Uint16(b[pos:]))
	}
	if pos > len(b)-28 {
		return false
	}
	info := b[pos:]
	u32 := func(off int) int { return int(binary.LittleEndian.Uint32(info[off:])) }
	size, header := u32(0), u32(4)
	if size > len(info) || size < header || header != 28 && header != 36 || u32(8) != 1 || u32(20) != 0 {
		return false
	}
	base := u32(16)
	if base < header || base >= size {
		return false
	}
	n := bytes.IndexByte(info[base:size], 0)
	if n <= 0 || !strings.EqualFold(string(info[base:base+n]), exe) {
		return false
	}
	// A Unicode local path, if present, must agree with the ANSI path.
	if header == 36 && u32(28) != 0 {
		start := u32(28)
		want := utf16.Encode([]rune(exe + "\x00"))
		if start < header || start+len(want)*2 > size {
			return false
		}
		for i, w := range want {
			if binary.LittleEndian.Uint16(info[start+2*i:]) != w {
				return false
			}
		}
	}
	pos += size
	for mask := uint32(4); mask <= 32; mask *= 2 {
		if flags&mask == 0 {
			continue
		}
		if pos > len(b)-2 {
			return false
		}
		count := int(binary.LittleEndian.Uint16(b[pos:]))
		pos += 2
		if pos+2*count > len(b) {
			return false
		}
		if mask == 32 {
			if count != len(argument) {
				return false
			}
			for i := range argument {
				if binary.LittleEndian.Uint16(b[pos+i*2:]) != uint16(argument[i]) {
					return false
				}
			}
			return true
		}
		pos += count * 2
	}
	return argument == ""
}

func trayFile(path string) (data []byte, err error) {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, errDesktop
	}
	h, e := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(h), path)
	defer func() { err = errors.Join(err, f.Close()) }()
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DEVICE|windows.FILE_ATTRIBUTE_OFFLINE) != 0 ||
		info.FileSizeHigh != 0 || info.FileSizeLow == 0 || info.FileSizeLow > 64<<10 {
		return nil, errDesktop
	}
	data, e = io.ReadAll(io.LimitReader(f, 64<<10+1))
	if e != nil || len(data) != int(info.FileSizeLow) {
		return nil, errDesktop
	}
	return data, nil
}

type trayPaths struct {
	home, stock, client, old, held, record string
}

func loginPaths(start, home string) trayPaths {
	return trayPaths{home, filepath.Join(start, "Tailscale.lnk"), filepath.Join(start, "Tailnet Observer.lnk"),
		filepath.Join(home, "official.saved"), filepath.Join(home, "client.saved"), filepath.Join(home, "inventory.bin")}
}

// The receipt contains the two file hashes and nothing else. Files never
// enter the recovery vault or the install directories. Never modify any Run
// key, task, service, per-user shortcut, or third-party executable.
type trayHashes struct{ stock, client [32]byte }

func (p trayPaths) load() (trayHashes, error) {
	b, err := trayFile(p.record)
	if err != nil || len(b) != 64 {
		return trayHashes{}, errDesktop
	}
	h := trayHashes{[32]byte(b[:32]), [32]byte(b[32:])}
	if h.client == [32]byte{} || h.client == h.stock {
		return trayHashes{}, errDesktop
	}
	return h, nil
}

func (p trayPaths) current(h trayHashes) (enabled bool, between bool, err error) {
	return p.currentFor(h, false)
}

func (p trayPaths) currentFor(h trayHashes, independent bool) (enabled bool, between bool, err error) {
	exists := func(path string, want [32]byte) (bool, error) {
		b, e := trayFile(path)
		if errors.Is(e, windows.ERROR_FILE_NOT_FOUND) {
			return false, nil
		}
		if e != nil || sha256.Sum256(b) != want {
			return false, errDesktop
		}
		return true, nil
	}
	on, e1 := exists(p.client, h.client)
	off, e2 := exists(p.held, h.client)
	original, e3 := exists(p.stock, h.stock)
	saved, e4 := exists(p.old, h.stock)
	hadStock := h.stock != [32]byte{}
	if independent {
		// MSI may have removed its startup link, or it may already be
		// archived. Never resurrect a link to an uninstalled program.
		if errors.Join(e1, e2, e3, e4) != nil || on == off || original || (saved && !hadStock) {
			return false, false, errDesktop
		}
		return on, false, nil
	}
	if errors.Join(e1, e2, e3, e4) != nil || on == off || original && saved || (original || saved) != hadStock || original && on {
		return false, false, errDesktop
	}
	return on, off && saved, nil
}

func (p trayPaths) change(ctx context.Context, h trayHashes, enable bool) error {
	return p.changeFor(ctx, h, enable, false)
}

func (p trayPaths) changeFor(ctx context.Context, h trayHashes, enable, independent bool) error {
	on, between, err := p.currentFor(h, independent)
	if err != nil || ctx.Err() != nil {
		return errDesktop
	}
	if on == enable && !between {
		return nil
	}
	if independent {
		from, to := p.held, p.client
		if !enable {
			from, to = to, from
		}
		if ctx.Err() != nil || moveNew(from, to) != nil {
			return errDesktop
		}
		active, _, e := p.currentFor(h, true)
		if e != nil || active != enable {
			return errDesktop
		}
		return nil
	}
	from, to := p.held, p.client
	other, backup := p.stock, p.old
	if !enable {
		from, to, other, backup = p.old, p.stock, p.client, p.held
	}
	moved := false
	if !between && (h.stock != [32]byte{} || !enable) {
		if moveNew(other, backup) != nil {
			return errDesktop
		}
		moved = true
	}
	if h.stock != [32]byte{} || enable {
		if ctx.Err() != nil || moveNew(from, to) != nil {
			if moved {
				return errors.Join(errDesktop, moveNew(backup, other))
			}
			return errDesktop
		}
	}
	active, partial, e := p.current(h)
	if e != nil || active != enable || partial {
		return errDesktop
	}
	return nil
}

func prepareTray(ctx context.Context, p trayPaths, exe string, stock [32]byte) error {
	return withStage(ctx, filepath.Dir(p.home), func(stage string) error {
		base := filepath.Join(stage, "Tray")
		if newDir(ctx, base, false) != nil {
			return errDesktop
		}
		// Create a read/execute-only common link for ordinary desktop users.
		public := filepath.Join(stage, "Link")
		if newDir(ctx, public, true) != nil {
			return errDesktop
		}
		link := filepath.Join(public, "Tailnet Observer.lnk")
		if writeClientLink(ctx, exe, link, true) != nil {
			return errDesktop
		}
		b, err := trayFile(link)
		if err != nil || !knownTrayLink(b, exe, "--tray") {
			return errDesktop
		}
		d := sha256.Sum256(b)
		m := loginPaths("", base)
		if moveNew(link, m.held) != nil {
			return errDesktop
		}
		f, e := os.OpenFile(m.record, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return errDesktop
		}
		_, e = f.Write(append(stock[:], d[:]...))
		if errors.Join(e, f.Sync(), f.Close()) != nil || ctx.Err() != nil {
			return errDesktop
		}
		return moveNew(base, p.home)
	})
}

// Both install paths come here only after the service and the chosen desktop
// have been independently checked. The local user chooses in a separate
// default-No prompt. A previous trial cannot grant this permission.
func offerLoginTray(ctx context.Context, h desktopHost, files fs.FS, allowUndo bool) (err error) {
	start, e1 := windows.KnownFolderPath(windows.FOLDERID_CommonStartup, 0)
	data, e2 := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	admin, e3 := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if e1 != nil || e2 != nil || e3 != nil || windowsfull.TrialLocation(ctx, start, true) != "present" ||
		windowsfull.TrialLocation(ctx, data, true) != "present" {
		return errDesktop
	}
	p := loginPaths(start, filepath.Join(data, "Tailnet Observer Tray"))
	var lock windowsfull.TrialLock
	defer func() { err = errors.Join(err, lock.Close()) }()
	if lock.PinDesktop(ctx, h.directory(), files) != nil || !h.paths.RunningFull(ctx) {
		return errDesktop
	}
	exe := filepath.Join(h.directory(), desktopExe)
	official := filepath.Join(filepath.Dir(h.paths.Original), "tailscale-ipn.exe")
	var inventory trayHashes
	first := windowsfull.TrialLocation(ctx, p.home, true) == "missing"
	on := false
	if first {
		if windowsfull.TrialLocation(ctx, p.client, false) != "missing" {
			return errDesktop
		}
		if windowsfull.TrialLocation(ctx, p.stock, false) != "missing" {
			b, e := trayFile(p.stock)
			if h.independent || !h.migrated || e != nil || !knownTrayLink(b, official, "--autostart") {
				return errDesktop
			}
			inventory.stock = sha256.Sum256(b)
		}
	} else {
		if !windowsfull.TrialDirectory(ctx, admin, p.home, false) {
			return errDesktop
		}
		var e error
		inventory, e = p.load()
		if e != nil {
			return e
		}
		on, _, e = p.currentFor(inventory, h.independent)
		if e != nil {
			return e
		}
		if on && !allowUndo {
			return nil
		}
	}
	question := "允许这台电脑的所有用户在下次登录 Windows 时自动启动 Tailnet Observer 托盘？"
	if inventory.stock != [32]byte{} && !h.independent {
		if !h.migrated {
			return errDesktop
		}
		question += "\n\n会将已核对的官方托盘启动快捷方式移到受保护的备份目录。现有托盘仍可手动退出，不会结束任何进程。"
	}
	if on {
		question = "已设置登录时启动 Tailnet Observer。要关闭所有用户的托盘自启动，并还原之前的官方启动快捷方式（如有）吗？"
		if h.independent {
			question = "要关闭所有用户的 Tailnet Observer 托盘自启动吗？不会恢复旧版启动项。"
		}
	}
	question += "\n\n不改变系统 VPN、登录身份或监控权限。选“否”保留现状。"
	answer, e := Dialog(question, windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONQUESTION)
	if e != nil {
		return e
	}
	if answer != 6 {
		return nil
	}
	if ctx.Err() != nil || !h.paths.RunningFull(ctx) {
		return errDesktop
	}
	if first {
		if prepareTray(ctx, p, exe, inventory.stock) != nil || !windowsfull.TrialDirectory(ctx, admin, p.home, false) {
			return errDesktop
		}
		inventory, e = p.load()
		if e != nil {
			return e
		}
	}
	return p.changeFor(ctx, inventory, !on, h.independent)
}
