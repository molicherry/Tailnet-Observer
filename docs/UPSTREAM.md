# UPSTREAM.md — 上游补丁链、固定版本与合规矩阵

> Phase 3A 和 3C 共用官方核心的观测补丁。Phase 3B 使用独立的 MetaCubeX、Mihomo 补丁链。
>
> 权威依据：[PRD.md](../PRD.md)（`T27`、`T41`、`T55`、`T56`；第 7.5、11.4 节）

---

## 1. 独立上游补丁链

严禁长期混合修改上游源码；所有针对上游的最小观测钩子与集成补丁均按对应仓库独立维护在 `upstream/` 下：

| 补丁轨 | 上游仓库 | 用途 | 固定 Commit（Phase 0 冻结） |
|---|---|---|---|
| `upstream/tailscale` | `github.com/tailscale/tailscale` | 旧 Linux Full、共享模块与 `derper`/同 revision 验证 `tailscaled` | `v1.106.4` (`495fc46e0376ace00c2c941cafd9d43a7be01e73`) |
| `upstream/wireguard-go` | `github.com/tailscale/wireguard-go` | 仅 Full，现有认证和重放检查通过后的被动计数 | `v0.0.0-20261204003109-5d2f71d36889` |
| `upstream/tailscale` | [官方 v1.106.6](https://github.com/tailscale/tailscale/releases/tag/v1.106.6) | Windows、Linux、Android Full 核心及配套客户端 | `v1.106.6` (`bd219a1824803eebe7d61aa7454d94c684f2d22d`) |
| `upstream/metacubex-tailscale` | `github.com/metacubex/tailscale` | Mihomo 内置 `tsnet` 的最小路径与流量计数钩子 | `v0.0.0-20260821153257-ff0ecd818181` (`ff0ecd81818198276db45f60d6912b4ef518fac4`) |
| `upstream/mihomo` | `github.com/MetaCubeX/mihomo` | `Agent Embedded` 订阅配置、生命周期、受限 Tailscale TCP 回环入站、引导、上报、探测及临时出站重载（`0001` 至 `0009`，见 [ADR-0002](adr/0002-tailscale-inbound-forwarding.md)、[ADR-0023](adr/0023-embedded-private-writer.md) 和 [ADR-0043](adr/0043-ephemeral-outbound-reload.md)） | `v1.19.34` (`0455d0d28c4526937380505153e65a843d8612e8`) |
| `upstream/flclash` | `github.com/chen08209/FlClash` | 仅必要非 UI 构建与内核配置传递集成（**严禁改动 Flutter UI**） | `v0.9.5` (`deba70d80d2af509171f9c6465de9d14719f0399`; `core/Clash.Meta` @ `fea29264f541cba170bb8b7dda84697aa1dbcc3b`) |
| 驱动预编译二进制 | [Wintun](https://www.wintun.net/) | Windows Full 只接受固定架构、大小与摘要的上游原版，另核验系统信任 | `0.14.1`，发行前另核对驱动合规、吊销与实机加载 |

---

### 1.1 Linux Full 补丁顺序（G01、T18、T23、T24、T26、T27）

[构建器](../scripts/build-linux-full/main.go) 核对 `tailscale.com@v1.106.6` 的 Go 模块内容摘要，
在一次性目录依次检查并应用 [0001](../upstream/tailscale/0001-magicsock-observer-hooks.patch) 和
[0002](../upstream/tailscale/0002-linux-full-localapi.patch)，再应用
[0003](../upstream/tailscale/0003-windows-isolated-migration.patch)。0001 计数 MagicSock 收发，
0002 增加按实例隔离的选路日志，只有 `observer_full` 构建才注册本机只读投影。
0003 的独立状态路径仅由 Windows 重登候选启用，普通安装与 Linux 保持原行为。
Linux 继续重放共用的质量、中继、接收、选路和安全补丁，最后添加 [0018 的 Linux 版本标记](../upstream/tailscale/0018-linux-full-revision.patch)。构建时核对六份经比对的身份、存储、服务模板与持久写入源码，详见 [ADR-0122](adr/0122-linux-full-upgrade.md)。采集器和控制客户端使用临时模块清单，Server 和原有的验证对照继续使用旧依赖。

Windows 的常规安装、重登入网和保留身份构建在 0017 后追加 [0019 本机服务只读通道](../upstream/tailscale/0019-windows-background-feed.patch)。仅在 Windows Full 中构建，不能改变普通 LocalAPI 的用户选择或验证规则。按 [ADR-0126](adr/0126-windows-collector-feed.md) 核对服务账号、进程和已启用无人值守的当前网络。不进入其他平台的补丁列表。

[Android Full](ANDROID-FULL.md) 按 T29、T55 与 [ADR-0083](adr/0083-android-full-parity.md) 复用 Windows Full 的 v1.106.6 固定源码和共用观测补丁链。
[暂存命令](../scripts/stage-android-full/main.go) 在独立目录重放 0001–0003、0005–0007 与传输层接收窗口补丁。
随后应用 [0008 平台适配](../upstream/tailscale/0008-android-platform.patch)、[0009 探测适配](../upstream/tailscale/0009-android-echo.patch) 和 [0010 私有收件箱](../upstream/tailscale/0010-android-private-inbox.patch)。
0008 接入系统 VPN、DNS 和应用内目录授权。0009 在核对回包的源、目的和标识后通知等待方，注入队列繁忙时直接拒绝。
0010 仅在 Android Full 构建中启用上游 Taildrop 的本地文件实现。文件先落入当前账号的应用私有目录，导出仍使用 Android 系统文件选择器。构建会核对 Android 实际选入的源文件。
按 [ADR-0085](adr/0085-android-login-followup.md)，应用 [0011 登录结果等待](../upstream/tailscale/0011-android-login-followup.patch) 和 [0012 健康检查初始化](../upstream/tailscale/0012-android-health-start.patch)。0011 给同一登录申请的单次网络等待加上时限，保留原节点身份、拒绝和限流处理。0012 用已有互斥锁保护定时器首次赋值，不改变检查频率。升级上游时要先复核对应回归用例，再逐项判断是否仍需携带补丁。
不应用 0004 的 Windows 服务身份接管。接收端仍保留旧 Android v1.106.4 写入校验。
Android 的 JNI 和系统 VPN 适配器保留在本仓，构建时核对只有一个 Tailscale 核心，不引入 FlClash 或 MetaCubeX。

按 [ADR-0075](adr/0075-passive-link-quality.md)，Linux 在 0003 后、Windows 在 0005 后应用
[0006](../upstream/tailscale/0006-passive-quality.patch)，记录已有首选路径心跳。构建器另核对
两套固定模块都选择同一个传输版本及源码摘要，在一次性目录中重放
[接收窗口补丁](../upstream/wireguard-go/0001-passive-receive.patch)。
只修改暂存核心的模块引用，验证最终守护进程的依赖并随附 [MIT 许可](../upstream/licenses/WireGuard-LICENSE)。
回退时配套撤回观测补丁，保留旧接口。不会改变模块缓存、接收端用户态节点、Lite 或 Embedded。

两套 Full 在 0006 之后应用 [0007](../upstream/tailscale/0007-observed-relays.patch)。
按 [ADR-0081](adr/0081-observed-relays.md) 的 T11、T26、T37、T40，DERP 发送端按成功写入的连接代次识别具体服务器。
首次切换与触发切换的异步写入配对。后续换区、重连或延迟完成不能改写另一条路径。
设备中继仅在已选分配能核实中继公钥时由本机投影解析为可见短名。核心不输出该公钥、不更改选路。
[0013 私有选路](../upstream/tailscale/0013-full-private-path.patch) 依赖 0007。按 [ADR-0089](adr/0089-full-private-path.md) 对应 D04、T26、T40、T45、T46、T67，Linux、Windows 及独立 Android 的 Full 核心在通用补丁后加上可选的按对端传输控制。Android 后续仍单独应用 0008 至 0012。未启用时保持普通选路。MetaCubeX、SDK 和遥测适配器均没有控制入口。
选路走单独的本机读写接口，同网 PeerAPI 只提供已经授权的当次公开会话信息。仅在带指定实验标签的 Go 测试二进制内允许测试用包监听器，详见[验收方法](TESTING.md#full-私有路径切换)。
[0014 本机网络摘要](../upstream/tailscale/0014-cached-network.patch) 按 [ADR-0096](adr/0096-cached-network-check.md) 对应 T8、T26、T40、T74，紧跟 0013 并先于 Android 专用补丁。仅 Linux 和 Windows Full 的本机概览请求 `X-Observer-Network: cached-1`。检查时间和三态结果取自已完成的报告。读取不触发新检查，采集器不订阅，旧版仍按原帧工作。

[0015 自动判断进度](../upstream/tailscale/0015-path-progress.patch) 按 [ADR-0103](adr/0103-path-decision-evidence.md) 对应 D04、T26、T40、T45、T67，紧跟 0014 并先于 Android 专用补丁。本机 Full 只读 `GET` 在明确请求 `X-Observer-Decision: 1` 时附上同一轮计数，兼容既有 0013 和 0014。旧读端与写入回执保持原字段。

[0016 安全依赖](../upstream/tailscale/0016-security-deps.patch) 与 [0017 直连回切](../upstream/tailscale/0017-path-failback.patch) 在 0015 后依次应用，再接 Android 专用补丁。按 [ADR-0106](adr/0106-security-builder-pins.md) 和 [ADR-0112](adr/0112-path-failback.md) 核对 T23、T26、T45、T55、T67。新 Full 构建将依赖版本、编译器和两份补丁作为一组验证。Windows 历史签发记录仍使用原有链条。仅含 0016 的中间构建不能用于升级或恢复。

回退到旧一代时使用完整、已验签的旧包。研发回退网络摘要时先核对后续补丁的依赖关系，按逆序移除相关变更，再移除 0014 的本机读取与补丁，保留已签的历史记录。回退路径控制时再从客户端和构建清单移除 0013。再回退名称扩展时方可移除 0007，保留 0006 和配套传输补丁，重新构建并验签。

按 [ADR-0048](adr/0048-windows-preserve-identity.md)，仅显式构建同机候选时追加
[0004](../upstream/tailscale/0004-windows-preserve-identity.patch) 和 `observer_preserve` 标签。
它核对原服务与工作进程、受限文件、交接记录和原启动配置。只调用匹配的已有存储提供程序，
不导入旧用户配置、不转换 TPM 格式，不在失败后创建空状态。文件更新只替换仍存在的目标。
1.104.7 和 1.106.4 作为 Windows [独立读写对照](TESTING.md#同机保留身份的隔离验证)。
不向 MetaCubeX、Mihomo 或 FlClash 补丁链传播。更新上游时须同步核对真实 revision、模块摘要、
构建版本、协议允许列表及测试。重放和退回步骤见 [Phase 3A](PHASE3A-FULL.md)。
开发包附上游许可、专利声明、Go 许可和组件清单，正式发行前须另行完成第三方分发审核。

[原版迁移工具](adr/0022-linux-full-migration.md)在 T22、T30、T42 的兼容性检查中使用同一上游的
`cmd/tailscaled/tailscaled.service` 文件摘要和默认参数。构建时从已校验的源码生成摘要并写入 `BUILD.txt`。
更新版本时须一起复查服务模板、稳定版本范围、状态封装、启动参数、LocalAPI 字段和回退用例。
不要只更新版本号或放宽不兼容检查。

### 1.2 Embedded 补丁顺序（G02、G03、T31–T45、T73、T81）

在两个固定模块的独立临时副本上，从根目录执行 `go run -mod=readonly ./scripts/build-embedded`。
[构建器](../scripts/build-embedded/main.go)核对模块名、版本和内容摘要，并逐个预检后应用。

1. MetaCubeX Tailscale 先应用原 0001，再应用 [0002](../upstream/metacubex-tailscale/0002-embedded-journal.patch)，追加有界选路记录、对端世代和可读计数。
   [T81 隔离实验](PHASE3B-EMBEDDED.md#隔离环境复核入站和重载)的 `inbound.test` 另用
   [仅测试的 0003](../upstream/metacubex-tailscale/lab/0003-tcp-counter-bindings.patch)
   校正 TCP 统计读取并运行独立性自检。常规补丁链、参考程序、移动端与交付物均不使用此补丁。
2. Mihomo 先应用 0001 生命周期和 0002 入站，再应用 [0003](../upstream/mihomo/0003-embedded-private-writer.patch)，接入被动私网写入端和 [Observer 适配包](../integrations/embedded/writer.go)。
   [0004](../upstream/mihomo/0004-inbound-lifecycle.patch) 在全部规则监听成功后才转发，按双向活动判断空闲。启动失败或取消会收回监听。
   [0005](../upstream/mihomo/0005-inbound-profile-handoff.patch) 在完整配置应用时交接符合
   [ADR-0035](adr/0035-inbound-profile-handoff.md) 条件的显式入站。只在适配器、配置解析及执行器中管理所有权。
   两个固定核心重放同一补丁，单独构造、动态提供者和冷启动的验证范围另列。
   [0006](../upstream/mihomo/0006-synchronize-log-level.patch) 按 D04、T40、T45、T81 修复配置重载
   与后台日志读取之间的竞态。两条构建路径都检查日志级别和过滤行为。Sing 传入的完整消息
   按文本输出，保留其中的百分号。现有订阅分发和配置字段保持不变。
   [0007](../upstream/mihomo/0007-embedded-enrollment-and-probes.patch) 接入独立凭据、当前出站的
   Disco Ping 及宿主保护接口。见 [Embedded 说明](PHASE3B-EMBEDDED.md)。
   [0008](../upstream/mihomo/0008-embedded-sample-clock.patch) 为同进程选路记录保留计算年龄时的
   时钟读数，供合并主动探测使用。该值不进入上报协议，见 [ADR-0040](adr/0040-embedded-sample-clock.md)。
   [0009](../upstream/mihomo/0009-ephemeral-profile-handoff.patch) 将同一临时出站的归属交给新配置。
   即使没有入站，旧配置释放时也不能注销已交接的临时节点，见 [ADR-0043](adr/0043-ephemeral-outbound-reload.md)。
   仅在临时模块增加两条本地替换。Go 模块和校验和增量随 0003 固定。禁止将官方核心混入该分支。
3. FlClash 以 [0001](../upstream/flclash/0001-embedded-core-dependencies.patch) 单独维护外层核心的依赖锁。
   [0002](../upstream/flclash/0002-protected-observer-network.patch) 从当前 Go 宿主取得底层 DNS 与
   连接保护回执，供显式授权的 Embedded 备用投递使用。
   `go run -mod=readonly ./scripts/build-embedded -flclash` 核验固定提交的
   `github.com/chen08209/FlClash/core@v0.0.0-20261126075533-deba70d80d2a` 和
   `github.com/chen08209/Clash.Meta@v1.11.9-0.20261121052809-fea29264f541`。
   保留其原始子模块并重放步骤 2，依赖在临时主模块内绑定。未改 Flutter UI。
   适配包交叉编译与真机、AAR、APK 证据分开，详见[验证说明](PHASE3B-EMBEDDED.md)。

### 1.3 Windows Full（G04、T18、T28、T55、T56）

[开发构建](../desktop/README.md)按 [ADR-0049](adr/0049-windows-full-1066-setup.md) 固定
`tailscale.com@v1.106.6`，模块摘要为 `h1:B74p2QKw74hoeP8ZMTW33+xxdfD81ZA6IQrC5pWStM4=`。
Windows 应用 0001 至 0003，同机候选再应用 0004。所有 Windows Full 构建再应用
[0005](../upstream/tailscale/0005-windows-full-revision.patch)，将本机快照标记为该版本的真实提交。
Windows 采集器使用独立的临时模块清单，原共享模块仍为 1.106.4。优先升级接收端以兼容旧队列。
补丁 0002 名称保留历史上的 Linux 标识，
同一个 `observer_full` 只读接口用于两个系统。桌面单独维护 Go 及 npm 锁文件，不修改上游 GUI。
[本机路径统计](adr/0028-desktop-observed-paths.md)和[独立监控开关](adr/0029-windows-desktop-monitor.md)
沿用现有状态接口和私网采集程序，没有增加核心补丁或控制平面权限。
[Wintun 原始压缩包](https://www.wintun.net/builds/wintun-0.14.1.zip)的 SHA-256 为
`07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`。
Windows x64 离线测试安装器和[单独构建的迁移候选](../deploy/full/WINDOWS-MIGRATION.md)使用其中的 amd64 DLL 与许可。开发目录、交叉编译和
CI 不从本机已安装的 VPN 提取驱动。更新时须同步审查[驱动检查](../internal/windowsfull/trust_windows.go)、
[打包规则](../scripts/internal/winmsi/package_windows.go)和 [G04 证据](../test/phase0/g04-windows-full/REPORT.md)。

## 2. 开源许可证与分发义务核对（`T55`, `T56`）

- **主项目与 SDK**　原创代码和文档统一采用 [MIT 许可证](../LICENSE)，见 [ADR-0073](adr/0073-project-license.md)。复制或分发软件的全部或实质性部分时保留版权和许可声明。单独分发 `pkg/sdk` 时也应附上根目录的许可正文。项目署名和第三方材料索引见 [NOTICE](../NOTICE)。
- **Tailscale 与 MetaCubeX Tailscale**　保留原始版权、[BSD-3-Clause 许可](../upstream/licenses/Tailscale-LICENSE)、[专利声明](../upstream/licenses/Tailscale-PATENTS)及适用的第三方声明。不得暗示为 Tailscale 官方发行。
- **Mihomo 与 FlClash**　按固定版本的 [GPLv3 原文](../upstream/licenses/GPL-3.0.txt)核对衍生制品。分发 `mihomo-observer` 或 `FlClash-Observer-arm64.apk` 时，按项目发布要求同时提供完整对应源码、补丁、构建脚本及许可声明。
- **Windows Wintun（`wintun.dll`）**：核对 Wintun 分发许可条款；Windows 应用层可执行文件允许未签名发布，但必须同步交付可独立验证的签名发布清单、可信公钥与 SHA-256 校验和。

---

## 3. 安全更新跟踪与补丁重放流程（`T27`, `T41`）

1. **跟踪与评估**：定期比对上述 4 条上游安全公告（对应 `SECURITY.md` 的 24 小时评估 / 7 天修复目标）；
2. **重放与回归**：在独立分支重放最小观测补丁，执行对应上游兼容矩阵测试（`G01–G03`、`AT01`、`AT08`、`AT09`、`AT28`）；
3. **版本升级安全**：发布新版本必须保留可恢复的旧状态或明确的不兼容提示，禁止静默降级状态目录。

---

## 4. 仓库边界与分仓演进策略

本项目采用**「1 个自研主仓库 + 按需拆分的第三方上游 Fork 仓库」**策略，避免把纯自研 Go 组件强行拆分导致跨仓协议协调成本失控，同时确保 GPL-3.0 上游合规与异构构建隔离：

| 仓库归属 | 包含内容 | 分仓原则与阶段 |
|---|---|---|
| **主仓库（`Tailnet-Observer`）** | 全部 6 个自研 Go 组件（`server`、`agent-lite`、`agent-full`、`derp-manager`、`derp-runner`、`cli`）、`pkg/protocol`、`pkg/sdk`、`web/`（Vue 3）、`desktop/`（Windows Wails） | **始终保留在主仓库，不拆仓**（共享强协同协议与 [test/arch/boundary_test.go](../test/arch/boundary_test.go) 编译期边界守卫，运行期各自独立部署） |
| **建议独立 Fork 仓库（2 个）** | 1. **`mihomo-observer`**（基于 `MetaCubeX/mihomo`，GPL-3.0）<br>2. **`FlClash-Observer`**（基于 `chen08209/FlClash`，GPL-3.0，Flutter/Android NDK/Gradle） | Phase 0–2 暂在 `upstream/` 维护原型补丁；**进入 Phase 3B 公开发布前拆为独立公开 Fork 仓库**（自然满足 GPL 源码公开义务与上游 rebase 节奏），主仓锁定其固定 commit 并在总 Release 汇总下载入口 |
| **条件性 Fork（2 个）** | 3. **`tailscale`**（基于官方 `tailscale/tailscale`，BSD-3-Clause）<br>4. **`metacubex-tailscale`**（基于 MetaCubeX 分支，BSD-3-Clause） | **默认以轻量 `.patch` 补丁轨形式保留在主仓 `upstream/`**；仅当后续需要长期高频同步上游并携带大量补丁时，再拆出独立 Fork 仓库 |

