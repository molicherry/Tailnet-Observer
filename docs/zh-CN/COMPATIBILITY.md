[English](../../COMPATIBILITY.md) | [简体中文](COMPATIBILITY.md)

# 兼容性

**Observer `25h` 是开发候选版。** 改动正在使用的 VPN 前先看[升级指南](UPGRADE.md)。构建检查、隔离测试和旧版实测覆盖的风险不同。下表说明源码现状，实际发布还需要对应的签名清单、验收证据和已知限制。

## 按用途选组件

| 目的 | 组件和平台 | 先核对什么 |
| --- | --- | --- |
| 监控现有网络 | Linux amd64 或 arm64 上的 [Server](../SYSTEMD.md) | 宿主 VPN 正常时可复用其身份。独立模式会单独入网。只有 amd64 原生套件包含可选的本机 Full 安装程序。 |
| 保留现有 VPN 客户端 | Windows x64 或 Linux 上的 [Lite](../PRIVATE-RUNTIME.md) | Lite 读取现有客户端。核心专有计数和私有路径切换需要 Full。 |
| 在桌面使用一个 VPN | Windows 10 或 11 x64 的 [Windows Full](../../desktop/README.md) | 用完整安装包。向导区分新装、原版迁移和已有 Full 维护。ARM64 编译检查不代表已有可安装的 ARM64 版本。 |
| 在 Windows Server 运行 Full | x64 桌面体验版 2022（20348）或 2025（26100）的[预检](../adr/0046-windows-server-full.md) | 仅独立服务器或成员服务器。排除 Server Core 和域控制器。旧版 [Server 2025 实测](../../test/phase3c/PRESERVE-SERVER-2026-12-20.md)不能代替本候选版及 2022 的实测。 |
| 在 Linux 运行 Full | 有 systemd 和 TUN 的 x86_64 [原生套件](../../deploy/full/README.md) | 迁移前确认有独立恢复通道。原生安装与两个容器架构分别验收。 |
| 为 ARM64 设备准备 Full | Linux arm64 [BusyBox 离线包](../../deploy/full/busybox/README.md) | 可单独安装和核验程序，保持原 VPN、启动脚本和采集状态不变。 |
| 接管已有 BusyBox VPN | [ARM64 管理包](../../deploy/full/busybox/BUSYBOX.md)（私有开发版） | 仅支持已核对的 rcS、rcK 和 S98tailscale 布局。用 `plan --preserve` 检查[指定的 1.106.4 组合](../adr/0137-busybox-preserve-1064.md)或匹配的 1.106.6 能否保留原节点。试用和恢复需独立控制台。[一台 Linux 4.4 设备](../../test/phase3a/BUSYBOX-MONITOR-2026-12-31.md)已保留节点和地址，并由低权限采集器上报。已核对启动项，尚未实测整机重启。 |
| 在手机运行 Full | [独立 Android Full](../ANDROID-FULL.md)，arm64-v8a，最低 API `26`，目标 API `34` | 开发包名为 `org.tailnetobserver.full.dev`。区分[旧版真机记录](../../test/android/FULL-24F.md)和本版 APK 回读。[CI 生成的未签名 APK](../adr/0113-android-ci-review.md) 仅供核验。FlClash 嵌入式路线暂停。 |
| 用容器部署 | Linux amd64 和 arm64 的 [Compose](../../deploy/docker/README.md) | 两个镜像目标为 Server 和私有 DERP。合装时共用一个 VPN 身份。部署前核对 OCI 索引与平台摘要。交叉编译不能证明镜像可以运行。 |
| 使用私有中继 | 同一 Tailnet 里的 [Observer DERP](PRIVATE-DERP.md) | 需要已有路径能到达中继。[手动与自动切换](PRIVATE-PATH.md)要求两端的 Full 都有对应能力且双方同意，默认关闭。 |

**控制平面。** 开发版以官方 Tailscale 和单 Tailnet 为目标。Headscale 保留在 P1。私有中继不能为已断开的 Tailnet 引导入网。Server 可发起变更申请，Manager 单独授权。

## 核对版本

Observer 版本、上游核心和遥测配置标识分别编号。核心版本相同也可能使用不同补丁。请核对[补丁链与依赖来源](../UPSTREAM.md)和实际制品清单。

| Full 客户端 | Tailscale 源码 | 固定提交 | 上报配置标识 |
| --- | --- | --- | --- |
| Linux | `v1.106.6` | `bd219a1824803eebe7d61aa7454d94c684f2d22d` | `full-linux-2` |
| Windows | `v1.106.6` | `bd219a1824803eebe7d61aa7454d94c684f2d22d` | `full-windows-1` |
| Android | `v1.106.6` | `bd219a1824803eebe7d61aa7454d94c684f2d22d` | `full-android-2` |

- **接收端先行。** 先升级接收端，再部署使用新上报配置的 Linux 或 Android Full。接收端继续接受旧 Linux 的 `full-1` 和旧手机的 `full-android-1`，两者对应原 `v1.106.4` 核心（`495fc46e0376ace00c2c941cafd9d43a7be01e73`）。每条记录保留原有配置标识和提交号。
- **数据。** 遥测协议版本 `1`，接收端历史库版本 `5`。历史库版本不适用于单独保存的账号、授权、中继用量和 Manager 状态。参见[版本规则](../VERSIONING.md)和[协议](../PROTOCOL.md)。
- **新旧版本混用。** 客户端版本来自私网上报，服务端版本来自已核实的私网回执。队列状态是可选信息。对时需由后续上报补齐同一次交换。缺失表示未知，采集器失联本身不能证明 VPN 离线。
- **构建与验收。** 新运行组件使用 Go `1.27.5`。参见 [CI](../CI.md)、[Phase 3 证据](../PHASE3-EXIT-REVIEW.md)和[发布核验](../RELEASING.md)。完整安装包签发、各平台实机、镜像检查和公开分发均需要单独证据。

依据 [PRD](../../PRD.md) D02、D03、D06、D10、T30、T36、T40、T55–T57、T64、T67、AT28。
