// Package winsetup routes a local x64 setup to the clean MSI or the
// independently signed, same-device migration wizard. There is no network API.
package winsetup

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

type route string

const (
	blocked  route = "blocked"
	clean    route = "clean"
	preserve route = "preserve"
	resume   route = "resume"
)

type inspection struct {
	stock                                      windowsfull.OriginalEvidence
	programs, data, profile, recovery, private string
	noGuard                                    bool
}

func (i inspection) choice() route {
	action, _ := i.decision()
	return action
}

// Keep diagnostics finite. No paths, service arguments or raw errors leave
// the process. Unknown permissions must not be treated as missing files.
var reasons = map[string]string{
	"inspection":     "当前无法核对本机环境，请检查平台和权限。",
	"platform":       "需要受支持的 Windows x64 系统。",
	"recovery":       "恢复目录或恢复服务未通过检查，请核对是否已有配套的恢复程序。",
	"destination":    "目标目录已存在或无法核对。请先确认原有安装及备份。",
	"residual":       "未找到服务，但无法确认原版程序和状态均不存在。",
	"service":        "无法确认原版服务的运行状态、安装位置或启动方式。",
	"process_access": "当前权限无法核对原版服务进程。",
	"process":        "未能确认原版服务进程与安装文件一致。",
	"signature":      "未能通过本机缓存验证原版文件签名。",
	"version":        "未核实原版版本，或该版本尚未通过保留身份测试。",
	"state_access":   "当前权限无法核对原版状态文件属性。",
	"state":          "未能确认原版状态文件存在且位置符合要求。",
}

func (i inspection) decision() (route, []string) {
	e := i.stock
	if e.Workstation == e.ServerX64 {
		return blocked, []string{"platform"}
	}
	// Recovery can still be necessary when the trial service or core went
	// missing. Reopen only an authenticated recovery kit, never repair here.
	if i.recovery == "present" && i.private == "present" {
		return resume, nil
	}
	if i.recovery != "missing" || i.private != "missing" || !i.noGuard {
		return blocked, []string{"recovery"}
	}
	if e.Destination != "missing" || i.profile != "missing" {
		return blocked, []string{"destination"}
	}
	if e.Service == "missing" {
		if e.StateFile == "missing" && i.data == "missing" && i.programs == "missing" {
			return clean, nil
		}
		return blocked, []string{"residual"}
	}
	if e.Service != "running" || e.Layout != "standard" || e.Startup != "automatic" && e.Startup != "manual" || i.programs != "present" {
		return blocked, []string{"service"}
	}
	var why []string
	if e.RunningImage == "access_denied" {
		why = append(why, "process_access")
	} else if e.RunningImage != "path_matched" {
		why = append(why, "process")
	}
	if e.Signature != "verified_cached" {
		why = append(why, "signature")
	}
	if !release.CanPreserveWindows(e.FileVersion) {
		why = append(why, "version")
	}
	if e.StateFile == "access_denied" || i.data == "access_denied" {
		why = append(why, "state_access")
	} else if e.StateFile != "present" || i.data != "present" {
		why = append(why, "state")
	}
	if len(why) != 0 {
		return blocked, why
	}
	return preserve, nil
}

func guardMissing() (missing bool) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false
	}
	defer func() {
		if windows.CloseServiceHandle(m) != nil {
			missing = false
		}
	}()
	name, err := windows.UTF16PtrFromString(windowsfull.RecoveryService)
	if err != nil {
		return false
	}
	s, err := windows.OpenService(m, name, windows.SERVICE_QUERY_STATUS)
	if err == nil {
		if windows.CloseServiceHandle(s) != nil {
			return false
		}
		return false
	}
	return errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST)
}

func inspect(parent context.Context) (windowsfull.TrialPaths, inspection, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	paths, err := windowsfull.LocalTrialPaths()
	if err != nil {
		return paths, inspection{}, err
	}
	e, err := windowsfull.InspectOriginal(ctx)
	if err != nil {
		return paths, inspection{}, err
	}
	dir := func(p string) string { return windowsfull.TrialLocation(ctx, p, true) }
	i := inspection{stock: e, programs: dir(filepath.Dir(paths.Original)), data: dir(filepath.Dir(paths.OriginalState)),
		profile: dir(paths.ProfileRoot), recovery: dir(filepath.Dir(paths.Recovery)), private: dir(paths.Private), noGuard: guardMissing()}
	return paths, i, ctx.Err()
}

// Only an allowlisted version and decision leave the read-only preview.
type Report struct {
	Version  string   `json:"full_version"`
	Original string   `json:"original_version,omitempty"`
	Action   route    `json:"action"`
	Reasons  []string `json:"reasons,omitempty"`
	ReadOnly bool     `json:"read_only"`
}

var versionNumber = regexp.MustCompile(`^[1-9][0-9]{0,4}\.(0|[1-9][0-9]{0,4})\.(0|[1-9][0-9]{0,4})$`)

func Preview(ctx context.Context) Report {
	_, i, err := inspect(ctx)
	return report(i, err)
}

func report(i inspection, err error) Report {
	r := Report{Version: release.WindowsCoreBase, Action: blocked, ReadOnly: true}
	if err != nil {
		r.Reasons = []string{"inspection"}
		return r
	}
	if versionNumber.MatchString(i.stock.FileVersion) {
		r.Original = i.stock.FileVersion
	}
	r.Action, r.Reasons = i.decision()
	return r
}

func (r Report) explanation() string {
	msg := reasons["inspection"]
	switch r.Action {
	case blocked:
		var messages []string
		access := false
		for _, reason := range r.Reasons {
			if explanation := reasons[reason]; explanation != "" {
				messages = append(messages, explanation)
			}
			access = access || reason == "process_access" || reason == "state_access"
		}
		if access {
			messages = append(messages, "可用管理员权限重跑只读预检，无需更改文件权限。")
		}
		if len(messages) != 0 {
			msg = strings.Join(messages, "\n")
		}
	case clean:
		msg = "检测到干净环境。正式安装仍须通过 Windows Installer 的安装条件检查。"
	case preserve:
		msg = "原版符合初步版本和服务条件。正式试用还要核验无人值守、签名、备份、控制台和恢复服务。"
	case resume:
		msg = "检测到恢复目录，请使用与已安装版本相符的签名安装程序检查事务。"
	}
	return msg
}

func (r Report) Message() string {
	v := r.Original
	if v == "" {
		v = "未核实"
	}
	return fmt.Sprintf("只读预检 · Windows Full %s\n原版版本　%s\n\n%s\n\n此次预检不会安装程序、切换服务或读取节点密钥。", r.Version, v, r.explanation())
}

func Dialog(message string, flags uint32) (int32, error) {
	text, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return 0, err
	}
	title, err := windows.UTF16PtrFromString("Tailnet Observer · Windows Full")
	if err != nil {
		return 0, err
	}
	return windows.MessageBox(0, text, title, flags|windows.MB_SETFOREGROUND)
}
