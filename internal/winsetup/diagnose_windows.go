//go:build windows && amd64

package winsetup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/molicherry/Tailnet-Observer/internal/windowsfull"
)

type installerExit int

func (e installerExit) Error() string { return "Windows Installer did not complete" }

// Only documented MSI categories may be copied. An arbitrary child status,
// command line, working directory or stderr must never reach the window.
func (e installerExit) guidance() string {
	switch e {
	case 1602:
		return "MSI 1602　用户取消了安装。"
	case 1603:
		return "MSI 1603　Windows Installer 返回安装失败，具体原因尚未确认。请在本机查看应用程序事件中的 MsiInstaller 记录。"
	case 1618:
		return "MSI 1618　其他安装正在进行。请等待该安装完成。"
	case 1619, 1620:
		return fmt.Sprintf("MSI %d　Windows Installer 无法打开或识别安装组件。请从原发行渠道核对安装包。", int(e))
	case 1625:
		return "MSI 1625　系统策略阻止了安装。请联系管理员，保留系统防护。"
	case 1633:
		return "MSI 1633　当前系统平台不支持此安装组件。"
	case 1638:
		return "MSI 1638　检测到已安装的其他版本。请先核对原有安装及恢复状态。"
	default:
		return "Windows Installer 未确认安装成功。请在本机核对安装状态。"
	}
}

func problemMessage(err error) string {
	var problem preflightProblem
	var msi installerExit
	var issue windowsfull.RestoredIssue
	switch {
	case errors.As(err, &msi):
		return msi.guidance()
	case errors.Is(err, errGuardUnknown):
		return "KIT08　未能确认恢复服务的最终状态，已停止迁移。请保留两套程序，重新打开安装包查看诊断日志。"
	case errors.Is(err, errGuardReverted):
		return "KIT07　更新未完成。已重新核实旧恢复服务运行中，未切换 VPN。"
	case errors.As(err, &issue) && issue.Error() != "":
		return issue.Error()
	case errors.Is(err, errPriorRun):
		return "REC04　此记录仍须由原 25d 恢复程序处理。请保留现有组件，按原试用期限和恢复记录操作。"
	case errors.Is(err, errRestoreProof):
		return "REC05　未能核对 25d 的原版连接、身份、封存备份或交接记录。已停止更新，请保留原版及所有恢复文件。"
	case errors.Is(err, errGuardBusy):
		return "KIT05　恢复目录忙、权限不符、出现新记录或原版状态改变。请关闭其他迁移向导后重新检查。"
	case errors.Is(err, errGuardConfig), errors.Is(err, errGuardRestart):
		return "KIT06　无法核实恢复服务的配置、程序或启动状态。请保留已有组件，重新检查。"
	case errors.Is(err, errChanged):
		return "本机环境在检查期间发生了变化。请重新查看检测结果后选择安装方式。"
	case errors.Is(err, errPair):
		return "已安装的组件和此安装包不匹配，或未能核实签名。请保留已有程序及备份，使用上次配套的安装包。"
	case errors.Is(err, errPriorVersion):
		return "本机已准备的旧版恢复程序只支持原版 1.104.7、1.106.4 和 1.106.6。请保留组件和原版，不能用新版覆盖。"
	case errors.Is(err, errRuntimeStamp):
		return "无法确认当前 Tailscale 版本。请保留原版。若刚更新过，请等更新完成后重新检查。"
	case errors.Is(err, errLiveCheck), errors.Is(err, errAdapter), errors.Is(err, errAddresses):
		return "暂时无法核实这台电脑的连接。请确认原版 Tailscale 已连接，等网络恢复后重新检查。"
	case errors.As(err, &problem):
		return "本次检查未部署组件或切换 VPN。\n\n" + windowsfull.StateGuidance(problem.cause)
	default:
		return ""
	}
}

