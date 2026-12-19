# Phase 0 退出评审

> 日期：2026-12-11　状态：评审通过（有条件）　依据：[`PRD.md`](../PRD.md) v1.4 第 13.1 / 14 节、[`docs/ROADMAP.md`](ROADMAP.md) 第 1 节、[`test/phase0/`](../test/phase0/README.md)

本文件回答三个问题：八个技术准入项各自走到了哪一步；剩余阻塞究竟卡在什么东西上；Phase 1 可否开始。

---

## 1. 判定标准

`ROADMAP` 给 Phase 0 的退出条件是：

> `G01–G08` 均有可复现证据**或**明确解决计划

`test/phase0/TEMPLATE.md` 另有一条更严的口径：单个 gate 宣布退出时，`REPORT.md` 的结论必须落在 `PASS` / `CONDITIONAL_PASS` / `BLOCKED` 三者之一。

两个口径的差别必须显式承认：按「证据或计划」，Phase 0 可以收口；按「结论枚举」，当前**没有任何一个 gate** 完成退出。本评审同时给出两种结论，不做合并粉饰。

---

## 2. 八个 gate 的状态

2026-12-14 依据[方案 C 双栈实测](../test/phase2/SCHEME-C-2026-12-14.md)、[本机复验记录](../test/phase0/LOCAL-2026-12-12.md)、[方案 A 同机复验](../test/phase0/SCHEME-A-2026-12-12.md)、[方案 A 跨主机实测](../test/phase0/SCHEME-A-CROSS-HOST-2026-12-12.md)及[方案 C 双栈预检](../test/phase0/SCHEME-C-LOCAL-2026-12-13.md)更新。新增证据未满足任一 gate 的全部验收条件。

