//go:build windows && amd64

package winsetup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/release"
	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
	"golang.org/x/sys/windows"
)

// Only constants and explicitly validated scalar fields reach the display.
// In particular, never format an error, a service path or LocalAPI response.
type diagnosticLog struct {
	revised      bool // exact additional stock revision, never a service authorization
	cleanFull    bool // current inspection matched the signed clean host
	ownedFull    bool // verified conversion, not just the existence of an MSI entry
	lines        []string
	issues       []string
	first        error
	firstHelp    string
	priorFailure bool
	verifiedOld  bool // connection verified at the end of this update, not inferred from a later scan
}

func (r *diagnosticLog) section(s string) {
	r.lines = append(r.lines, "", "—— "+s+" ——")
}
func (r *diagnosticLog) good(code, text string) {
	r.lines = append(r.lines, "[通过] "+code+"  "+text)
}
func (r *diagnosticLog) note(code, text string) {
	r.lines = append(r.lines, "[提示] "+code+"  "+text)
}
func (r *diagnosticLog) fail(code, text string, reason error) {
	if r.first == nil {
		r.first = reason
		r.firstHelp = text
	}
	r.issues = append(r.issues, code)
	r.lines = append(r.lines, "[检查] "+code+"  "+text)
}
func (r *diagnosticLog) condition(code string, ok bool, pass, fail string) {
	if ok {
		r.good(code, pass)
	} else {
		r.fail(code, fail, errLiveCheck)
	}
}

type diagnosticView struct{ headline, text string }

// This description is about an observation. Never declare installation,
// rollback or approval based on a zero error count.
func (r diagnosticLog) view(start time.Time) diagnosticView {
	summary := "检查结束 · 未发现所查项目异常。正式操作仍需单独验证。"
	if len(r.issues) > 0 {
		summary = fmt.Sprintf("有 %d 项需要关注 · 请先查看 %s", len(r.issues), r.issues[0])
	} else if r.verifiedOld {
		summary = "新版未安装 · 更新结束时已核实旧版 Full 在线"
	} else if r.priorFailure {
		summary = "上次操作未确认完成 · 请查看本次向导操作记录"
	}
	lines := []string{"Tailnet Observer · Windows Full " + release.WindowsCoreBase + " · 安装诊断日志",
		start.Format("2006-01-02 15:04:05 -07:00") + "  " + summary,
		"仅检查当前状态，不切换服务、不调整网络。未执行的检查不代表通过。"}
	if len(r.issues) > 0 {
		lines = append(lines, "本次需关注的项目　"+strings.Join(r.issues, "、"))
	}
	lines = append(lines, r.lines...)
	lines = append(lines, "", "请保留现有程序、恢复记录和备份。日志不含账号、节点标识、网络地址或原始配置。")
	return diagnosticView{headline: summary, text: strings.Join(lines, "\r\n")}
}

type attemptStep uint8

const (
	stepChecked attemptStep = iota + 1
	stepClean
	stepStage
	stepWizard
	stepUpdating
	stepUpdated
	stepDeclined
	stepFailed
	stepOriginalVerified
)

type attemptEvent struct {
	at     time.Time
	step   attemptStep
	detail string
}

// This list belongs to the current launcher only. A previous process's
// actions or the reason for an earlier disconnection cannot be inferred.
type attemptTrace []attemptEvent

func (t *attemptTrace) add(step attemptStep) {
	const maxEvents = 12
	if len(*t) >= maxEvents {
		*t = (*t)[len(*t)-maxEvents+1:]
	}
	*t = append(*t, attemptEvent{at: time.Now(), step: step})
}

// Retain only fixed reason codes and allowlisted guidance from this attempt.
// A later read may no longer show a transient error.
func (t *attemptTrace) failure(err error, checks diagnosticLog) {
	t.add(stepFailed)
	var detail string
	var notice windowsfull.WizardNotice
	var removal removalPreflight
	switch {
	case errors.As(err, &removal):
		detail = ownershipAdvice(removal.cause) + " 未切换 VPN。可选“仅迁移”保留原版。"
	case errors.Is(err, errOwnerReceipt):
		detail = ownershipAdvice(err)
	case len(checks.issues) > 0:
		detail = "原版预检未通过，未执行切换。涉及项目　" + strings.Join(checks.issues, "、") + "。"
	case errors.Is(err, ErrExplained) && errors.As(err, &notice) && notice.Error() != "":
		detail = notice.Error()
	case errors.Is(err, ErrExplained):
		detail = "迁移向导已显示错误，未返回具体项目。"
	case errors.Is(err, context.DeadlineExceeded):
		detail = "检查在规定时间内未完成。"
	default:
		detail = strings.ReplaceAll(problemMessage(err), "\n", " ")
		if detail == "" {
			switch {
			case errors.Is(err, errPackage):
				detail = "安装组件或本机条件未通过核对。请保留当前程序和备份。"
			case errors.Is(err, fs.ErrPermission):
				detail = "系统拒绝访问。请核对本机权限，勿修改保护设置。"
			case errors.Is(err, fs.ErrExist):
				detail = "目标位置已存在。为保护现有安装，已停止操作。"
			case errors.Is(err, fs.ErrNotExist):
				detail = "未找到必需的程序或文件。请核对安装版本与恢复记录。"
			default:
				detail = "这一步未能完成，程序没有返回可安全展示的具体原因。"
			}
		}
	}
	(*t)[len(*t)-1].detail = detail
}

