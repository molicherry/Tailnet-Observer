package windowsfull

import "strings"

// WizardNotice carries only fixed failure categories over the local child
// process pipe. It is never evidence of success or authority to run a command.
type WizardNotice struct {
	Trial    string
	Recovery string
}

var trialMessages = map[string]string{
	"MIG01": "Full 启动时连续 12 秒没有收到可核实的本机响应。请保留原版并检查服务状态。",
	"MIG02": "Full 在 60 秒内未就绪。请检查网络和控制端连接，不要重新登录。",
	"MIG03": "Full 要求登录或批准设备，已中止同机迁移。不要在原节点上重新登录。",
	"MIG04": "Full 首次核验发现节点、网络、地址或策略不一致。不要强行覆盖原版配置。",
	"MIG05": "Full 服务进程或配置未通过复核。",
	"MIG06": "Full 运行版本与已核验的程序不符。",
	"MIG07": "未能核实 Full 交接期间的状态写入。请保留原版和备份。",
	"MIG08": "未能完成 Full 首次身份核验。请保留原版和备份。",
	"MIG09": "Full 首次核验期间试用时限或系统时钟检查未通过。",
}

var recoveryMessages = map[string]string{
	"CHECK":   "请查看 REC03 核对回退结果，并验证原有业务。",
	"WAIT":    "尚未确认原版恢复完成。请查看 REC03，不要重复执行回退。",
	"TIMEOUT": "原版服务已启动，就绪核验超时。请查看 REC03，不要重复执行回退。",
	"CONSOLE": "自动恢复已停止。请在独立控制台核对原版和恢复记录，不要重复执行回退。",
}

func (n WizardNotice) guidance() string {
	trial, recovery := trialMessages[n.Trial], recoveryMessages[n.Recovery]
	if recovery == "" || trial == "" && (n.Trial != "-" || n.Recovery == "CHECK") {
		return ""
	}
	if trial == "" {
		return recovery
	}
	return n.Trial + "　" + trial + " " + recovery
}

func (n WizardNotice) Error() string {
	return n.guidance()
}

// Instructions is the customer-facing equivalent of the fixed diagnostic
// message. Keep Error and Line stable for older installers and support logs.
func (n WizardNotice) Instructions() string {
	if n.guidance() == "" {
		return ""
	}
	var next string
	switch n.Recovery {
	case "CHECK":
		next = "请确认原来的连接和常用业务是否正常。若未恢复，请从独立控制台检查服务和恢复记录。"
	case "WAIT":
		next = "正在核对原版连接。请保留程序和备份，稍后重新检查，不要重复回退。"
	case "TIMEOUT":
		next = "原版服务已经启动，尚未确认连接。请从独立控制台检查网络，不要重复回退。"
	case "CONSOLE":
		next = recoveryMessages[n.Recovery]
	default:
		return ""
	}
	return strings.TrimSpace(trialMessages[n.Trial] + "\r\n\r\n" + next)
}

// Line returns a single allowlisted failure notice, or no bytes if unknown.
// Keep the existing wizard exit code. Older clients produce no notice.
func (n WizardNotice) Line() string {
	if n.guidance() == "" {
		return ""
	}
	return "OW1 " + n.Trial + " " + n.Recovery + "\n"
}

// ParseWizardNotice accepts only an exact, complete line from the child.
func ParseWizardNotice(data []byte) (WizardNotice, bool) {
	if len(data) == 0 || len(data) > 32 {
		return WizardNotice{}, false
	}
	prefix, rest, ok := strings.Cut(string(data), " ")
	if !ok || prefix != "OW1" {
		return WizardNotice{}, false
	}
	trial, recovery, ok := strings.Cut(rest, " ")
	n := WizardNotice{trial, strings.TrimSuffix(recovery, "\n")}
	if !ok || n.Line() != string(data) {
		return WizardNotice{}, false
	}
	return n, true
}
