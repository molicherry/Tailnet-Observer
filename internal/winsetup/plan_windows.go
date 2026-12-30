// Package winsetup routes a local x64 setup to the clean MSI or the
// independently signed, same-device migration wizard. There is no network API.
package winsetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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
	blocked          route = "blocked"
	clean            route = "clean"
	preserve         route = "preserve"
	preserveAndAdopt route = "preserve-then-adopt"
	resume           route = "resume"
	recheck          route = "recheck"
	details          route = "details"
	configure        route = "configure"
	desktopOnly      route = "open-client"
	traySettings     route = "login-tray"
	checkOwnership   route = "review-ownership"
	checkBundleShell route = "review-bundle-shell"
	takeOwnership    route = "adopt-verified-full"
)

type recoveryEvidence uint8

const (
	undetermined recoveryEvidence = iota
	preparedOnly
	journalPresent
	incomplete
)

type inspection struct {
	stock                                      windowsfull.OriginalEvidence
	programs, data, profile, recovery, private string
	supplement                                 string
	noGuard                                    bool
	evidence                                   recoveryEvidence
	ownership                                  productState
	transferInProgress                         bool
	originalUnavailable                        bool
}

func (i inspection) choice() route {
	action, _ := i.decision()
	return action
}

// Keep diagnostics finite. No paths, service arguments or raw errors leave
// the process. Unknown permissions must not be treated as missing files.
var reasons = map[string]string{
	"independent":     "已登记为独立安装。请用完整安装包检查更新，勿卸载或恢复原版。",
	"ownership":       "安装归属或原版文件无法确认。请在独立控制台核对服务、系统快照和安装记录。",
	"inspection":      "当前无法核对本机环境，请检查平台和权限。",
	"platform":        "需要受支持的 Windows x64 系统。",
	"recovery":        "恢复目录或恢复服务未通过检查，请核对是否已有配套的恢复程序。",
	"recovery_access": "未能读取恢复记录。请以管理员身份重新检查。如仍失败，请保留原版和恢复目录，不要改权限或删除文件。",
	"incomplete":      "恢复材料不完整或存在未知文件。请保留备份，在独立控制台核对原版和配套恢复程序。不要重新安装或删除文件。",
	"prepared":        "已准备迁移组件，但无法核对完整的原版服务和配套目录。请保留现有文件并检查原版安装。",
	"destination":     "目标目录已存在或无法核对。请先确认原有安装及备份。",
	"residual":        "未找到服务，但无法确认原版程序和状态均不存在。",
	"service":         "无法确认原版服务的运行状态、安装位置或启动方式。",
	"process_access":  "当前权限无法核对原版服务进程。",
	"process":         "未能确认原版服务进程与安装文件一致。",
	"signature":       "未能通过本机缓存验证原版文件签名。",
	"version":         "未核实原版版本，或该版本尚未通过保留身份测试。",
	"state_access":    "当前权限无法核对原版状态文件属性。",
	"state":           "未能确认原版状态文件存在且位置符合要求。",
}

func (i inspection) decision() (route, []string) {
	e := i.stock
	if i.transferInProgress || i.ownership == productUncertain {
		return blocked, []string{"ownership"}
	}
	if i.ownership == productInstalled {
		return blocked, []string{"independent"}
	}
	if i.originalUnavailable && i.evidence == journalPresent {
		return blocked, []string{"ownership"}
	}
	if e.Workstation == e.ServerX64 {
		return blocked, []string{"platform"}
	}
	if i.evidence != journalPresent && i.supplement != "" && i.supplement != "missing" &&
		(i.supplement != "present" || i.evidence != preparedOnly) {
		return blocked, []string{"recovery"}
	}
	// Recovery can still be necessary when the trial service or core went
	// missing. Reopen only an authenticated recovery kit, never repair here.
	if i.recovery == "access_denied" || i.private == "access_denied" {
		return blocked, []string{"recovery_access"}
	}
	if i.recovery == "present" && i.private == "present" {
		switch i.evidence {
		case preparedOnly:
			if e.Destination != "present" || i.profile != "missing" || e.Service == "missing" {
				return blocked, []string{"prepared"}
			}
			// Reuse still requires the original and both signed directories.
			// It must never go through publish() a second time.
		case incomplete:
			return blocked, []string{"incomplete"}
		case journalPresent:
			return resume, nil
		default:
			return blocked, []string{"recovery_access"}
		}
	} else {
		if i.recovery != "missing" || i.private != "missing" || !i.noGuard || i.evidence != undetermined {
			return blocked, []string{"recovery"}
		}
		if e.Destination != "missing" || i.profile != "missing" {
			return blocked, []string{"destination"}
		}
	}
	return i.originalDecision()
}