func (r *diagnosticLog) history(trace attemptTrace) {
	if len(trace) == 0 {
		return
	}
	r.section("本次向导操作 · 以下时间为本机时间")
	r.verifiedOld = trace[len(trace)-1].step == stepOriginalVerified
	for _, ev := range trace {
		var what string
		switch ev.step {
		case stepChecked:
			what = "开始检查原版，尚未进入切换。"
		case stepClean:
			what = "开始检查全新安装组件及 Windows Installer 安装条件。"
		case stepStage:
			what = "进入组件部署检查。"
		case stepWizard:
			what = "核对配套程序，准备交给迁移向导。"
		case stepUpdating:
			what = "已同意更新空闲恢复组件，尚未切换 VPN。"
		case stepUpdated:
			what = "已核对新恢复组件，切换 VPN 仍须单独确认。"
		case stepDeclined:
			what = "已取消更新恢复组件，未执行迁移。"
		case stepOriginalVerified:
			r.good(ev.at.Format("15:04:05"), "已核实旧版 Full 在线，设备身份、地址和网络设置与更新前一致。")
			continue
		case stepFailed:
			r.priorFailure = true
			what = ev.detail
			if what == "" {
				what = "上一步未确认完成。"
			}
		default:
			continue
		}
		if ev.step == stepFailed {
			r.lines = append(r.lines, "[未完成] "+ev.at.Format("15:04:05")+"  "+what)
		} else {
			r.note(ev.at.Format("15:04:05"), what)
		}
	}
	r.note("NOW", "以下是重新查询的当前状态，不能据此推断之前的操作已成功。")
}

func (r *diagnosticLog) machine(i inspection, version uint32, elevated bool) {
	r.section("系统与原版服务")
	system := "系统类型未核实"
	switch {
	case i.stock.Workstation && !i.stock.ServerX64:
		system = "Windows 10 / 11 x64"
	case i.stock.ServerX64 && !i.stock.Workstation:
		system = "Windows Server x64 桌面体验"
	}
	r.note("SYS01", fmt.Sprintf("%s · 系统构建 %d", system, version))
	r.condition("SYS02", elevated, "当前窗口具有管理员权限。", "请关闭后以管理员身份打开，保留文件原有权限。")
	action, why := i.decision()
	if r.ownedFull && i.convertedCandidate() {
		r.good("PLAN", "已核对独立安装的 Full、服务和驱动。可以更新桌面或打开监控同步。")
		r.good("OWN", "Observer 已接管安装。原版已移除，旧迁移记录仅供核对。")
		action = configure
	} else if r.cleanFull && cleanDesktopCandidate(i) {
		r.good("PLAN", "已核对全新安装的 Full 和驱动，可在客户端开启监控同步。")
		action = configure
	}
	switch action {
	case configure:
		// No original or migration preflight applies to an independent host.
	case clean:
		r.note("PLAN", "未发现原版或已有迁移，适用全新安装条件检查。")
	case preserve:
		if i.evidence == preparedOnly {
			r.note("PLAN", "已有准备组件，未发现迁移记录。无需恢复或重复部署。")
		} else {
			r.note("PLAN", "已识别原版，需核对能否保留原节点。")
		}
	case resume:
		r.note("PLAN", "发现原事务，请以其恢复记录和原截止时间为准。")
	default:
		for _, code := range why {
			if label, ok := reasons[code]; ok {
				r.fail("PLAN", label, errChanged)
			}
		}
	}
	switch {
	case i.stock.Service == "missing":
		r.note("SVC01", "未检测到 Tailscale 服务。")
	case i.stock.Service == "running" && i.stock.Layout == "standard" && i.stock.RunningImage == "path_matched":
		r.good("SVC01", "原版服务正在运行，进程路径已核对。")
	case i.stock.Service == "running" && i.stock.Layout == "other" && action == configure:
		r.good("SVC01", "Observer Full 服务正在运行，进程路径已核对。")
	case i.stock.Service == "running" && i.stock.Layout == "other":
		r.note("SVC01", "服务正在运行，配置与原版不同。")
	case i.stock.Service == "stopped":
		r.note("SVC01", "Tailscale 服务已停止。")
	default:
		r.note("SVC01", "未能确认服务为正在运行的原版。")
	}
	switch i.stock.Startup {
	case "automatic":
		r.note("BOOT", "服务启动类型为自动。")
	case "manual":
		r.note("BOOT", "服务启动类型为手动。")
	case "delayed":
		r.note("BOOT", "服务启动类型为延迟启动。")
	case "disabled":
		r.note("BOOT", "服务已禁用。")
	default:
		if i.stock.Service != "missing" {
			r.note("BOOT", "服务启动类型未核实。")
		}
	}
	if i.stock.Layout == "standard" {
		if versionNumber.MatchString(i.stock.FileVersion) {
			v := i.stock.FileVersion
			r.condition("VER01", release.CanPreserveWindows(v), "原版文件版本 "+v+" 在允许范围内。", "原版文件版本 "+v+" 暂未通过兼容性验证。")
		} else {
			r.note("VER01", "无法取得可信的原版文件版本。")
		}
		r.condition("FILE01", i.stock.Signature == "verified_cached", "原版缓存签名核验通过。", "未能通过本机缓存核对原版签名。")
	}
}

