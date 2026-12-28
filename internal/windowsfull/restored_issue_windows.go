package windowsfull

// RestoredIssue is a fixed read-only failure category. No raw error
// strings, transaction IDs or observations cross the child process boundary.
type RestoredIssue int

const (
	RestoredKit RestoredIssue = 31 + iota
	RestoredGuard
	RestoredJournal
	RestoredEvidence
	RestoredService
	RestoredIdentity
	RestoredPrivate
)

func (i RestoredIssue) Error() string {
	switch i {
	case RestoredKit:
		return "REC06　无法核实 25d 的配套程序、目录或新版恢复签名。请保留原有组件。"
	case RestoredGuard:
		return "REC07　无法确认 25d 恢复服务的配置和当前进程。请核对服务状态。"
	case RestoredJournal:
		return "REC08　原事务未恢复、记录已变化或存在其他交接。请先核对原事务。"
	case RestoredEvidence:
		return "REC09　无法核对两份封存备份、关闭的交接记录或原版状态格式。请保留恢复目录。"
	case RestoredService:
		return "REC10　原版服务、启动方式或已签名程序与恢复时的记录不一致。"
	case RestoredIdentity:
		return "REC11　原版尚未就绪，或节点、地址、网络与策略未通过核对。请先检查原版连接。"
	case RestoredPrivate:
		return "REC12　无法核对受保护的恢复目录及权限。请使用管理员权限，勿修改目录权限。"
	}
	return ""
}

func (i RestoredIssue) WindowsMigrationExit() int {
	if i.Error() == "" {
		return 1
	}
	return int(i)
}
