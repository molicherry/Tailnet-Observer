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

| Gate | 结论 | 离线可复现证据 | 真实环境证据 | 阻塞资源 |
|---|---|---|---|---|
| `G01` | `IN_PROGRESS` | 双上游补丁、单测、`0 allocs/op` 基准、全包回归 | 真实 Tailnet 跨节点归因；`tcpdump` 字节零误差（`AT02`） | Peer Relay 拓扑、WAN 劣化构造 |
| `G02` | `IN_PROGRESS` | 解析/脱敏/惰性/重载去重、`0002` 入站 20 项拒绝矩阵 | 真实控制平面入网（2.1 s）、三对端连通、`observer` 负向对照 | `Observer Server` 上报端到端（依赖 Phase 1）；真实 Tailnet 双节点反向入站（`AT35` 桌面/Mihomo 侧，可复用 `G02` §3.3 实网环境补测） |
| `G03` | `IN_PROGRESS` | 源码链路核查、`0001`+`0002` 应用、`gomobile bind` 产出 45 MB `core.aar` | 无 | Android 真机（`AT09`/`AT10`/`AT33`/`AT35`）；Flutter SDK |
| `G04` | `IN_PROGRESS` | 交叉编译、`wintun 0.14.1` 锁定与验签、SHA-256 清单脚本 | 无 | Windows 实机（`AT11`） |
| `G05` | `IN_PROGRESS` | HuJSON/ETag/412/OAuth 原型全绿 | 无 | OAuth Client 凭据 |
| `G06` | `IN_PROGRESS` | 状态机、崩溃恢复、9 动作白名单、`T80` 回退 | 无 | VPS + DNS-01 域名 |
| `G07` | `IN_PROGRESS` | 信任边界、Origin 隔离、时钟估计、队列 | 无 | 域名 + `cloudflared` 容器 |
| `G08` | `IN_PROGRESS` | SQLite WAL/`VACUUM INTO` 基线 | 无 | 三模式实机资源对照（依赖 G01–G03 集成） |

---

## 3. 剩余阻塞按「缺什么」归类

### 3.1 已充分完成，无外部依赖

- `G01` 的观测补丁与路径归因、`G02` 的出站实网入网与 `0002` 入站离线护栏、`G03` 的 Android 内核交付、`G04` 的 Windows 构建与 SHA-256 校验脚本；`G05`–`G08` 的全部离线原型。

### 3.2 缺 OAuth Client（阻塞 `G05`）

需要独立测试 Tailnet 中拥有 `policy_file`、`devices:posture_attributes`、`devices:core:read` 的 OAuth Client `client_id` / `client_secret`。缺失导致无法验证：`GET /acl` 的 `ETag` 获取、`If-Match` 条件写入、过期 `ETag` 触发 `412` 并中止、HuJSON 注释保留、最小 scope 实测确认（`AT01`/`AT20`/`AT21`）。

### 3.3 缺 Android 真机（阻塞 `G03` 与 `AT35`）

需要一台未 root 的 Android 设备。缺失导致无法验证：订阅导入后 `tsnet` 真实上报（`AT09`）、方案 A/C 含 `server_tailnet_ip` 绕过 FakeIP/DNS Rebinding（`AT10`）、`proxies[].inbounds` 反向访问手机回环服务且绕过 TUN（`AT35`）、息屏/Doze 保活与断连降级、换订阅后凭据队列隔离（`AT33`）。

### 3.4 缺 Windows 实机（阻塞 `G04` 与 `AT11`）

需要 Windows 10/11 x64。缺失导致无法验证：安装器与服务注册、GUI 与 Shell 集成、系统级 TUN/VPN 与 RDP 双向连通、`wintun.dll` 运行时加载、未签名应用的 SmartScreen 指引、能力表一致性。

### 3.5 缺 VPS 与域名（阻塞 `G06`、`G07`）

- `G06`：一台可部署 `derper --verify-clients` 的 Linux VPS，用于同 revision `tailscaled` 校验、自定义端口、DNS-01 签发与 `T80` 超时回退（`AT16`–`AT18`、`AT31`、`AT32`）。
- `G07`：一个可承担 Cloudflare Tunnel 的域名，用于 `observer-origin` 隔离网络与 `cloudflared` 的真实联调（`AT06`、`AT23`–`AT25`）。

### 3.6 缺 Flutter SDK（阻塞 `G03` 的 APK 组装）

Go 内核已可通过 `gomobile bind` 产出 `core.aar`，但组装完整 `FlClash-Observer-arm64.apk` 需要 Flutter SDK 与 Gradle。此项**不阻塞真机验收的逻辑**，但决定 `AT35` 能否在真实 FlClash 上执行。

### 3.7 缺拓扑条件（阻塞 `G01` 的 Peer Relay）

需要对称 NAT 环境与具备中继条件的候选节点，用于验证 Peer Relay 路径的字节归因。当前真实联调只覆盖 Direct 与 DERP。