// Read only after an administrator explicitly requests details or confirms
// migration. Detect interactive profiles before staging even with TPM storage.
func (log *diagnosticLog) checkPreserve(parent context.Context, p windowsfull.TrialPaths, i inspection) error {
	if i.choice() != preserve {
		return errChanged
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	log.original(ctx, p, i)
	return errors.Join(log.first, ctx.Err())
}

// Only these phase names may reach diagnostics. The optional conversion
// check uses the fixed run ID in memory to match backup names, never logs it.
var phases = map[string]string{
	"switching":               "切换中，请保留恢复服务并在独立控制台复核。",
	"awaiting-login":          "等待登录。请使用与本次迁移配套的恢复程序。",
	"awaiting-identity":       "等待核对原节点。请按原截止时间继续。",
	"awaiting-business-check": "等待核对实际业务。请按原截止时间继续。",
	"committing":              "正在确认，请勿再次切换。",
	"committed":               "已确认保留 Full。只有需要回到原版时才选择恢复。",
	"recovering":              "正在回退，勿反复请求恢复或停用恢复服务。",
	"console-required":        "自动恢复次数已用完。请通过独立控制台用原配恢复程序核对状态，保留原版和备份，不要重复迁移或重新登录。",
	"restored":                "记录显示已恢复原版。请再次核对原版连接和业务。",
}

var statusLine = regexp.MustCompile(`^Run ([0-9a-f]{32})  phase=([a-z-]{1,32})  original=([0-9]+\.[0-9]+\.[0-9]+)  automatic=(true|false)\r?$`)

type recordedRun struct{ id, phase, version string }

func parseRecordedRun(data []byte) recordedRun {
	line, _, _ := bytes.Cut(data, []byte{'\n'})
	if m := statusLine.FindSubmatch(line); m != nil && phases[string(m[2])] != "" {
		return recordedRun{string(m[1]), string(m[2]), string(m[3])}
	}
	return recordedRun{}
}

func phaseFromStatus(data []byte) string {
	return phases[parseRecordedRun(data).phase]
}

type statusBuffer struct {
	b [4096]byte
	n int
}

func (w *statusBuffer) Write(p []byte) (int, error) {
	n := copy(w.b[w.n:], p)
	w.n += n
	if n != len(p) {
		return n, io.ErrShortWrite
	}
	return n, nil
}

// Called only with a verified and pinned recovery operator and a recorded
// transaction. Do not use the status command to initialize a new writer lock.
func recordedPhase(ctx context.Context, p windowsfull.TrialPaths) string {
	return phases[readRecordedRun(ctx, p).phase]
}

func readRecordedRun(ctx context.Context, p windowsfull.TrialPaths) recordedRun {
	lock := windowsfull.TrialLocation(ctx, filepath.Join(p.Private, "writer.lock"), false)
	if lock != "empty" && lock != "present" {
		return recordedRun{}
	}
	child := exec.CommandContext(ctx, p.Recovery, "windows", "status")
	child.Dir = filepath.Dir(p.Recovery)
	child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var output statusBuffer
	defer clear(output.b[:])
	child.Stdout = &output
	if child.Run() != nil || ctx.Err() != nil {
		return recordedRun{}
	}
	return parseRecordedRun(output.b[:output.n])
}

var backupName = regexp.MustCompile(`^[0-9a-f]{32}(-before\.bin|-stopped\.bin|\.handoff|\.closed)$`)

func countBackups(ctx context.Context, dir string) (result string) {
	f, err := os.Open(dir)
	if err != nil {
		return ""
	}
	defer func() {
		if f.Close() != nil {
			result = ""
		}
	}()
	var before, stopped, open, closed int
	for ctx.Err() == nil {
		entries, err := f.ReadDir(32)
		for _, item := range entries {
			if !item.Type().IsRegular() || !backupName.MatchString(item.Name()) {
				continue
			}
			switch item.Name()[32:] {
			case "-before.bin":
				before++
			case "-stopped.bin":
				stopped++
			case ".handoff":
				open++
			case ".closed":
				closed++
			}
		}
		if errors.Is(err, io.EOF) {
			return fmt.Sprintf("备份文件　停服前 %d 份，停服后 %d 份\n交接文件　未关闭 %d 份，已关闭 %d 份", before, stopped, open, closed)
		}
		if err != nil {
			return ""
		}
	}
	return ""
}
