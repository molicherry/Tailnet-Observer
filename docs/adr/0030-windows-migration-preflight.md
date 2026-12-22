# ADR-0030 Windows 原版迁移的只读预检与恢复边界

2026-12-15 · 实施中。依据 [PRD v1.4](../../PRD.md) 第 7.3、7.4 节、U02、D03、D04、
T18、T22、T28、T30、T40、T42、T56、AT11、AT12 和 G04。
延续 [ADR-0022](0022-linux-full-migration.md) 与 [ADR-0024](0024-windows-full-local.md)。

## 背景与选择

[固定版本](0001-pin-upstream-commits.md)的 Windows 核心在
[系统服务入口](https://github.com/tailscale/tailscale/blob/495fc46e0376ace00c2c941cafd9d43a7be01e73/cmd/tailscaled/tailscaled_windows.go)
使用同名服务，并通过子进程托管网络核心。
[默认状态位置](https://github.com/tailscale/tailscale/blob/495fc46e0376ace00c2c941cafd9d43a7be01e73/paths/paths.go)
与原版重合。仅把两个 EXE 放到不同目录不能隔离状态。上游
[存储实现](https://github.com/tailscale/tailscale/blob/495fc46e0376ace00c2c941cafd9d43a7be01e73/ipn/store/stores.go)
还可能迁移封存格式。复用干净安装包覆盖原版、直接换服务路径或套用 Linux 的
systemd 恢复机制都不能保证 Windows 上可逆。

## 决策

1. 使用独立本机工具 `observer-migrate.exe check-original`，不向 Web、窗口、远程服务或 SDK 暴露。
   Windows 只开放只读预检，无路径、脚本或身份参数。沿用 Linux 已有 CLI 和同一稳定版上限。
   不加入开发版干净安装包。Windows 服务和网络不因检查被启动、停止、登记、卸载或切换。
2. 只查固定的本机服务、架构、工作站类型、已知文件夹和固定位置。按
   [SCM 查询权限](https://learn.microsoft.com/en-us/windows/win32/services/service-security-and-access-rights)
   检查服务配置和当前实例。区分文件是否存在、启动配置是否匹配和进程能否核实。
   未知服务参数、间接路径、链接、权限不足和前后不一致都不能证明可迁移。
3. 仅核对本机程序的[固定版本资源](https://learn.microsoft.com/en-us/windows/win32/api/winver/nf-winver-verqueryvaluew)
   和缓存签名结果。版本号或可验证的文件签名都不能单独证明发布者身份、库格式或可降级性。
   预检不读取、解封、复制或输出原版状态内容，不回显参数、本机位置、账号、进程号和网络标识。
4. 在独立恢复机制、双份受保护备份、状态格式、原版安装与自启策略、目标制品和独立签名均经确认前，
   即使外围证据齐全也返回阻断。禁止用该报告替代迁移授权。缺少保留身份的兼容证据时应保持原版，
   后续在隔离目录由用户确认重登。原有数据、采集身份和历史不会自动迁入。

## 隔离恢复实验

在 `integration,migrationlab` 测试中沿用同一个迁移事务与超时判定。
用独立的合成记录模拟 Windows 上同名服务的单一所有者、启动模式和互斥的状态槽。
原版与候选都不连接真实 SCM。子进程只操作测试创建的专用目录，在关键步骤中断。
父进程检查 [Windows 独占文件句柄](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-createfilew)
确实阻止第二个写入者，再从已落盘的记录恢复。文件先同步再在同一目录内
[提交](https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-movefileexw)，
不把进程异常退出的检查推断为断电安全。
[时限和中断复核](../../test/phase3c/LOCAL-2026-12-15.md#试用时限与最终决定)包括写入确认意图后超时、
调用方取消和最终决定写盘后进程中断。监护只恢复未完成的试用，已确认和已恢复记录应保持原样。没有保存真实凭据、启动配置或原版状态。
测试不向正常命令行增加隐藏入口。管理员与系统账户之间的受保护备份访问和恢复服务仍需独立实测。

## 验证与回退

用合成的配置、版本、文件和进程验证冲突、过期、权限拒绝和清单脱敏。
实际宿主只验证只读路径，拒绝任何切换请求。切换和故障恢复另需独立控制台、可恢复快照、
维护窗口和明确授权，验证原有业务、RDP、启动策略、状态一致性、超时恢复和跨重启恢复。
无论预检结果如何，AT11、AT12 和 G04 都保留。移除该独立工具不改变任何已安装客户端。