---

## 4. 退出判定

- **按 `ROADMAP` 的「证据或计划」口径**：`G01`–`G08` 现已全部具备可复现证据或明确计划，**满足退出条件**。
- **按 `TEMPLATE` 的结论枚举口径**：八个 gate 全部为 `IN_PROGRESS`，**无一完成退出**。

本评审的结论是：**Phase 0 以 `CONDITIONAL_EXIT` 结束**，理由与代价同时记录：

1. 技术上不存在「还没试过」的未知项——每一项阻塞都已定位到具体的外部资源或拓扑条件，见第 3 节。
2. 但不存在任何一个 gate 可以标记为 `PASS` 或 `CONDITIONAL_PASS`。把 Phase 0 表述为「已完成」会违反 [`AGENTS.md`](../AGENTS.md) 第 1.4 条（禁止把规划目标写成已实现功能）。
3. 因此 Phase 1 可以开始，但 `G01`–`G08` 的追踪状态保持不变，任何 gate 都不得因 Phase 1 启动而升级为 `PASS`。

---

## 5. Phase 1 的前置约束

Phase 1（`pkg/protocol` + `pkg/sdk`）不依赖第 3 节列出的任何外部资源，可在资源到位前持续推进。但设计时必须吸收 Phase 0 已验证出的三条硬约束：

1. **`tsnet` 出站拨号必须显式注入 `SystemDial`**。不注入时 `netns` dialer 会绑定具体网卡并绕过 TUN 策略路由，在 FakeIP 环境下表现为停留在 `NeedsLogin` 直至超时且不产生任何控制平面错误（见 [`G01` 报告 3.4](../test/phase0/g01-core-hooks/REPORT.md)）。
2. **`pkg/sdk` 必须具备正式的 `MagicSock` / Conn 注入点**。`(*tsnet.Server).Sys()` 虽是公开方法，但上游标注为不稳定内部 API；验证工具可以用，产品代码不得耦合该路径。
3. **协议层需同时承载 `observer` 与 `inbounds` 两类配置语义**，且二者必须解耦：`observer.enabled: false` 不得中断入站转发，未配置 `inbounds` 不得影响采集（见 [`ADR-0002`](adr/0002-tailscale-inbound-forwarding.md) 第 3.5 条）。

同时，Phase 0 暴露的重复实现必须在 Phase 1 收敛，否则会被复制进 `internal/server` / `internal/manager` / `internal/runner`：三套脱敏（`g05` 两处 `RedactedSummary`、`g06` `RenderSanitizedSummary`、`g07` `RedactSecrets`）、两套假时钟、两处 FakeIP 校验。

---

## 6. 资源到位后的触发清单

| 资源到位 | 立即执行 |
|---|---|
| 双节点真实 Tailnet（已有环境可复测） | `G02`：真实 Tailnet 对端经 `proxies[].inbounds` 反向访问本机环回服务，补齐 `AT35` 非 Android 侧实测 |
| OAuth Client | `G05`：换取 token → `GET /acl` 取 `ETag` → `If-Match` 写入 → 过期 `ETag` 触发 `412` → 回滚 → HuJSON 注释比对 |
| Android 真机 | `G03`：侧载 APK → 订阅导入 → `tsnet` 上报 → `AT10` 方案 A/C → `AT35` 反向入站 → Doze 保活 → 换订阅隔离 |
| Windows 实机 | `G04`：安装 → 服务注册 → GUI/能力表比对 → TUN/RDP → 卸载残留 → SmartScreen 指引核对 |
| VPS | `G06`：`derper --verify-clients` → 自定义端口 → DNS-01 → `T80` 5 分钟超时回退 |
| 域名 | `G07`：`cloudflared` 接入 `observer-origin` → 路由过滤 → 越权与降级测试 |
| 对称 NAT 拓扑 | `G01`：Peer Relay 路径归因与字节比对 |

---

## 7. 结论

Phase 0 的价值在于把「技术上能不能做」问清楚了：核心观测钩子在真实链路上零误差、Mihomo 出站已完成真实控制平面入网连通、`0002` 入站转发与安全护栏已通过竞态单测与独立复核（真实 Tailnet 双节点反向入站 `AT35` 待实测）、Android 内核可交付、Windows 构建与驱动校验脚本可验证。这些不再是文档里的判断，而是可复现的测量或有据可查的计划。

Phase 0 没有交付任何产品代码——`cmd/`、`pkg/`、`internal/` 至今仍是脚手架。这与 `ROADMAP` 对 Phase 0「高风险原型与 ADR 冻结」的定位一致，但也意味着 Phase 1 是第一段真正写产品的路。

因此本评审建议：**以 `CONDITIONAL_EXIT` 结束 Phase 0，立即进入 Phase 1**，并保留第 3、6 节作为资源到位后的执行清单。
