package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"tailscale.com/drive"
)

type localShare struct{ name, path string }

// Folder names are read locally from the service after a deliberate request.
// An unmanaged or inaccessible share must not be silently replaced by Set.
func shareList(ctx context.Context, api toolAPI) ([]localShare, bool) {
	list, err := api.DriveShareList(ctx)
	if err != nil || ctx.Err() != nil || len(list) > 512 {
		return nil, false
	}
	out := make([]localShare, 0, len(list))
	seen := map[string]bool{}
	for _, s := range list {
		if s == nil || len(s.BookmarkData) > 0 || s.As != "" || seen[s.Name] || !visibleText(s.Name, 128) || !visibleText(s.Path, 248) {
			return nil, false
		}
		if name, err := drive.NormalizeShareName(s.Name); err != nil || name != s.Name {
			return nil, false
		}
		seen[s.Name] = true
		out = append(out, localShare{s.Name, s.Path})
	}
	slices.SortFunc(out, func(a, b localShare) int { return strings.Compare(a.name, b.name) })
	return out, true
}

func sharesWith(list []localShare, share localShare) []localShare {
	out := append(slices.Clone(list), share)
	slices.SortFunc(out, func(a, b localShare) int { return strings.Compare(a.name, b.name) })
	return out
}

func canShareFolder(path string) bool {
	if !localPath(path) {
		return false
	}
	// Neither a user profile, a parent of protected data nor a system
	// directory can be offered as an entire share.
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Windows, windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86, windows.FOLDERID_ProgramData, windows.FOLDERID_Profile, windows.FOLDERID_LocalAppData, windows.FOLDERID_RoamingAppData} {
		p, err := windows.KnownFolderPath(id, 0)
		if err != nil || p == "" {
			return false
		}
		a, b := strings.ToLower(path)+`\`, strings.ToLower(p)+`\`
		if strings.HasPrefix(b, a) || id != windows.FOLDERID_Profile && strings.HasPrefix(a, b) {
			return false
		}
	}
	for _, component := range strings.Split(path[3:], `\`) {
		switch strings.ToLower(component) {
		case "windows", "users", "programdata", "program files", "program files (x86)", "appdata", "system volume information", "$recycle.bin":
			if strings.EqualFold(component, "users") && !strings.EqualFold(filepath.Base(path), "users") {
				continue
			}
			return false
		}
		if strings.HasPrefix(component, ".") {
			return false
		}
	}
	return true
}

func (x toolRun) driveAction(action string) string {
	if action == "drive-stop" {
		if reason := x.confirm("停止本窗口的所有共享？\n\n连接中的文件访问将中断，保留已有共享设置。其他应用的文件服务不受此操作控制。"); reason != "" {
			return reason
		}
		if !x.d.stopSharing() {
			return "drive-unknown"
		}
		return "drive-stopped"
	}
	list, ok := shareList(x.ctx, x.api)
	if !ok {
		return "drive-denied"
	}
	var item localShare
	add := action == "drive-share"
	if add {
		path, reason := x.pickPath("选择要共享的本机文件夹", true)
		if reason != "" {
			return reason
		}
		if !canShareFolder(path) {
			return "drive-path"
		}
		if x.ui.shareName == nil || !x.ui.foreground(x.ctx) {
			return "tool-window"
		}
		name, err := x.ui.shareName(x.ctx, path)
		if err != nil {
			return "tool-window"
		}
		if name == "" {
			return "cancelled"
		}
		if n, err := drive.NormalizeShareName(name); err != nil || n != name || len(name) > 48 {
			return "drive-path"
		}
		for _, other := range list {
			if other.name == name || strings.EqualFold(path, other.path) {
				return "drive-exists"
			}
		}
		item = localShare{name, path}
	} else {
		if len(list) == 0 {
			return "drive-empty"
		}
		q := choiceRequest{title: "已配置的共享", intro: "本机提供的访问仅在当前桌面会话有效。", accept: "查看详情"}
		if action == "drive-unshare" {
			q.title = "撤销共享"
			q.accept = "下一步"
		}
		if action == "drive-start" {
			q.title = "启用已有共享"
			q.accept = "访问方式"
		}
		for _, v := range list {
			label := "已配置"
			if session := x.d.sharing.Load(); session != nil {
				if m := session.get(v.name); m != nil && m.share == v {
					label = "本机只读"
					if m.write {
						label = "本机可写"
					}
				}
			}
			q.items = append(q.items, choiceItem{v.name, label + "  ·  " + v.path})
		}
		idx, reason := x.pickOne(q)
		if reason != "" {
			return reason
		}
		item = list[idx]
		if action == "drive-list" {
			if !x.fresh() {
				return "refresh"
			}
			if x.ui.detail == nil || !x.ui.foreground(x.ctx) || x.ui.detail(x.ctx, item) != nil {
				return "tool-window"
			}
			return "drive-viewed"
		}
		if action == "drive-unshare" {
			if reason = x.confirm("撤销「" + item.name + "」的共享？\n\n" + item.path + "\n\n将移除这条共享设置，保留本机文件。为关闭进行中的访问，本窗口会同时停止其他临时共享。"); reason != "" {
				return reason
			}
			before, ok := shareList(x.ctx, x.api)
			if !ok || !slices.Equal(before, list) || !x.fresh() {
				return "refresh"
			}
			if !x.d.stopSharing() {
				return "drive-unknown"
			}
			if x.api.DriveShareRemove(x.ctx, item.name) != nil {
				return "drive-unknown"
			}
			out, ok := shareList(x.ctx, x.api)
			if !ok || !slices.Equal(out, slices.Delete(list, idx, idx+1)) || !x.fresh() {
				return "drive-unknown"
			}
			return "drive-removed"
		}
	}
	if !canShareFolder(item.path) {
		return "drive-path"
	}
	if current := x.d.sharing.Load(); current != nil && current.get(item.name) != nil {
		return "drive-already"
	}
	i, reason := x.pickOne(choiceRequest{title: "本轮共享权限", intro: "需同时满足 Tailnet 现有授权。此选择仅约束 Observer 的文件服务。", accept: "下一步", items: []choiceItem{
		{"只读", "允许查看和下载，不允许通过本窗口修改文件"},
		{"允许读写", "获准设备可能新增、更改或删除目录内的文件"},
	}})
	if reason != "" {
		return reason
	}
	mode := "只读"
	if i == 1 {
		mode = "允许读写"
	}
	op := "本次退出桌面后停止提供访问。"
	if add {
		op = "会保留共享配置，退出桌面后停止本窗口的访问。"
	}
	if reason = x.confirm("启用共享「" + item.name + "」？\n\n" + item.path + "\n\n" + mode + "，包括子目录。" + op + "本机将接管文件服务。请先退出其他托盘，其他客户端可能按各自设置提供访问。"); reason != "" {
		return reason
	}
	lock, err := lockDirectory(x.ctx, item.path)
	if err != nil {
		return "drive-path"
	}
	return x.enableShare(list, item, add, i == 1, lock)
}

func (x toolRun) enableShare(list []localShare, item localShare, add, write bool, lock *lockedDirectory) (result string) {
	taken := false
	defer func() {
		if !taken && lock.close() != nil {
			result = "drive-unknown"
		}
	}()
	before, ok := shareList(x.ctx, x.api)
	if !ok || !slices.Equal(before, list) || !x.fresh() {
		return "refresh"
	}
	root, err := os.OpenRoot(item.path)
	if err != nil {
		return "drive-path"
	}
	defer func() {
		if !taken && root.Close() != nil {
			result = "drive-unknown"
		}
	}()
	if add {
		err := x.api.DriveShareSet(x.ctx, &drive.Share{Name: item.name, Path: item.path})
		if err != nil {
			return "drive-unknown"
		}
		list = sharesWith(list, item)
	}
	after, ok := shareList(x.ctx, x.api)
	if !ok || !slices.Equal(list, after) || !x.fresh() {
		return "drive-unknown"
	}
	d := x.d
	// The process context, not this one-shot button action, owns the session.
	d.mu.Lock()
	parent := d.ctx
	d.mu.Unlock()
	s := d.sharing.Load()
	if s == nil {
		s, err = startDrive(parent, x.o.state, x.api)
		if err != nil {
			return "drive-configured"
		}
		if !d.sharing.CompareAndSwap(nil, s) {
			if !s.stop() {
				return "drive-unknown"
			}
			return "drive-configured"
		}
	}
	if !s.belongs(x.o.state) || !s.add(item, write, lock, root) {
		return "drive-configured"
	}
	taken = true
	check, cancel := context.WithTimeout(x.ctx, 6*time.Second)
	defer cancel()
	if !x.fresh() || x.api.DriveSetServerAddr(check, s.address()) != nil || !s.authorized(check, item) || !s.belongs(x.o.state) {
		if !d.stopSharing() {
			return "drive-unknown"
		}
		return "drive-configured"
	}
	return "drive-enabled"
}
