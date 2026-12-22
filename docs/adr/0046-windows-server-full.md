# ADR-0046 Windows Full 支持 Windows Server 桌面体验版

2026-12-20。根据项目负责人确认的 [PRD](../../PRD.md) D03、T22、T28、T30、T40、T42、T56、G04、AT11、AT12，扩展 [ADR-0024](0024-windows-full-local.md) 和 [ADR-0039](0039-windows-migration-trial.md) 的系统范围。

## 背景与备选

旧版在安装、桌面控制和迁移前要求工作站。单独改 MSI 会让通过安装的服务器仍无法使用桌面控制与迁移。仅判断主版本或内部版本也会混淆共享内核版本的客户端和服务器。考虑过所有 Server 版本共用入口，但 Server Core 缺少本项目依赖的图形外壳，域控制器的恢复风险也需要独立评估。

## 决策

保留 Windows 10/11 原生 x64 工作站。增加 [Server 2022 和 2025](https://learn.microsoft.com/en-us/windows/release-health/windows-server-release-info) 的桌面体验版，分别匹配内部版本 20348、26100。要求原生 AMD64、系统主版本 10、[产品类型](https://learn.microsoft.com/en-us/windows/win32/msi/msintproducttype) 3、64 位注册表中的 `InstallationType` 为 `Server`，且版本匹配。拒绝域控制器、[Server Core](https://learn.microsoft.com/en-us/windows-server/administration/server-core/what-is-server-core)、未知版本和无法核实的环境。

本机诊断与迁移报告保留 `windows_10_11_x64_target` 原义。新增互斥标记 `windows_server_x64_target`。安装器采用原生 AppSearch 获取版本和安装类型，在查询前拒绝外部提供的检测结果。用同一批系统样本分别测试 Windows Installer 和 Go 的判断，并在真实服务器对照。

## 安全和兼容影响

平台匹配只说明可以继续检查。保留已有服务、原版目录、状态文件和 Full 目录的全新安装保护，卸载时仍须校验服务归属。桌面操作继续要求同目录服务、驱动摘要与签名，以及本机权限。迁移还要核对正式签名、恢复服务、快照和独立控制台。只读预检不会切换系统。

Server 2022、Server 2025、Windows 10 和 Windows 11 分列验证。隔离测试覆盖系统识别、原生安装条件和模拟恢复。驱动加载、VPN、重启、RDP、无人值守、业务恢复与卸载需要在可恢复的独立环境另测。