func (r *diagnosticLog) recordPhase(i inspection, phase string) {
	switch {
	case phase == "":
		r.fail("REC03", "未能确认记录阶段。不要重复执行切换或恢复。", errPair)
	case r.ownedFull && i.convertedCandidate() && phase == phases["committed"]:
		r.note("REC03", "已确认保留 Full。独立安装不再提供原版恢复。")
	case i.transferInProgress || i.ownership != productMissing || i.originalUnavailable:
		r.fail("REC03", "当前安装归属与恢复记录尚未核对一致。请使用独立控制台检查，勿重复转换或恢复。", errOwnership)
	case phase == phases["console-required"]:
		if i.stock.Service == "running" && i.stock.Layout == "standard" && i.stock.RunningImage == "path_matched" {
			phase = "原版进程正在运行，恢复记录尚未确认原节点、地址和策略。" + phase
		}
		r.fail("REC03", phase, errPair)
	case phase == phases["recovering"]:
		r.fail("REC03", phase, errPair)
	default:
		r.note("REC03", phase)
	}
}

// A retained installation can intentionally run the earlier signed image.
// This diagnostic only describes the current source. It never authorizes a
// switch or establishes the outcome of an earlier attempt.
func (r *diagnosticLog) retainedSource(p windowsfull.TrialPaths, run recordedRun, image string, checked updateBaseline, err error) {
	expected := updateBaseline{p: p, run: run, image: image}
	if err != nil || !expected.sameInstallation(checked, "") || !usableNetwork(checked.sample, time.Now()) {
		r.fail("KIT02", "未能核实旧版 Full 的签名、安装记录和当前连接。请保留原有程序和备份。", errPair)
		return
	}
	r.good("KIT02", "已核实当前旧版 Full 的签名、驱动和安装记录。")
	r.good("UPD04", "已核实旧版 Full 的当前连接、地址和网络设置。")
}

