# ROADMAP.md — 开发阶段与 Phase 0 执行计划

> [25h 开发验证](../test/phase3/DEVELOPMENT-25H.md)覆盖 Windows 后台采集、可信更新、Linux 升级、Android 发现、中继偏好、私网告警和上报记录。开发次序不代表已发行版本。

> [Phase 4 交付核对与后续验收](PHASE4-EXIT-REVIEW.md)区分两站点现场记录、本地修复和仍需实测的项目，并列出 Phase 5、Phase 6 的证据要求。

> Phase 6 的[开发版兼容矩阵](zh-CN/COMPATIBILITY.md)和[升级说明](zh-CN/UPGRADE.md)列出各平台的限制与恢复顺序。实际发行须另验签名制品、实机证据和交付清单。
> Phase 5 的[私网关联诊断](adr/0093-private-diagnostic-evidence.md)覆盖同源多对端转中继、停报后入站数据及选定前后窗口的质量变化。仅验证已有证据能够支持的规则，未完成全部故障现场验收或长期运行验证。
> R03、R04 在 Windows Full 开发版的[本机视图](adr/0098-local-underlay-evidence.md)提供基于时间和计数的线索。R11 在[私有中继双端记录](adr/0097-paired-site-timeouts.md)中比较同一站点的同类超时。均只有隔离回放证据。
> [本机底层网络](PRIVATE-RUNTIME.md#本机底层网络)读取核心已有的 UDP、IPv4、IPv6 与映射发现证据，补充 T8 的非主动路径。仍需独立实验网验证。
> [单次体检](PRIVATE-RUNTIME.md#本机单次体检)在 Windows Full 与 Linux Full 开发版中补充了 R13、R14 的部分本机证据。未验收真实分片故障、受控 DNS 拦截或跨平台网络，不能据此关闭 AT07。
> [Phase 3 交付核对](PHASE3-EXIT-REVIEW.md)按 3A、3B、3C 区分已验证内容、缺失实现和实机步骤。
> [Windows Server 兼容范围](adr/0046-windows-server-full.md)涵盖 2022 和 2025 x64 桌面体验版的独立服务器及成员服务器。[Server 验证记录](../test/phase3c/SERVER-2026-12-20.md)区分平台检查和实机验收。两个版本与 Windows 10/11 分别验收。

> Phase 3 已按 [Linux Full](PHASE3A-FULL.md)、[Mihomo / FlClash](PHASE3B-EMBEDDED.md)、[Windows Full](../desktop/README.md) 分别开发和验证，三项均保留实机门槛。Phase 2 仍保留一项独立实网验收。[本地验证](PHASE2-LOCAL.md)覆盖 Lite 被动快照、SQLite 入库、节点查询与本机 WhoIs 身份比对。方案 A 已通过 [Windows 同机双节点](../test/phase0/SCHEME-A-2026-12-12.md)及 [Windows Lite 到 Linux 跨主机](../test/phase0/SCHEME-A-CROSS-HOST-2026-12-12.md)实测。[私网面板](../web/README.md)覆盖最新快照概览、节点列表、详情、[24 小时单向历史](adr/0013-lite-link-history.md)和 [T15 单采集端方向矩阵与拓扑](adr/0015-lite-link-views.md)。
> [多采集器接入](PRIVATE-RUNTIME.md#多采集器接入)支持不同节点各自授权、切换视角和正反向独立展示。[诊断与自检](adr/0017-lite-diagnostics.md)支持密钥过期、反复退化及已配对通路自检。[监控库 v3](adr/0018-history-rollups.md)支持 7 天和自选时段、分钟与小时汇总。开发分支私网可接收 Lite、单独批准的 Linux / Windows Full 及 Embedded，部署前须更新服务端。跨模式仲裁和计数器增量目前用[合成观测](../test/phase3a/LOCAL-2026-12-14.md)验证。[私网 v3 升级](../test/phase2/PRIVATE-UPGRADE-2026-12-14.md)和[Tunnel 隔离开关、只读 Web 与备用 HTTPS 实测](../test/phase2/TUNNEL-2026-12-14.md)已通过。公网仅用合成数据，私网故障信号由测试程序注入。按第 14 节，关闭官方 HTTPS Certificates 和 MagicDNS 的方案 A 专门环境仍待取证。外部设备与域名补测清单见 [退出评审](PHASE0-EXIT-REVIEW.md) 第 6 节。
> [常驻试用包](PRIVATE-RUNTIME.md)支持 Windows Lite 周期采集和离线补传。[Linux 服务](SYSTEMD.md)首装、手动配对与服务重启已通过[实机验证](../test/phase2/PRIVATE-RUNTIME-2026-12-13.md)。自动配对实网、两端整机重启和断网恢复仍待验证。[方案 C 测试工具](SCHEME-C-FIELD-TEST.md)已通过[公共 CA 双栈实测](../test/phase2/SCHEME-C-2026-12-14.md)。DNS-01 签发与续期仍待验证。
> [私网面板验证记录](../test/phase2/PRIVATE-WEB-2026-12-14.md)覆盖方案 A 服务升级、既有采集器连续上报、首次建号和登录后的概览、清单、节点详情及自动刷新。
> [历史验证记录](../test/phase2/LINK-HISTORY-2026-12-14.md)覆盖方案 A 实网监控库升级、回执比对、监控和业务方向短窗口读回，以及两次直连地址族切换。24 小时分布、迟到重算及经中继恢复直连的耗时使用合成数据验证。
> [节点状态验证记录](../test/phase2/NODE-PRESENCE-2026-12-14.md)覆盖 Tailscale 机器名、在线与离线状态、密钥过期标记和旧版兼容。
> [链路视图验证记录](../test/phase2/LINK-VIEWS-2026-12-14.md)覆盖 T15 一对多可见方向、监控隔离及实网只读汇总与清单对照。该次测试只有一个来源，反向未观测。
> [多采集器验证记录](../test/phase2/MULTI-COLLECTORS-2026-12-14.md)覆盖方案 A 下 Windows 和 Linux 两端的独立授权、双向实测、分来源历史与撤销。50 个来源的视角切换和实例轮换使用本地合成数据验证。
> 权威依据：[PRD.md](../PRD.md)（第 13.1、14 节）

---

## 1. 阶段总览

| 阶段 | 核心交付 | 退出条件 |
|---|---|---|
| **Phase 0 技术验证** | 高风险原型与 ADR 冻结 | `G01–G08` 均有可复现证据或明确解决计划（已 `CONDITIONAL_EXIT`） |
| **Phase 1 SDK 与协议** | `pkg/protocol`、`pkg/sdk`、幂等/时钟/仲裁/凭据隔离 | 统一 SDK 单元、`-race`、覆盖率与 AST 边界全部通过（**已完成，`ADR-0003`**） |
| **Phase 2 Server + Lite** | `observer-server`、`observer-agent-lite`、Web/CLI、方案 A/C | [退出核对](PHASE2-EXIT-REVIEW.md)还需方案 A 在关闭官方 HTTPS 和 MagicDNS 的网络实测。Server-only、方案 C 和独立授权的 Tunnel 已通过本轮检查 |
| **Phase 3A Full Linux/Docker** | `upstream/tailscale` 补丁、`observer-agent-full`、迁移工具 | [本地验证](PHASE3A-FULL.md)覆盖开发包与合成私网上报。[Docker 实测](../test/phase3a/DOCKER-2026-12-14.md)已验证私网上报、双链路历史、IPv4 直连和 DERP 计数，部分探测超时。[迁移工具](../deploy/full/MIGRATION.md)支持独立目录重登和限时回退。[断网回放及传输对照](../test/phase3a/RECOVERY-2026-12-15.md)和[迁移故障演练](../test/phase3a/MIGRATION-2026-12-15.md)已完成。[Ubuntu 实网](../test/phase3a/LIVE-2026-12-16.md)已测重新登录、确认后重启、主动撤回和两次故障自动回退。IPv6 直连、Peer Relay、原生产业务对照与完整性能预算仍待实测 |
| **Phase 3B Mihomo / FlClash** | `upstream/mihomo` & `upstream/flclash`、订阅直配、Tailscale 入站转发（`T81`）、签名 APK | [定向验证](../test/phase3b/LOCAL-2026-12-15.md)覆盖分支补丁、私网写入、三平台 Mihomo 及 Android ARM64 核心。[隔离入站测试](../test/phase3b/INBOUND-2026-12-15.md)在单端重载后首次拨号有超时。[移动端开发包](../test/phase3b/ANDROID-2026-12-15.md)已验证 ARM64 库、独立开发签名、启动、Windows 核心及已 root 手机上的双端口收发。[常规 APK 方案 A 实网复测](../test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md#0009-常规-apk-方案-a-实网复测)已验证直配、补传、去重和撤销。按 [ADR-0042](adr/0042-android-device-eligibility.md) 沿用该机补测方案 C、目标隔离、生命周期、同机原版对照和 `AT35` |
| **Phase 3C Windows Full** | `desktop/`（Wails GUI + 服务 + `wintun.dll` 安装器） | [离线验证](../test/phase3c/LOCAL-2026-12-15.md)覆盖核心构建、桌面本机操作、路径统计、监控开关、托盘消息、[版本和启动状态](../test/phase3c/LOCAL-2026-12-15.md#版本和启动状态复核)、驱动文件、MSI 回读与[签名发行目录和解包文件的核对](../test/phase3c/LOCAL-2026-12-15.md#签名发行目录与程序文件的核对)。已补充[原版只读预检和模拟服务中断恢复](../test/phase3c/LOCAL-2026-12-15.md#原版迁移预检与中断实验)。[Server 2025 独立服务器](../test/phase3c/SERVER-2026-12-20.md#真实切换与显式回退)已验证私有签名、重新登录、RDP 端口连通和显式回退。[同机保留身份实测](../test/phase3c/PRESERVE-SERVER-2026-12-20.md)中节点 ID 和双栈地址保持一致，回退后首次 RDP 端口检查超时，后续五轮通过。各系统仍须分别完成安装、交互登录、业务恢复、重启、无人值守和卸载验收（`AT11`、`AT12`） |
| **Phase 4 DERP** | [内网转发、用量与双端对比预览](zh-CN/PRIVATE-DERP.md)。Windows 与 Linux 专项测量已做隔离测试，仍需实机验证。后续验收覆盖`observer-derp-manager`、`observer-derp-runner`、`T80` 回退 | `AT15–AT22`（`AT19` 留作 P1）、`AT31`、`AT32` 通过 |
| **Phase 5 深化诊断与长期运行** | `R01–R15` 关联、长期稳定性、[SQLite 回收、写满与并发快照短测](../test/phase5/RECEIVER-STORAGE.md)、收益评估 | P0 全量诊断与长期运行达标 |
| **Phase 6 正式公开发布** | 兼容矩阵、全平台回归、SBOM/许可/签名清单、发布制品 | 全部 P0 `AT01–AT35` 通过并留档 |

---

## 2. Phase 0 优先执行顺序（先攻克最高技术风险）

1. **Step P0-1（`G01` + `G02`）：核心观测钩子与 Mihomo 生命周期/入站原型**
   - 固定官方 `tailscale` 与 `mihomo` / `metacubex-tailscale` 测试 commit；
   - 验证从 Magicsock/DERP/Peer Relay 获取实际选路与逐对端逐路径字节计数的最小非阻塞钩子，确认不修改路由决策且不与 Mihomo 重载/懒启动冲突，同时验证复用同一 `tsnet` 实例的字面回环 Tailscale TCP 入站转发（`T81`）。
2. **Step P0-2（`G03`）：Android 真机 FlClash 订阅直配、入站转发与上报原型**
   - 验证在完全不修改 Flutter UI 的前提下，现有订阅 YAML 中的 `proxies[].observer` 与 `proxies[].inbounds` 字段可无损透传进入 Go 内核；
   - 验证复用出站 `tsnet` 拨号、`server_tailnet_ip` 绕过 FakeIP/DNS Rebinding、方案 A/C 通信、独立公网备用防回环、入站回环拨号防 TUN 递归回环以及更换目标后的凭据/队列隔离。
3. **Step P0-3（`G05` + `G06`）：官方控制平面 HuJSON/ETag 与 DERP Runner 原型**
   - 验证 Tailscale OAuth Client 最小 scope 与 `ETag`/`If-Match` + 412 冲突处理、HuJSON 注释保留；
   - 验证同 revision `tailscaled` + `derper --verify-clients`、自定义端口 `-certmode=manual` + DNS-01 外部签发，以及 `T80` 限时确认超时自动回退状态机。
4. **Step P0-4（`G04` + `G07` + `G08`）：Windows 完整客户端、隔离与性能基线冻结**
   - 验证 Windows x64 服务安装 + 官方签名 `wintun.dll` + 签名发布清单流程；
   - 完成 `observer-origin` 隔离、`T77` 时钟双向估计、`G08` 性能基线压测并产出一系列 ADR 冻结正式工程参数。