func (i inspection) originalDecision() (route, []string) {
	e := i.stock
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

// Only classify fixed names and attributes. Never read an identity, backup
// or journal in Preview. The matching recovery operator owns the record.
func recoveryFiles(ctx context.Context, dir string) (result recoveryEvidence) {
	if ctx.Err() != nil {
		return undetermined
	}
	f, err := os.Open(dir)
	if err != nil {
		return undetermined
	}
	defer func() {
		if f.Close() != nil {
			result = undetermined
		}
	}()
	result = preparedOnly
	for {
		if ctx.Err() != nil {
			return undetermined
		}
		files, err := f.ReadDir(32)
		for _, file := range files {
			if file.Name() == "trial.record" && file.Type().IsRegular() {
				return journalPresent
			}
			switch file.Name() {
			case "writer.lock", "wizard.lock", "recovery.pulse":
				if !file.Type().IsRegular() {
					result = incomplete
				}
			default:
				result = incomplete
			}
		}
		if errors.Is(err, io.EOF) {
			return result
		}
		if err != nil {
			return undetermined
		}
	}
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
	i.supplement = dir(filepath.Dir(paths.RecoverySlot(true).Recovery))
	if i.private == "present" && (i.recovery == "present" || i.supplement == "present") {
		i.evidence = recoveryFiles(ctx, paths.Private)
	}
	i.ownership = registration(release.WindowsOwnerProduct)
	i.transferInProgress = dir(ownershipStage(paths)) != "missing"
	if i.evidence == journalPresent {
		i.originalUnavailable = windowsfull.TrialLocation(ctx, paths.Original, false) != "present"
	}
	// A staged directory is not evidence of activation. Only the configured
	// service can select it for an existing transaction.
	quality := dir(filepath.Dir(paths.QualitySlot().Recovery))
	pathSlot := dir(filepath.Dir(paths.PathSlot().Recovery))
	previous := dir(filepath.Dir(paths.Release25dSlot().Recovery))
	collector := dir(filepath.Dir(paths.CollectorSlot().Recovery))
	refresh := dir(filepath.Dir(paths.RefreshSlot().Recovery))
	if (i.supplement == "present" || quality == "present" || pathSlot == "present" || previous == "present" || collector == "present" || refresh == "present") && !i.noGuard {
		selected, err := configuredSlot(ctx, paths)
		if err != nil {
			return paths, i, err
		}
		if selected.UsesQualityRecovery() || selected.UsesPathRecovery() || selected.Uses25dRecovery() || selected.UsesCollectorRecovery() || selected.UsesRefreshRecovery() {
			if dir(filepath.Dir(selected.Recovery)) != "present" || i.evidence != journalPresent {
				return paths, i, errGuardConfig
			}
			paths = selected
		} else if selected.UsesUpdatedRecovery() {
			paths = selected
			if i.evidence == journalPresent {
				i.recovery = i.supplement
			}
		}
	}
	return paths, i, ctx.Err()
}

// Only an allowlisted version and decision leave the read-only preview.
type Report struct {
	Version  string   `json:"full_version"`
	Original string   `json:"original_version,omitempty"`
	Action   route    `json:"action"`
	Prepared bool     `json:"prepared,omitempty"`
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
	r.Prepared = r.Action == preserve && i.evidence == preparedOnly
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
		if r.Prepared {
			msg = "已准备迁移组件，未发现迁移记录。使用同版安装包重新核对并继续迁移，不会重复部署。"
		} else {
			msg = "原版符合初步版本和服务条件。正式试用还要核验无人值守、签名、备份、控制台和恢复服务。"
		}
	case resume:
		msg = "发现迁移记录。请使用配套的签名安装程序查看当前阶段，保留原版和备份。"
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
	text, err := windows.UTF16PtrFromString(customerText(message))
	if err != nil {
		return 0, err
	}
	title, err := windows.UTF16PtrFromString("Tailnet Observer · Windows Full")
	if err != nil {
		return 0, err
	}
	return windows.MessageBox(0, text, title, flags|windows.MB_SETFOREGROUND)
}