func (r *diagnosticLog) recovery(ctx context.Context, k Keys, p windowsfull.TrialPaths, i inspection, payload fs.FS) {
	r.section("迁移记录、备份与组件")
	switch i.evidence {
	case preparedOnly:
		r.note("REC01", "只发现准备组件，没有迁移记录。")
	case journalPresent:
		r.note("REC01", "发现迁移记录，待核实阶段。")
	case incomplete:
		r.fail("REC01", "发现无对应记录的备份或未知文件。请保留现场。", errPair)
	default:
		if i.private == "missing" && i.recovery == "missing" {
			r.note("REC01", "未发现已部署的迁移组件。")
		} else {
			r.note("REC01", "无法确认恢复目录或记录，不能据此判断已恢复。")
		}
	}
	if i.private == "present" {
		if counts := countBackups(ctx, p.Private); counts != "" {
			for _, line := range strings.Split(counts, "\n") {
				r.note("REC02", line)
			}
		} else {
			r.note("REC02", "备份数量暂不可用。")
		}
	}
	if i.noGuard {
		r.note("GUARD", "未发现独立恢复服务。首次检查时可能尚未部署。")
	} else {
		switch p.RecoveryActivity(ctx) {
		case "running":
			if r.ownedFull && i.convertedCandidate() {
				r.note("GUARD", "恢复服务正在运行，历史记录和备份已保留。")
			} else {
				r.note("GUARD", "恢复服务正在运行，正式迁移还需单独校验配置和心跳。")
			}
		case "stopped":
			r.note("GUARD", "恢复服务已停止。")
		default:
			r.note("GUARD", "恢复服务状态或进程归属暂不可核实。")
		}
	}
	if i.evidence != preparedOnly && i.evidence != journalPresent {
		return
	}
	if public(k.Migration) == nil || payload == nil {
		r.fail("KIT01", "当前检查器未提供配套验签材料。", errPair)
		return
	}
	var lock windowsfull.TrialLock
	defer func() {
		if lock.Close() != nil {
			r.fail("KIT03", "组件只读核验未能正常结束。", errPair)
		}
	}()
	previous, err := k.operator(ctx, &lock, p, i, payload)
	canUpdate := needsNewOperator(i, previous, r.revised)
	if err != nil && !(errors.Is(err, errPriorVersion) && canUpdate) {
		r.fail("KIT01", problemMessage(err), errPair)
		return
	}
	if previous == guard25d {
		r.good("KIT01", "已核实 25d 的恢复程序签名。")
	} else if previous == guard25e {
		r.good("KIT01", "已核实 25e / 25f 安装的恢复程序，原记录继续由原配组件处理。")
	} else if previous == guard25h {
		r.good("KIT01", "已核实 25h 的恢复程序签名，保留原有组件和记录。")
	} else if previous == guard25i {
		r.good("KIT01", "已核实 25i 的恢复程序签名，保留原有组件和记录。")
	} else if previous != currentKit {
		r.good("KIT01", "上一批恢复程序已验签，沿用原有版本限制。")
	} else if p.UsesUpdatedRecovery() {
		r.good("KIT01", "已核实更新后的恢复组件签名。")
	} else {
		r.good("KIT01", "本批恢复程序已验签。")
	}
	var run recordedRun
	if i.evidence == journalPresent {
		run = readRecordedRun(ctx, p)
		r.recordPhase(i, phases[run.phase])
	}
	if run.phase == "committed" && i.choice() == resume && i.stock.Layout == "other" && i.stock.Service == "running" {
		if image := windowsfull.ManifestDigest(ctx, p.FullDir); release.RefreshSource(image) {
			var pins windowsfull.TrialLock
			source, e := k.checkRefresh(ctx, payload, &pins)
			r.retainedSource(p, run, image, source.updateBaseline, errors.Join(e, pins.Close(), ctx.Err()))
			return
		}
	}
	match := k.matchFull(ctx, &lock, p, payload, previous)
	r.condition("KIT02", match, "Full 签名、驱动和配套版本核验通过。", "Full 文件或签名不匹配。请保留现有文件和备份。")
	if match && canUpdate {
		r.note("KIT04", "迁移前需更新空闲恢复组件。选择“迁移现有 Tailscale”，在“检查并继续”后单独确认。原版保持运行。")
	}
	if match && previous == guard25d && run.phase == "restored" {
		if p != p.RecoverySlot(false) || !restoredEligible(i, run) || !windowsfull.RestoredInventory(ctx, p.Private, run.id) {
			r.fail("REC05", "原版、恢复服务或旧记录的材料不完整。请保留原版和备份。", errRestoreProof)
		} else {
			r.note("KIT04", "上次已恢复原版。选择“继续或恢复已有迁移”后可单独更新恢复组件。更新前会核对原节点与封存备份，切换 VPN 仍需另行确认。")
		}
	}
}

