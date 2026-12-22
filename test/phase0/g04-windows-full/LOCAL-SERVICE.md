# G04 Windows Full 服务宿主离线验证

2026-12-12，依据 [PRD](../../../PRD.md) D03、T18、T19、T28、T40、T55、T56、
AT11、G04 和 [ADR-0005](../../../docs/adr/0005-private-runtime-boundaries.md)。
本记录补充 [G04 原始报告](REPORT.md) 中占位入口之后的进展。G04 仍为 `IN_PROGRESS`。

## 在 Windows x64 上复现

从仓库根目录运行，使用根模块指定的 Go 工具链及已缓存的依赖。

```powershell
go test -count=1 ./cmd/observer-agent-full ./internal/windowsfull
go vet ./cmd/observer-agent-full ./internal/windowsfull
go build -o build/bin/observer-agent-full.exe ./cmd/observer-agent-full
.\build\bin\observer-agent-full.exe doctor
$LASTEXITCODE
```

在支持 Go 竞态检测的 Windows x64 工具链上，可额外执行
`go test -race -count=5 ./cmd/observer-agent-full ./internal/windowsfull`。
测试通过进程内通道模拟服务控制请求，使用虚拟时钟验证超时。
本地复现无需注册、启动或停止任何 Windows 系统服务。

## 自检结果

本轮在 Windows x64 使用 Go 1.26.1 完成两个包的 `-race -count=5` 测试。
构建后的 Windows amd64 和 arm64 程序分别读取到 PE Machine 值 `0x8664` 和
`0xAA64`。Linux amd64 交叉构建通过，该平台只提供明确的“不支持”提示。

在 Windows Build 26300 的本机上运行 `doctor`，退出码为 `3`，输出如下。

```json
{"windows_build":26300,"native_arch":"amd64","binary_arch":"amd64","windows_10_11_x64_target":true,"wintun_0_14_1_sha256":"missing","wintun_signature":"not_checked","vpn_backend":"not_linked","ready":false}
```

- `windows_10_11_x64_target` 只核对工作站系统类别、版本和原生及程序架构。ARM64 仅用于构建验证。
- `wintun_0_14_1_sha256` 按程序架构对照原始报告中的 DLL 长度和 SHA-256。
  `missing` 仅表示程序同目录下缺少 `wintun.dll`。其他取值有 `match`、`mismatch`、
  `unreadable`、`unsupported_arch`。命令不会搜索系统路径、加载 DLL 或安装驱动。
  即使匹配，签名状态仍为 `not_checked`。
- `doctor` 退出码 `3` 表示报告已生成，Full 尚未就绪。当前未链接 VPN 后端，
  `ready` 始终为 `false`。非 Windows 平台或执行失败返回 `1`，命令参数错误返回 `2`。

## 服务边界

`service` 只供 Windows 服务控制管理器（SCM）调用。当前构建缺少 Full 后端，
宿主会在 `StartPending` 后以 `ERROR_NOT_SUPPORTED` 退出，不会报告 `Running`。
离线测试使用可注入后端验证初始化、状态查询、停止、系统关机、取消、错误和超时。
只有后端主动发出就绪信号后，宿主才接受停止与系统关机请求。

AT11 仍需实机验证安装与卸载、服务自启动、无人值守、签名与驱动加载、GUI、
VPN 连通及 RDP 等项目。本轮未操作真实 SCM 服务、驱动、网卡或 VPN。