| Gate | 结论 | 离线可复现证据 | 真实环境证据 | 阻塞资源 |
|---|---|---|---|---|
| `G01` | `IN_PROGRESS` | 双上游补丁、单测、`0 allocs/op` 基准、历史全包回归、Windows 定向复验 | 真实 Tailnet 跨节点归因，`tcpdump` 在 Direct IPv4 上字节零误差（`AT02`） | Peer Relay 拓扑、WAN 劣化构造 |
| `G02` | `IN_PROGRESS` | 解析/脱敏/惰性/重载去重、`0002` 入站 20 项拒绝矩阵 | 真实控制平面入网（2.1 s）、三对端连通、`observer` 负向对照、**真实 Tailnet 反向入站（`AT35` 非 Android 侧，HTTP 200）** | `Observer Server` 上报端到端（依赖 Phase 1）；Android 真机侧（`AT09`/`AT10`/`AT33`/`AT35`） |
| `G03` | `IN_PROGRESS` | 源码链路核查、`0001`+`0002` 应用、历史 `gomobile bind` 产出 45 MB `core.aar` | Android 10 ARM64 已 root 真机完成开发包启动、双端口收发及[常规 APK 方案 A 直配复测](../test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md#0009-常规-apk-方案-a-实网复测) | 发布签名、常规 APK 同机原版对照及 `AT09`/`AT10`/`AT33`/`AT35` 剩余场景 |
| `G04` | `IN_PROGRESS` | 交叉编译、Wintun 锁定与验签、SHA-256 清单脚本、服务宿主竞态测试 | Windows x64 自检未就绪，独立核对已安装客户端的 DLL | Full 后端、GUI、安装器与完整 `AT11` 验收 |
| `G05` | `IN_PROGRESS` | HuJSON/ETag/412/OAuth 原型全绿（含 HTTP/1.1 锁定与空体拦截），方案 C 域名绑定、证书预检与双栈 HTTPS 往返 | 官方 API 最小三 scope、ETag 条件写入、412 冲突中止、HuJSON 注释保留与回滚，另有 Windows Lite 方案 A 同机及跨主机到 Linux 的注册、上报与读回、方案 C 双栈公共 CA 直拨 | 关闭官方 HTTPS Certificates 与 MagicDNS 的专门环境及 DNS-01 续期 |
| `G06` | `IN_PROGRESS` | 状态机、崩溃恢复、9 动作白名单、`T80` 回退、同号 TCP/UDP 端口对齐 | 真实 Debian 13 公网主机：`derper` TCP/UDP `28454` + Let's Encrypt 异地 TLS 握手与 STUN 可达（实测后已停机） | Runner 自身 `--verify-clients`、ACME DNS-01 签发/热加载、九动作编排与 `T80` 回退（Phase 4 实现） |
| `G07` | `IN_PROGRESS` | 信任边界、Origin 隔离、时钟估计、队列、私有入口原型，方案 C 拒绝降级及重开后重新验证证书 | IPv4 与 IPv6 本机 WhoIs 和 Windows 路由复核，方案 A 同机及跨主机 IPv4 入站身份校验、权限隔离、重放与服务重连、方案 C 双栈 HTTPS 重开验证及[隔离网络四组和双域名 HTTPS 实测](../test/phase2/TUNNEL-2026-12-14.md) | 待核对专网直连、真实断网和移动端防回环 |
| `G08` | `IN_PROGRESS` | SQLite WAL/`VACUUM INTO` 基线 | 无 | 三模式实机资源对照（依赖 G01–G03 集成） |

---

## 3. 剩余阻塞按「缺什么」归类

### 3.1 已充分完成，无外部依赖

- `G01` 的观测补丁与路径归因、`G02` 的出站实网入网、`0002` 入站离线护栏与**真实 Tailnet 反向入站（`AT35` 非 Android 侧）**、`G03` 的 Android 内核交付、`G04` 的 Windows 构建与 SHA-256 校验脚本、`G05` 的真实控制平面 OAuth/ETag/`412`/HuJSON 条件写入与回滚实测、`G06` 的真实公网 Debian 13 `derper` 端口/TLS/STUN 可达性实测（临时验证进程已停机）；`G07`、`G08` 的全部离线原型。

### 3.2 已解除：OAuth Client 与真实控制平面 API（`G05` §3.3 已实测通过）

真实 `api.tailscale.com` 实测已确认，仅授予 `policy_file`、`devices:core:read`、`devices:posture_attributes` 三项最小 scope 即可获取 `ETag`、`If-Match` 写入、触发 `412` 冲突中止、保留 HuJSON 首行注释与自定义 `derpMap`/`tagOwners` 并逐字节回滚。`G05` 不再缺控制平面凭据。方案 A 已有同机与跨主机实网证据，剩余条件见第 2 节。

### 3.3 Android 常规 APK 已通过方案 A 直配短测（`G03` 与 `AT35`）

2026-12-17 更新。按 [ADR-0042](adr/0042-android-device-eligibility.md)，现有已 root 真机满足设备条件。
[常规核心开发包](../test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md)已在原配置入口完成订阅导入、
更换和移除指定入站端口。模拟控制环境无上报。官方网络直配首轮接收端授权超时，
第二轮两台节点获批，启动检查中断。补测时确认同签名更新保留了原身份，注册成功。
首次上传在写入前遇到预设的 503，手机随后从节点视图中消失，未补传，入库 0 批。
[临时出站重载修复](adr/0043-ephemeral-outbound-reload.md)通过隔离对照后，在同一真机
[复测方案 A](../test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md#0009-常规-apk-方案-a-实网复测)。
辅助包首次登录后，同签名更新的常规开发包以普通 UID 通过原订阅启用独立令牌。
两次 503 后共提交 3 批，未重复入库，撤销后 401 且 34 秒无新增写入请求。

常规 APK 待补测真实断网、网络切换及息屏/Doze（`AT09`），错误节点、换目标后的凭据和队列隔离
（`AT10`），方案 C、可选引导和重启恢复（`AT33`），以及 `proxies[].inbounds` 反向访问手机回环
服务并绕过 TUN（`AT35`）。还须验证 FakeIP/DNS Rebinding 下的显式 IPv4/IPv6 拨号和严格证书校验。

### 3.4 Windows x64 宿主可用，缺完整客户端（阻塞 `G04` 与 `AT11`）

已在 Windows x64 运行只读自检。还需补齐客户端并验证安装器与服务注册、GUI 与 Shell 集成、系统级 TUN/VPN 与 RDP 双向连通、`wintun.dll` 运行时加载、未签名应用的 SmartScreen 指引、能力表一致性及卸载。

### 3.5 已解除 `G06` 节点宿主，仍缺 `G07` 专网直连与 Phase 4 Runner 能力

- `G06`：已在一台可公网入站可达的 Debian 13 主机上验证 `derper` TCP/UDP `28454` + Let's Encrypt 证书外部可达（测试后已停机）。剩余待办不再是“有无节点主机”，而是 Phase 4 Runner 实现自身：同 revision `tailscaled` + `--verify-clients` 成员校验、Runner 自管 DNS-01 签发/热加载、九动作编排与 `T80` 超时回退（`AT16`–`AT18`、`AT31`、`AT32`）。
- `G07`：[Tunnel 双域名实测](../test/phase2/TUNNEL-2026-12-14.md)已验证只读 Web、独立备用凭据、HTTPS ACK 与重放去重。继续跟踪连接器专网直连、真实断网与 Android 防回环（`AT13`、`AT23`、`AT24`）。

### 3.6 APK 组装与签名（`G03`）

原评审环境缺少 Flutter SDK。后续已完成 [ARM64 开发 APK 组装和独立开发签名检查](../test/phase3b/ANDROID-2026-12-16.md)。发布签名仍需单独核验。

### 3.7 缺拓扑条件（阻塞 `G01` 的 Peer Relay）

需要对称 NAT 环境与具备中继条件的候选节点，用于验证 Peer Relay 路径的字节归因。当前真实联调只覆盖 Direct 与 DERP。

---

## 4. 退出判定

- **按 `ROADMAP` 的「证据或计划」口径**：`G01`–`G08` 现已全部具备可复现证据或明确计划，**满足退出条件**。
- **按 `TEMPLATE` 的结论枚举口径**：八个 gate 全部为 `IN_PROGRESS`，**无一完成退出**。

本评审的结论是：**Phase 0 以 `CONDITIONAL_EXIT` 结束**，理由与代价同时记录：

1. 技术上不存在「还没试过」的未知项——每一项阻塞都已定位到具体的外部资源、Phase 1–4 工程实现或拓扑条件，见第 3 节。
2. 但不存在任何一个 gate 可以标记为 `PASS` 或 `CONDITIONAL_PASS`。把 Phase 0 表述为「已完成」会违反 [`AGENTS.md`](../AGENTS.md) 第 1.4 条（禁止把规划目标写成已实现功能）。
3. 因此 Phase 1 可以开始，但 `G01`–`G08` 的追踪状态保持不变，任何 gate 都不得因 Phase 1 启动而升级为 `PASS`。

---

## 5. Phase 1 及后续实现的前置约束

Phase 1（`pkg/protocol` + `pkg/sdk`）不依赖第 3 节列出的任何外部资源，可在资源到位前持续推进。设计 Phase 1 及后续 `internal/manager` / `internal/runner` 时必须吸收 Phase 0 已验证出的五条硬约束：

1. **`tsnet` 出站拨号必须显式注入 `SystemDial`**。不注入时 `netns` dialer 会绑定具体网卡并绕过 TUN 策略路由，在 FakeIP 环境下表现为停留在 `NeedsLogin` 直至超时且不产生任何控制平面错误（见 [`G01` 报告 3.4](../test/phase0/g01-core-hooks/REPORT.md)）。
2. **`pkg/sdk` 必须具备正式的 `MagicSock` / Conn 注入点**。`(*tsnet.Server).Sys()` 虽是公开方法，但上游标注为不稳定内部 API；验证工具可以用，产品代码不得耦合该路径。
3. **协议层需同时承载 `observer` 与 `inbounds` 两类配置语义**，且二者必须解耦：`observer.enabled: false` 不得中断入站转发，未配置 `inbounds` 不得影响采集（见 [`ADR-0002`](adr/0002-tailscale-inbound-forwarding.md) 第 3.5 条）。
4. **`api.tailscale.com` `POST /api/v2/tailnet/-/acl` 必须强制 HTTP/1.1 并防空体回读**（见 [`G05` 报告 3.3](../test/phase0/g05-controlplane/REPORT.md)）：HTTP/2 下该接口会挂起超时但可能已落盘，必须固定 `--http1.1` / `ForceAttemptHTTP2=false` 并在超时后回读；且服务端对空/`{}` body 返回 `HTTP 200` 并直接覆盖为默认 ACL 模板，发送前须校验非空 HuJSON 对象、写后须回读比对关键字段（不能仅凭 `200` 判成功）。
5. **DERP 公网部署必须前置外部可达/STUN/公共 CA 三项探测，且生产严禁省略 `-verify-clients`**（见 [`G06` 报告 3.3](../test/phase0/g06-derp-runner/REPORT.md)）：仅出站 NAT 机器会无报错静默不可达；仅放 TCP 会使 STUN 全败；Cloudflare Origin 证书不被灰云直连 `tailscaled` 信任，必须使用公共 CA；TCP DERP 与 UDP STUN 可共享同一自定义端口号并配合 `-http-port=-1 -stun`，但任何持久节点必须挂载 `-verify-clients`。

同时，Phase 0 暴露的重复实现必须在 Phase 1 收敛，否则会被复制进 `internal/server` / `internal/manager` / `internal/runner`：三套脱敏（`g05` 两处 `RedactedSummary`、`g06` `RenderSanitizedSummary`、`g07` `RedactSecrets`）、两套假时钟、两处 FakeIP 校验。

---

## 6. 资源到位后的触发清单

| 资源 / 条件到位 | 立即执行 |
|---|---|
| Android 真机（现有已 root 设备可用） | `G03`：侧载 APK → 订阅导入 → `tsnet` 上报 → `AT10` 方案 A/C → `AT35` 反向入站 → Doze 保活 → 换订阅隔离 |
| Windows Full 安装包与验收机 | `G04`：安装 → 服务注册 → GUI/能力表比对 → TUN/RDP → 卸载残留 → SmartScreen 指引核对 |
| VPS（Phase 4 Runner 就绪） | `G06`：`derper --verify-clients` 同 revision 成员校验 → Runner 自管 DNS-01 签发/热加载 → 九动作编排 → `T80` 5 分钟超时回退 |
| 专用 Tunnel 及独立授权 | `G07`：`cloudflared` 接入 `observer-origin` → 路由过滤 → 越权与降级测试 |
| 对称 NAT 拓扑 | `G01`：Peer Relay 路径归因与字节比对 |
| `observer-server`（Phase 2 就绪） | `G05` / `G02`：关闭官方 HTTPS/MagicDNS 下方案 A 与自有域名公共 CA 方案 C 端到端上报及 `ETag`/`412` 联调 |

---

## 7. 结论

Phase 0 的价值在于把「技术上能不能做」问清楚了：核心观测钩子在真实链路上零误差、Mihomo 出站与非 Android 侧 `AT35` 反向入站均已在真实 Tailnet 跑通（`0002` 安全护栏通过竞态单测与独立复核）、真实 `api.tailscale.com` 条件写入/HuJSON 注释保留/回滚与两条 API 红线已实测坐实、公网 `derper` TCP/UDP 自定义端口与公共 CA TLS 可达性已实测确认（临时节点已停机）、Android 内核可交付、Windows 构建与驱动校验脚本可验证。这些不再是文档里的判断，而是可复现的测量或有据可查的计划。

原评审以 **`CONDITIONAL_EXIT`** 结束 Phase 0，允许进入 Phase 1。此后协议与 SDK 已冻结，[Phase 2 本地验证](PHASE2-LOCAL.md)正在进行。第 3、5、6 节继续跟踪未完成的验收与设计约束。