func (k Keys) collect(parent context.Context, payload fs.FS, trace attemptTrace) diagnosticView {
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, 40*time.Second)
	defer cancel()
	var r diagnosticLog
	r.history(trace)
	p, i, err := inspect(ctx)
	isAdmin := windows.GetCurrentProcessToken().IsElevated()
	if err != nil {
		r.fail("SYS00", "无法核对本机安装环境或系统目录。", errChanged)
		return r.view(start)
	}
	var desktop desktopHost
	var eligibleDesktop bool
	files, includesDesktop := desktopPayload(payload)
	if isAdmin && includesDesktop && i.stock.Layout == "other" && i.stock.Service == "running" {
		host, verifyErr := k.verifiedHost(ctx, payload)
		desktop, eligibleDesktop = host, verifyErr == nil && host.paths == p
		r.cleanFull = eligibleDesktop && !desktop.migrated
		r.ownedFull = eligibleDesktop && desktop.migrated && desktop.independent
		if hasOwnershipMSI(payload) && (eligibleDesktop && desktop.migrated && !desktop.independent || i.choice() == preserve) {
			if e := checkOwnershipReboot(ctx); errors.Is(e, errOwnerReboot) {
				r.note("OWN12", "Windows 有待重启处理的文件。转为独立安装前请正常重启。仅迁移和桌面维护可单独检查。")
			} else if e != nil {
				r.note("OWN13", "无法核实系统待重启状态。已暂停独立转换，不影响检查其他操作。")
			}
		}
		if r.ownedFull && !bundleAbsent() {
			r.fail("OWN09", "服务已由 Full 独立管理。原版安装包的登记仍待核实，请在维护页选择“检查原版登记”。", errBundlePending)
		}
	}
	kind, managed := managedRoute(payload)
	if isAdmin && managed {
		r.section("Windows Full 原地更新")
		r.note("SYS01", fmt.Sprintf("%s · Windows x64 构建 %d", originFor(kind).title(), windows.RtlGetVersion().BuildNumber))
		r.good("SYS02", "当前窗口具有管理员权限。")
		if !eligibleDesktop {
			if _, err := k.managedSource(ctx, payload, kind); err != nil {
				code, note := managedAdvice(err)
				r.fail(code, note, err)
			} else {
				r.good("UPD01", "已核实本机安装登记、组件路径、原有程序和服务进程。")
				r.good("UPD04", "已核对两次本机连接状态、网络地址和无人值守设置。")
				if kind == windowsfull.ManagedOwner {
					r.good("UPD07", "已核实原有恢复程序、已确认的迁移记录和备份文件。")
				}
				r.note("PLAN", "可以准备更新。切换前会核实受保护的状态并验证恢复能力。")
			}
			return r.view(start)
		}
		r.good("PLAN", "已核实当前网络核心与安装包匹配。桌面维护不会再次切换 VPN。")
	} else {
		r.machine(i, windows.RtlGetVersion().BuildNumber, isAdmin)
	}
	if isAdmin && i.stock.Layout == "other" && i.stock.Service == "running" && p.RunningFull(ctx) {
		r.note("FULL", "已核实当前服务进程来自 Full 目录。")
	}
	if isAdmin && !managed && i.choice() == preserve {
		r.section("原版运行检查")
		r.original(ctx, p, i)
	} else if !managed {
		r.note("API00", "当前不适用原版预检，未读取本机偏好和原版状态内容。")
	}
	if isAdmin && !managed && ctx.Err() == nil {
		r.recovery(ctx, k, p, i, payload)
	}
	if eligibleDesktop && ctx.Err() == nil {
		r.section("桌面采集")
		r.note("MON01", "Full 可配置监控。此处不读取个人采集配置，未验证注册、审批或上报。")
		if windowsfull.TrialLocation(ctx, desktop.directory(), true) == "missing" {
			r.note("MON02", "桌面组件尚未安装。选择“安装并打开客户端”即可安装，不切换 VPN。")
		} else if pinDesktop(ctx, desktop.directory(), files) == nil {
			r.good("MON02", "桌面组件与本次安装包一致。")
			r.desktopPresence(ctx, filepath.Join(desktop.directory(), desktopExe))
		} else if revision, err := previousDesktop(ctx, desktop.directory()); err == nil {
			r.note("MON02", "已核实 "+revision+" 桌面组件。进程状态见 MON14。仅更新桌面时系统 VPN 保持运行。")
			r.desktopPresence(ctx, filepath.Join(desktop.directory(), desktopExe))
		} else {
			r.fail("MON02", "无法核对现有桌面组件。保留原有文件，不覆盖或重复迁移。", errLiveCheck)
		}
	} else if includesDesktop && isAdmin && cleanDesktopCandidate(i) {
		r.fail("MON01", "当前服务或驱动与全新安装包的匹配状态未核实。请保留现有程序。", errDesktop)
	}
	if next, after, e := inspect(ctx); e != nil || next != p || after != i {
		r.fail("RECHECK", "检查期间环境发生变化或复核未完成，请重新检查。", errChanged)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		r.fail("TIME", "检查超时。未取得的项目不能作为迁移依据。", errLiveCheck)
	}
	return r.view(start)
}
