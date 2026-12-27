# Tailnet Observer — 产品需求规格说明书（PRD）

> 版本：v1.4 · 最终产品需求基线  
> 日期：2026-12-11  
> 状态：产品方向、通信、订阅接入及 Tailscale 入站转发边界已确认；技术准入项验证中；工程默认值待 Phase 0 固化  
> 项目名称：Tailnet Observer（暂定）  
> 面向读者：项目负责人、架构师、开发人员、测试人员、AI 编码代理、开源贡献者

本文中的「必须」「不得」为规范性要求；「建议」为可通过 ADR 调整的工程默认方案。除明确说明为上游既有能力外，本文所述组件、接口、配置和性能均为拟开发目标，不表示已经实现。P0 是 v1.0 发布门槛，不代表第一轮 MVP 必须一次完成。本文为需求基线；实现细节由后续架构、协议、安全和测试规范细化，不得与已确认产品决策冲突。

**v1.2 变更记录：** 以 v1.1 为完整底稿，接受需求评审的八项 P0 修订、P1 架构完善项、隐私披露和优先级修正，并新增 T76–T80。D07 恢复为不修改 FlClash UI，仅内核配置与必要构建集成；D02 的 Headscale P1、D06 可选公网备用及 D10 独立 Manager 保持 v1.1 决策。保留原有 T1–T75 编号，新增约束与旧条目共同生效；冲突时以本修订稿明确定义为准。本文未执行实际编译、网络部署、签名或性能测试，所有技术准入条件仍待验证。

**v1.3 变更记录：** 在完整 v1.2 基线上落实最终通信决策：P0 默认方案 A（Tailnet HTTP），P0 可选方案 C（自有域名 + 公共 CA HTTPS）。移除 Observer 对 Tailscale 官方 HTTPS 证书、MagicDNS 的强制依赖与 Observer 私有 CA 功能规划；不修改 Android 系统 CA 或 FlClash UI。C 是用户显式选择的部署模式，不是 A 的自动故障备用；独立可选 Cloudflare Tunnel 公网 Web、已注册 Agent 公网备用遥测与 P1 Webhook 保留，公网客户端入口必须 HTTPS。DERP Manager 高风险审批仅允许独立 Tailnet HTTPS 或本机 CLI；默认 A 可使用 CLI 而不需要域名。其余产品范围、T1–T80、AT01–AT34 和 G01–G08 保留，相关条目及验收同步修订。本版本不是已实现软件；未执行编译、部署或实机测试。

**v1.3.1 变更记录：** 根据负责人最新决定，D07/T73 改为允许用户选择并信任的 Mihomo/FlClash 订阅直接配置 Observer（包括独立 Agent Token、启停、目标身份及可选公网备用参数）；不再要求独立本地 Override、配置来源隔离、来源标记或额外 UI。一次性引导仍为可选注册方式，不强制使用；已绑定的机器凭据与历史队列不能跨目标自动复用。接受其余评审意见：C 的可选 `server_tailnet_ip`（IPv4/IPv6、保留 SNI/Host 与证书验证）、DNS Rebinding/FakeIP 自检、统一配置示例、HTTP Web 复制与下载降级、Markdown/Mermaid 格式和唯一权威 PRD 管理。同步修订需求、协议、安全、部署、验收与 G03；不新增功能编号。订阅信任模型是负责人明确接受的取舍，并非对恶意订阅的隔离保证。此前与此相冲突的订阅隔离条款不再生效。

**v1.4 变更记录：** 根据负责人确认的架构决策（见 [ADR-0002](docs/adr/0002-tailscale-inbound-forwarding.md)），将 Embedded Tailscale 入站 TCP 端口转发（方案 A：复用 `proxies[].type=tailscale` 现有 `tsnet.Server`，新增 `inbounds` 配置段）以 P0 **`T81`** 与 **`AT35`** 正式纳入 v1.0 范围（UDP 入站留作 P1）。同步修订 `D07`、`T32`、`T73`、第 7.5 节、`G02`/`G03` 与基线维护范围：保持 FlClash 原 Flutter UI 零修改与单一逻辑节点不变；强制限定字面回环 IP 目标（`127.0.0.0/8` / `::1`），明确禁止域名、非回环私网/CGNAT/FakeIP/公网 IP、`allow-lan` 与 Tailscale Funnel，本地回环拨号严禁经过代理链或 Android TUN；仅在显式配置非空 `inbounds` 时豁免 `T32` 惰性启动并保持与 `observer.enabled` 完全解耦；同步披露受信订阅携带 `inbounds` 的回环端口暴露边界与 Android Doze 保活限制。

**2026-12-17 · v1.4 Android 实机验收修订**

经项目负责人确认，已 root 和未 root 的 Android 真机均可用于验收，无须分别测试两种设备。应用仍须以普通应用权限运行。见 [ADR-0042](docs/adr/0042-android-device-eligibility.md)。

**2026-12-26 · v1.4 Android 双客户端开发修订**

项目负责人决定本轮 Android 只开发独立 Full（T29），提前实现 ARM64 开发预览并单独验收。FlClash 路线（T33）暂停，保留原有实现、发行门槛和 D07 约束。独立应用不共用其他应用的登录和队列。见 [ADR-0082](docs/adr/0082-android-full-and-embedded.md)。

后续按 [ADR-0083](docs/adr/0083-android-full-parity.md) 对齐 Windows Full 的上游修订、客户端设置、路径时间条与主动测量、后台连接、账号与文件、覆盖升级及回退。Android 仍按系统权限与单独证据验收。

## 目录

1. [项目背景与目标](#1-项目背景与目标)
2. [已确认决策与默认约束](#2-已确认决策与默认约束)
3. [用户角色与使用场景](#3-用户角色与使用场景)
4. [系统架构与组件边界](#4-系统架构与组件边界)
5. [功能需求登记册](#5-功能需求登记册)
6. [网络观测、诊断与统计口径](#6-网络观测诊断与统计口径)
7. [客户端与控制平面](#7-客户端与控制平面)
8. [通信、数据与安全](#8-通信数据与安全)
9. [DERP 分析、自动部署与管理](#9-derp-分析自动部署与管理)
10. [产品界面与操作流程](#10-产品界面与操作流程)
11. [部署与交付](#11-部署与交付)
12. [非功能性要求](#12-非功能性要求)
13. [验收测试与发布准入](#13-验收测试与发布准入)
14. [开发阶段与范围边界](#14-开发阶段与范围边界)
15. [待验证事项及默认决策记录](#15-待验证事项及默认决策记录)
16. [上游参考资料](#16-上游参考资料)

---

## 1. 项目背景与目标

### 1.1 问题陈述

现有 Tailnet 存在间歇性卡顿，项目提出者曾观察到直连 RTT 约 6–24 ms、DERP RTT 约 220–390 ms。该组数据为初始问题背景，不构成所有链路的基线，也不证明每次卡顿一定由 DERP 导致。

原有客户端及常规网络监控通常难以统一回答：谁与谁正在通信、实际使用什么路径、路径何时退化、恢复需要多久、代理底层是否影响 Overlay、哪些节点缺少观测，以及部署新中继是否有收益。

设备可能通过系统级 Tailscale VPN 加入 Tailnet，也可能通过 FlClash/Mihomo 内嵌的 Tailscale 出站接入。仅采集独立 `tailscaled` 无法覆盖后者。

### 1.2 产品定位

面向公众发布的开源、自托管、Tailnet 原生网络可观测性、故障诊断及 DERP 基础设施管理平台，v1.0 面向官方 Tailscale，并预留控制平面抽象以在 P1 兼容用户已有 Headscale。

平台应同时支持以下能力：

- 在不接管现有客户端的前提下，通过轻量 Agent 监控 Tailnet。
- 提供可替代官方系统 VPN 的增强客户端，复用上游网络核心。
- 在 Mihomo 内核中嵌入公共 Observer SDK，保留 FlClash UI 和既有代理功能。
- 集中展示设备、链路、实际路径、RTT、历史事件、诊断证据与覆盖率。
- 基于实际观测比较直连优化、Peer Relay 和自建 DERP，并在授权后自动部署、管理 DERP。

### 1.3 成功标准

用户能够在同一后台回答：

1. 哪些节点可见，哪些节点实际有观测能力，哪些链路当前活跃？
2. 重点链路（例如 `work ↔ mihomo-1`）过去 24 小时何时经过 DERP、使用多久、RTT 如何变化、哪些时段未知？
3. 异常更可能位于本地网络、上游代理、Tailscale Overlay、中继还是业务服务？证据与置信度是什么？
4. 是否值得部署 DERP，候选区域的预计收益、实测覆盖率和成本如何？
5. 授权后能否安全完成中继部署、成员校验、DERP Map 发布、效果验证与失败回滚？
6. 关闭监控、Server 离线或 Manager 不可用时，原有 VPN、代理和已经运行的 DERP 能否继续工作？

### 1.4 非目标

本项目不自研 WireGuard、Tailscale 控制协议、协调服务器、代理协议或 NAT 穿透算法；不替代用户现有 Headscale；不提供通用运维 Shell、集中接管 VPN、自动购买 VPS、SaaS 多租户或自动修复客户端网络；不将 DERP Manager/Runner 暴露至公网。Observer 不实现 Tailscale 官方 HTTPS 证书申请/续期集成或自建私有 CA/自签名信任管理；不要求用户修改 Android 系统 CA。MagicDNS 作为 VPN 原有功能和诊断对象保留，但不作为 Observer 部署前置条件。

首版保留 FlClash 代理主界面，独立 Android VPN 应用按 T29 单独开发和验证。不实现 Headscale 控制平面适配（降级为 P1），不自动配置 Peer Relay，不同时管理多个 Tailnet。macOS 完整客户端、iOS、其他代理核心及更大规模数据库属于后续扩展；不得影响首版架构可扩展性。

---

## 2. 已确认决策与默认约束

### 2.1 用户已确认的决策（不可擅自修改）

| ID | 决策 | 约束 |
|---|---|---|
| D01 | 面向公众发布 | 开源、自托管、可安装、可升级、文档和许可证合规 |
| D02 | 官方 Tailscale（v1.0），Headscale（P1） | 每次部署绑定一个控制平面及一个 Tailnet；v1.0 面向官方 Tailscale，架构保留 Provider 抽象并在 P1 完成 Headscale 真实兼容测试 |
| D03 | Windows 完整客户端纳入首版 | Linux/Docker、Windows、Android FlClash 并行纳入 v1.0 范围。Windows Full 兼容范围含 Windows Server 2022/2025 x64 桌面体验版 |
| D04 | 集中管理仅监控与诊断 | 不远程修改客户端 VPN、路由、DNS、Exit Node 或代理配置 |
| D05 | 默认被动，异常时主动探测 | 默认 Adaptive；Passive 可完全禁止主动探测；Survey 须显式授权；禁止默认全网持续互 Ping，重点链路周期探测默认关闭 |
| D06 | 默认仅 Tailnet；A 默认 HTTP、C 可选自有域名 HTTPS；独立可选公网功能 | A/C 均为 P0，显式选择，不依赖 MagicDNS 或官方 HTTPS Certificates；HTTP 只允许已验证的 Tailnet 通道，HTTPS 不自动降级；公网 Web（P0）、已注册 Agent 公网备用遥测（P0）、公网告警 Webhook（P1）独立授权、默认关闭、仅 HTTPS；Manager/Runner 禁止公网暴露；网络不可达才可触发经授权的公网备用 |
| D07 | Mihomo 最小修改，FlClash UI 完全不改，订阅直接配置，支持受限 Tailscale 入站转发 | 复用原有 tsnet 实例；用户信任的现有订阅或普通配置可直接提供 Observer 参数与独立 Agent Token；可选显式启用有界 TCP 回环入站转发（`T81`，复用同一 `tsnet` 实例，仅字面回环目标，禁用 `allow-lan`/Funnel，直连拨号绕过代理/TUN，与 `observer.enabled` 解耦）；默认均关闭，无需独立本地 Override 或来源标记；仅内核与必要非 UI 构建集成；不新增 Flutter UI，不改变分流、DNS、TUN、代理协议或网络决策逻辑 |
| D08 | DERP 自动部署与管理 | 独立受授权基础设施管理域；不是客户端远程控制权限 |
| D09 | 首版单 Tailnet | 数据模型与协议预留 `tailnet_id`，首版不允许跨 Tailnet 混用 |
| D10 | Server 与 DERP Manager 独立运行 | 同主仓库；默认同一 Compose 可选启用；独立进程/容器、身份、凭据、存储；统一 Web 入口，支持分机部署 |

**D06 与 D10 的安全边界：** Manager 高风险 Web 审批必须使用独立自有域名公共 CA HTTPS（仅 Tailnet 可达）；不配置域名/证书时使用 Manager 主机本机 CLI。不得为了默认 A 而开放明文 Web 审批。A/C 均不改变原有 DERP 的 TLS、STUN、成员认证或控制平面安全要求。

### 2.2 优先级定义

- P0：v1.0 发布必需；未达标不得标记为正式支持。
- P1：正式产品增强能力；可在首版之后的兼容版本交付，界面不得伪装已实现。
- P2：预留扩展；不得阻塞核心发布。

### 2.3 补充默认决策（非用户逐项确认，见第 15 节）

1. 自动部署以用户已经拥有并授权的 VPS 为起点；首次安装 Runner、申请域名、提供必要权限由用户完成。Manager 不购买或自动接管未知主机。
2. 默认只管理项目部署的独立 `derper` 实例；已有外部 DERP 或自建中继可先只读纳管。已有实例的写操作必须明确接管并通过适配器验证，不假定支持任意既有安装方式。
3. 影响 DERP Map、服务版本、停止、删除等高风险操作，必须有 Manager 独立授权。默认新增中继并保留原有可用区域；不自动删除官方或既有 DERP。
4. 首版 Windows 完整安装包以 Windows 10/11 x64 为发布基线；应用层可执行文件/安装器允许未签名发布（提供独立签名发布清单、可信公钥、SHA-256 校验和与构建溯源），网络驱动层复用上游已签名的 `wintun.dll`；ARM64 进行构建验证，是否正式支持取决于驱动及实机测试。Android 首版以 arm64-v8a 为发布基线，使用项目独立 Release Keystore 签名，最低系统版本跟随选定 FlClash 上游并公布。
5. 原生 Linux Server 全新初始化优先复用已验证的宿主 Tailscale，保留独立内嵌 tsnet 并支持双向切换（见 [ADR-0070](docs/adr/0070-host-server.md)），以 Tailnet HTTP 为默认、按用户配置启用自有域名 HTTPS；公网 Web 与备用遥测各自独立启用，经受限 Tunnel Origin 提供服务；Manager 独立 Tailnet 身份且严禁暴露公网；Runner 使用受授权 Tailnet 接入，并在 DERP VPS 本机部署或复用验证用 `tailscaled`。不得为了监控 Embedded 再创建额外被观测节点。
6. Server 采用用户名密码登录（开启公网入口时强制强密码并建议启用 TOTP）；Manager 高风险审批采用独立管理员密码/TOTP（独立 Tailnet HTTPS Web 确认页或本机 CLI 审批；无 HTTPS 时只提供本机 CLI）；观察者只读角色为 P1。所有机器身份均为独立凭据。

7. 方案 A 不要求域名、证书或 MagicDNS；方案 C 使用用户自有域名及公开受信任证书，可加载用户提供的完整证书链/私钥或采用受控 DNS-01 申请与续期。自有域名证书的名称仍可能进入 CT 公共日志，申请前披露；不申请官方 Tailnet HTTPS 证书。Android SDK 无需安装额外 CA。公网 Tunnel 由用户另行授权其第三方数据处理边界。
8. Windows 应用层允许未签名；首版仍须提供可独立验证的签名发布清单及 SHA-256，不能将哈希称为发布者认证。安装器不得要求关闭安全防护。

---

## 3. 用户角色与使用场景

### 3.1 角色

| 角色 | 主要目标 | 权限边界 |
|---|---|---|
| 个人/家庭自托管用户 | 定位远程桌面、代理、家庭网络卡顿 | 安装并管理自己的组件 |
| 小型团队网络管理员 | 查看网络质量、历史、异常影响范围 | 管理监控策略，不借 Observer 改客户端 VPN |
| 观察者（P1） | 查看监控与诊断结果 | 无写入和部署权限 |
| DERP 管理员 | 审核中继部署、发布、升级与回滚 | 仅授权基础设施及 DERP 配置，独立于普通监控身份 |
| Agent / Embedded | 采集本机数据并执行限权诊断 | 不读取业务内容，不接收任意命令 |
| DERP Runner | 管理本机指定中继服务 | 仅已注册资源及受控操作 |
| 上游控制平面管理员 | 授权节点、ACL/Grants、DERP Map 变更 | 仍通过已有控制平面行使权限 |

### 3.2 典型用户旅程

**U01 — 初始安装：** 在一台长期在线服务器启动 Server 并加入用户已有 Tailnet，默认通过 `http://<Tailnet-IP>:8080` 在 Tailnet 内访问初始化页面、设置用户名密码并注册 Agent；不需启用 MagicDNS 或 HTTPS Certificates。需要应用层 TLS 时显式选择方案 C，配置自有域名、Tailnet 地址解析和公共 CA 证书后使用 HTTPS；有需要时分别可选启用 Cloudflare Tunnel 公网 Web 与备用遥测入口。不启用 Manager 也可完成全部基础监控。端口 8080 为拟议默认值，可配置。

**U02 — 替换原生客户端：** 在 Linux 或 Windows 备份旧客户端状态，停止旧网络服务，通过 Agent Full 完成迁移或重新登录，验证 RDP/SSH/MagicDNS 等已有功能；失败时恢复原客户端。不得默认先删除原有客户端和身份。

按 [ADR-0071](docs/adr/0071-server-full-install.md) 细化 U01、U02。支持系统级 Full 的全新原生 Linux 主机默认合装 Server 和 Full，允许单独安装。由 Full 一次登录，Server 复用同一节点。已有系统客户端时复用原连接，迁移仍须显式选择。已有 Server 可在本机管理员预授权后从私网管理界面加装固定的本机 Full，禁止远程接管 VPN 或自动切换既有接收身份。

**U03 — FlClash 接入：** 安装增强版 FlClash，原有 Flutter 界面完全不变。像现有 Tailscale 出站配置 Auth Key 一样，在自己维护或信任的订阅/普通 Mihomo 配置中加入 Observer 参数、预期 Server 节点 ID 和独立 Agent Token（也可选一次性引导）。使用既有订阅更新/配置导入能力，内核复用原出站 tsnet 采集与 Tailnet 上报；C 可选指定实际 Tailnet IP 绕过 DNS，公网备用须客户端配置与 Server 双方授权。无需独立 Override、Observer App、设置页、root、Android CA 或第二个 VPN。订阅提供方可看到其中的明文凭据并影响后续配置，须使用私有可信订阅；若原 APK 签名不兼容，引导安全迁移或重新登录，不承诺无损覆盖安装。

**U04 — 链路故障：** 打开 `work ↔ mihomo-1` 的详情，查看单侧/双侧数据、路径时间线、底层代理变化、MTU/DNS 诊断证据及异常归因；数据不足时展示 Unknown，不给出虚假根因。

**U05 — 中继部署：** 在统一 Web 中查看候选 VPS、授权 Survey、查看收益风险，安装 Runner（本机部署/复用成员验证 `tailscaled`），生成计划，由 Manager 独立 Tailnet HTTPS Web/本机 CLI 验证授权，部署后使用 ETag 条件发布 DERP Map，或导出 Patch 进入 AwaitingManualPublish；限时确认提交后持续观察，未确认的未提交升级按安全规则自动回滚，控制面不可恢复则标记 RollbackPending。

**U06 — 失联恢复：** Tailnet 或 Server 暂时失联，客户端持续提供正常 VPN/代理功能；可运行的 Agent 本地缓存数据（若 Server 和已注册 Agent 双方显式启用备用遥测，且确认 Tailnet 网络不可达，才切换认证公网通道；TLS/认证/授权失败不得触发），恢复后按幂等协议补传；休眠、强杀及缓存溢出导致的缺口必须标记。

---

## 4. 系统架构与组件边界

### 4.1 总体逻辑结构

```mermaid
flowchart TB
    UI[浏览器 / CLI] -->|Tailnet HTTP 默认或自有域名 HTTPS| S[Observer Server]
    subgraph Clients[被观测设备]
        L[Agent Lite + 现有 Tailscale]
        F[Agent Full + 增强 tailscaled]
        E[FlClash + 增强 Mihomo / tsnet]
    end
    L -->|Tailnet 遥测| S
    F -->|Tailnet 遥测| S
    E -->|复用出站 tsnet 遥测| S
    S --- DB[(监控数据库)]

    P[公网 Web / 已注册 Agent] -->|分别授权的 HTTPS 路由| CF[可选 cloudflared]
    CF -->|隔离的 Origin 监听| S
    S -->|受限计划提交 / 状态查询| M[独立 DERP Manager]
    UI -->|独立 HTTPS Web 或本机 CLI 高风险授权| M[独立 DERP Manager]
    M --- MDB[(管理数据库及凭据)]
    M -->|Tailnet 受限管理任务| R[DERP Runner]
    R -->|本机受控部署与超时回退| D[derper + 本机验证 tailscaled]
    M -->|授权 DERP Map 变更或导出 Patch| CP["Tailscale 官方 API（v1.0）/ Headscale（P1）"]
    CP -.->|原有控制协议 / DERP Map| Clients
    D -.->|底层网络：加密中继| Clients
```

图中管理、遥测和实际 DERP 转发是不同链路。默认仅 Tailnet；Server 可选公网 Web 与公网备用遥测分别经隔离 Origin 接入，告警 Webhook 为 P1 独立出站功能。公网入口不依赖 tsnet Listener；DERP Manager 与 Runner 严禁公网暴露。Observer Server 不参与普通业务转发。

### 4.2 组件清单

| 组件 | 职责 | 部署要求 |
|---|---|---|
| Observer Server | 注册、遥测接收、节点拓扑、历史、分析、诊断、告警、Web/API | 必须；原生 Linux 优先复用宿主节点，Docker 支持独立 tsnet 或与容器内 Full 共用节点；A 默认 HTTP，C 可选自有域名 HTTPS |
| Observer SDK | 公共模型、能力声明、事件、采样、探测调度、队列、上报 | 库；不独立部署 |
| Agent Lite | 读取现有 Tailscale LocalAPI/CLI/metrics | 可选；不新建节点，不自动提权 |
| Agent Full | 完整系统 VPN、增强核心、SDK、CLI | 可选；替换原有客户端时使用 |
| Observer Desktop | Windows GUI、托盘、VPN 服务本地管理 | 首版 Windows 安装包 |
| Agent Embedded | Mihomo 内的适配器及 Observer SDK | 随 Mihomo 编译；无独立进程要求 |
| FlClash Enhanced | 使用增强 Mihomo 的移动/桌面客户端，Flutter UI 完全不变 | Android 首版；桌面构建按兼容情况发布 |
| DERP Manager | 计划、审批、部署编排、控制平面写入、升级、回滚 | 可选；独立容器/进程与独立 Tailnet 身份；严禁暴露公网 |
| DERP Runner | 受限本地部署、本机验证 `tailscaled` 托管、超时回退、健康、更新 | 每台受管 DERP 主机；严禁暴露公网 |
| derper | 真正的 DERP/STUN 中继 | 在候选 VPS 上直接公网监听，独立于 Server/Manager |
| Observer CLI | 自检、查询、部署辅助、诊断 | 可选二进制；遵守相同权限 |

### 4.3 组件关系与故障隔离

- SDK 通过 Adapter 获取数据；不允许 UI 或 Server 直接访问客户端 LocalAPI 或 VPN 私钥。原生 Linux 接收端的宿主身份适配器仅可读取本机偏好、无对端状态和 WhoIs 以核验监听及来访身份，严禁代理 LocalAPI。
- 按 [ADR-0072](docs/adr/0072-local-collection-and-rebind.md)，宿主接收身份可经私网管理员单独授权，由受限本机采集适配器只读获取本机观测并注册为同节点采集器。不得开放同节点网络自注册。按业务、监控专用和不可拆分的混合用途展示已观测区间。变更接收身份需重新核验、独立授权、隔离队列，保留原绑定和历史供显式回退。
- Server、Manager 必须独立进程/容器；可使用同一 Compose 文件 `derp` profile，但禁止共享凭据目录、管理数据库、Docker Socket 或主机 root 权限。
- Server 仅有 Manager 的计划提交/状态查询权限，不持有能批准、执行、修改控制平面配置的凭据。Manager 重新计算计划、验证目标与差异，不盲信 Server。
- 统一 Web 中可以查看 DERP 状态、发起计划；实际高风险授权必须由 Manager 独立可信 Tailnet HTTPS Web 审批页（自有域名公共 CA、独立身份/密码）或本机 CLI 完成；未配置 HTTPS 时仅使用本机 CLI。Server 被攻破后，不得仅凭 Server 的机器身份自动执行高风险任务。独立授权可作为同一操作流程中的确认步骤，无需第二套日常后台。
- Manager 离线：监控正常，新的 DERP 管理任务不可用；已经运行的 derper 不依赖 Manager 存活。Server 离线：Agent 缓存，VPN/代理继续；已批准的任务只按其持久化状态和安全边界执行，不能凭空扩大授权。
- 同进程 SDK 只能实现代码级边界，不能声称具备 OS 进程隔离；必须通过最小接口和审计降低风险。

### 4.4 推荐技术栈（非强制需求）

| 模块 | 默认建议 |
|---|---|
| Server / SDK / Agent / Manager / Runner | Go |
| API / 实时更新 | `net/http` + Chi；REST + SSE；OpenAPI |
| 存储 | SQLite WAL；版本化迁移；Server 与 Manager 分库 |
| 前端 | Vue 3 + TypeScript + Vite；ECharts；Cytoscape.js |
| Windows | Wails + Vue 3；受限 IPC / Named Pipe；上游 VPN 服务/驱动 |
| Android | 本轮独立 Full 使用单独包名、原生界面和系统 VpnService。FlClash 路线暂停，保留原 Flutter UI |
| 交付 | Docker Compose、systemd、跨平台安装包（含签名 APK / SHA-256 校验）、GitHub Actions、GHCR 或等效制品仓库 |

实际框架版本与依赖须在 Phase 0 固定。首版不要求 Redis、Kafka、Kubernetes 或独立时序数据库。

---

## 5. 功能需求登记册

下列 T1–T65 沿用此前方案的编号，并明确可测验收；T66–T75 为既有澄清条款，T76–T80 为本轮新增约束。为减少历史需求歧义，T22/T42 的「迁移」是安全迁移流程，不等于保证所有平台可保留身份；T33 指增强 FlClash Android，不是独立原生 Android VPN；T49 的发布能力依赖获得合法控制平面写入/配置权限。

### 5.1 网络监控与诊断

| ID | 优先级 | 需求 | 验收标准 |
|---|:---:|---|---|
| T1 | P0 | 当前节点及链路状态 | Web/CLI 展示可见节点、观测方向、活动状态、已知路径、更新时间；未知不当作正常 |
| T2 | P0 | 任意可观测节点间 RTT、路径、抖动 | 能选择 A→B 和 B→A；按能力与授权发起诊断；未部署一侧、不可达、无被动 RTT 样本时明确缺失，不要求被动模式连续 RTT |
| T3 | P0 | 历史路径与切换事件 | 可查询 24h 直连/DERP/Peer Relay/混合/空闲/未知时长及有效覆盖率，显示事件与恢复时间 |
| T4 | P0 | 设备类型和生命周期 | 桌面、服务器、移动端可分类；区分已报告停止、失联、疑似休眠；不可推断为已确认睡眠 |
| T5 | P0 | DERP 选址及收益分析 | 比较候选区域同口径指标；支持授权 Survey（T79）；区分估算、实测、未知，不保证每条链路都有测量数据 |
| T6 | P0 | 轻量长期运行 | 满足第 12 节负载基线、资源预算及有界存储 |
| T7 | P0 | 最小权限只读监控 | Lite 普通用户可用接口按能力降级；不自动提权、不修改 VPN 配置 |
| T8 | P0 | NAT/UDP/IPv4/IPv6/MTU/DNS 诊断 | 显示网络可用性、可观测映射特征、Path MTU/大包探测及 MagicDNS 冲突检查、诊断来源及缺失项，不伪造 NAT 类型 |
| T9 | P0 | 超时及探测丢包 | 按探测类型统计 RTT、超时和有效请求，取消/未执行不计为丢包 |
| T10 | P0 | 多链路异常关联 | 至少区分单设备、单链路、共享 DERP 或代理异常候选，结果可追溯证据 |
| T11 | P0 | 数据质量与覆盖率 | 显示 fresh/stale/missing、来源、置信度；失联不无限外推最后一次路径 |
| T12 | P1 | 底层网络环境变化 | 关联接口、地址族、网络切换与路径事件；按隐私设置控制细节 |
| T13 | P1 | 业务可达性 | 授权 TCP/HTTP 探测，结果与 Overlay RTT 分开；不采集业务响应正文 |
| T14 | P1 | 通用告警与外部通知 | 支持持续 DERP、异常 RTT/丢包、频繁切换、失联、密钥过期等规则及去重、恢复、静默；管理员可独立启用脱敏公网 Webhook（防 SSRF）；T50 所需 DERP 站内健康/配额阈值告警独立为 P0 |
| T15 | P0 | 链路矩阵及拓扑图 | 源/目标明确；点击进入详情；节点数增加时支持分页/过滤，不主动探测填满矩阵 |
| T16 | P1 | 数据导出 | CSV/JSON 导出及授权 Prometheus 聚合指标；不暴露高基数敏感标签或公网端点 |
| T17 | P0 | 断线缓存、补传与公网备用 | 本地有界队列；默认禁止公网发送；Agent 与 Server 双方显式授权且已注册时，才因 Tailnet 网络不可达使用独立认证遥测入口；TLS/认证/授权失败不触发回退；恢复优先 Tailnet，幂等补传并显示缺口 |

### 5.2 完整客户端与 VPN 兼容

| ID | 优先级 | 需求 | 验收标准 |
|---|:---:|---|---|
| T18 | P0 | Agent Full 内置完整 Tailscale Core | 用户只需安装 Full 套件；不依赖另装官方客户端；上游 VPN 能力通过测试 |
| T19 | P0 | 系统级 TUN/VPN | Linux、Windows 的普通应用可走 Tailnet，SSH/RDP 双向连通；明确必要系统权限 |
| T20 | P0 | 原版客户端互通 | Lite、Full、Embedded、官方原版在受支持版本/策略下正常通信 |
| T21 | P0 | 官方控制平面 | 登录、注册、审批、节点持久化、DERP Map、路由/DNS 等受支持能力通过测试 |
| T22 | P0 | 节点迁移 | 提供平台兼容检测、状态备份、停旧启新、身份验证、失败回滚；不支持保留身份时提示重登 |
| T23 | P0 | 核心路径事件 | Full/Embedded 捕获有证据的路径选择/实际使用变化并区分初次协商 |
| T24 | P0 | 逐链路逐路径流量 | Full/Embedded 按对端、方向、传输类型统计加密流量；与可控测试对照；未知不能分摊猜测 |
| T25 | P0 | Lite / Full 双模式 | 可独立部署、共用协议；Lite 不要求替换原版；Full 支持关闭监控继续联网 |
| T26 | P0 | VPN 与监控故障隔离 | Server 不可达、队列满、SDK 上报超时不阻塞正常业务转发 |
| T27 | P0 | 上游安全更新 | 固定上游版本，记录补丁，及时评估和发布安全修复；有兼容 CI 与回滚 |
| T28 | P0 | Windows GUI 与系统服务 | x64 安装包；应用层可未签名，提供签名发布清单、SHA-256 与构建溯源；驱动层复用合规的上游签名 `wintun.dll`；登录、连接、托盘、本地设置、服务、无人值守及卸载测试；Headscale 入口仅预留，P1 正式兼容 |
| T29 | P2 | 独立 Android VPN 客户端 | 提前开发 ARM64 预览，支持官方登录、系统 VPN、设备与路径、区间流量、被动质量和私网采集注册。独立签名与验收，不修改 FlClash 或复用其他应用凭据 |
| T30 | P0 | 客户端升级回滚 | 保留可恢复版本与状态；明确不兼容的状态格式，禁止不安全降级 |

### 5.3 SDK、Mihomo 与移动端

| ID | 优先级 | 需求 | 验收标准 |
|---|:---:|---|---|
| T31 | P0 | 公共 Observer SDK | Lite/Full/Embedded 复用模型、队列、认证和上报；无重复服务端协议 |
| T32 | P0 | Mihomo 内嵌采集与同核入站复用 | 复用原 Tailscale 出站/tsnet，监控启用前后及开启受限入站（T81）时逻辑节点数均不增加；未配置 inbounds 时维持惰性启动不因采集额外唤醒 |
| T33 | P0 | 增强 FlClash Android | 独立签名 APK 可安装；不新增/修改任何 FlClash UI；通过原有订阅或普通配置直接启停监控及注册；不要求本地 Override、来源隔离或 root；原分流、TUN、配置重载及 Tailscale 出站通过测试 |
| T34 | P0 | Underlay/Overlay 分层诊断 | 分开记录代理路径、Tailscale 路径及业务指标；实际未知不按配置填充 |
| T35 | P0 | 设备、实例、逻辑节点分离与仲裁 | 多出站分别记录，实际共享 tsnet 身份不重复建节点；按身份、数据新鲜度、统计窗口、证据质量及冲突状态仲裁；计数器不重复累计（T78） |
| T36 | P0 | 能力声明 | 注册及能力变化时报告版本、采集能力、权限不足原因；Server 按能力展示 |
| T37 | P0 | 数据来源及可信度 | Observed/Probed/Inferred/Configured/Unknown 可追溯；估计不当实测 |
| T38 | P0 | 生命周期与重载 | 重复重载/停止/恢复后无 SDK 任务泄漏、重复注册、旧实例遥测或错误身份归属 |
| T39 | P0 | Tailnet 上报、防回环与可控备用 | 各模式默认指定 Tailnet 身份；可选专用拨号器按预期节点 ID 验证并直连 `server_tailnet_ip`（IPv4/IPv6），C 保留原域名 SNI/Host 与证书校验；不改变全局 DNS/FakeIP；独立公网遥测开关获准且已注册后仅因网络不可达回退；Android 备用不递归；TLS/认证/授权错误不回退 |
| T40 | P0 | 敏感字段白名单 | 构造含凭据/业务内容的测试输入，确认未进入遥测、监控队列、日志、监控数据库或诊断导出；用户主动配置的 Agent Token 可存在私有订阅及专用认证/安全存储中，不承诺保护明文凭据免受订阅提供方读取 |
| T41 | P0 | 上游兼容与 CI | 两条核心分支独立固定 commit，记录补丁，自动构建及回归测试 |
| T42 | P0 | 配置及身份迁移工具 | Linux/Windows/FlClash 提供对应流程；Android 无法读取旧私有状态时安全重登 |
| T43 | P2 | 多 Tailnet | 首版仅预留主键、协议和命名空间；拒绝混入其他 Tailnet |
| T44 | P0 | 监控关闭 | Lite/Full 可本地关闭；Embedded 通过订阅或普通配置移除 Observer 或设置 `enabled: false`（不增加 UI）；停止采集、探测及上报，按明确配置保留或清理缓存；原 VPN/代理正常 |
| T45 | P0 | 网络数据面不受干扰 | 核心钩子有界、非阻塞、不改路由选择；SDK 关闭/开启对照满足资源与性能指标 |
| T46 | P0 | DERP 部署前后效果评估 | 对同链路、同统计口径、可比时段计算实际中继使用变化、RTT、覆盖率；无新中继样本时标为未验证 |

### 5.4 控制平面、DERP、部署与公众发布

| ID | 优先级 | 需求 | 验收标准 |
|---|:---:|---|---|
| T47 | P1 | Headscale 兼容 | 支持自定义控制 URL、使用满足上游安全要求的控制服务 HTTPS（支持公共 CA）、登录、通信、DERP Map 和经验证的管理适配；复用 A/C Observer 通信模式，不新增 Observer 私有 CA 功能（v1.0 预留 Provider 抽象，P1 交付） |
| T48 | P0 | DERP 自动部署 | 已授权且引导的 VPS 完成预检、固定版本部署、同机验证与多点检查；支持自定义 TLS TCP/STUN UDP 端口及 DNS-01 外部 ACME 签发；不要求手工编译 derper |
| T49 | P0 | DERP Map 自动发布与导出 | 官方 Policy 使用 HuJSON 原文与 ETag/If-Match 条件更新，412 冲突中止并重新审批；回滚同样条件更新；仅修改受管项；Patch 导出独立待人工发布状态 |
| T50 | P0 | DERP 健康、证书与流量配额 | 进程、TLS、STUN、成员验证、多点可达；证书续期/到期及月度流量站内阈值告警；HTTP-01、外部 Cloudflare DNS-01、自有证书按端口组合验证；区分转发、网卡与供应商计费字节 |
| T51 | P0 | DERP 升级及回滚 | 按固定版本逐节点更新；失败恢复已知可用服务与必要的项目所有配置 |
| T52 | P0 | DERP 独立权限体系 | Server 无控制平面写入凭据；Manager/Runner 独立身份，Server 请求不能绕过审批 |
| T53 | P0 | 默认仅 Tailnet，可选受控公网入口 | 默认无公网应用入口；独立启用 Web 或已注册 Agent 遥测时才开放相应隔离 Origin 路由；可脱离 tsnet 数据通路；禁止 Manager/Runner/初始化接口公网暴露；T76 规定详细边界 |
| T54 | P0 | Tailnet HTTP / 自有域名 HTTPS 与认证授权 | A 默认 HTTP，仅验证的 Tailnet 通道；C 可选自有域名公共 CA HTTPS；两种模式均需 Tailnet ACL/Grants、预期 Server 节点 ID 绑定、独立机器凭据及用户认证；指定拨号 IP 不替代节点身份或 TLS 校验。C 与公网入口验证证书链及主机名，禁止降级；无官方 HTTPS/MagicDNS 前置条件；Manager 高风险 Web 审批仅 HTTPS 或本机 CLI；证书申请披露 CT 风险 |
| T55 | P0 | 开源及依赖合规 | 提供许可证、对应源码、构建说明、第三方声明、SBOM；发布前核对驱动/商标等义务 |
| T56 | P0 | 发布包校验与签名策略 | Windows 应用层允许未签名；制品 SHA-256、独立签名发布清单与可信公钥/构建溯源必需；复用合法上游签名 Wintun；Android 独立 Release Keystore 签名；禁止要求关闭安全防护 |
| T57 | P0 | 兼容性矩阵 | 发布可复现的上游版本、控制平面、系统、架构与功能支持表；缺能力明确标示 |
| T58 | P0 | 审计及审批 | 高风险操作绑定计划摘要、目标、操作者、有效期及版本；记录结果、变更差异、回滚和失败原因 |
| T59 | P1 | 细粒度用户角色 | 观察者不可修改规则或部署；监控管理员与 DERP 授权角色隔离；P0 已要求机器权限隔离 |
| T60 | P0 | 备份、恢复与迁移 | Server/Manager 分别备份，数据库及配置迁移可恢复，敏感备份加密或严格保护 |
| T61 | P1 | IPv6-only 环境 | 在无 IPv4 公网的受支持环境验证部署、DNS、Tailnet、证书及中继限制 |
| T62 | P1 | 中英文 | 文案、日期、时区和单位适配；首版默认简体中文并具备可扩展国际化结构 |
| T63 | P1 | 客户端更新检查 | 用户主动检查或授权定期检查可信发布源；不静默强制升级，不上传设备清单 |
| T64 | P0 | 监控自身健康 | 展示队列、最后上报、丢弃数、采集失败、数据库空间、版本；不与节点网络状态混淆 |
| T65 | P0 | 监控流量及探测干扰控制 | 有预算、冷却、并发上限、禁用开关，标记诊断/上报流量及其对链路的可能影响 |

### 5.5 规格澄清新增条款

以下 T66–T75 为将既有需求转成可执行验收而补充的约束，不是新增大型产品功能。

| ID | 优先级 | 需求 | 验收标准 |
|---|:---:|---|---|
| T66 | P0 | 单 Tailnet 绑定及可信身份 | 首次绑定可审计；遥测身份与注册节点/实例匹配，禁止冒用 ID 或跨网络注入 |
| T67 | P0 | 采集器与业务状态分离 | Server 看不到上报不等于 VPN 离线；远端观测无本地能力时展示单侧与未知 |
| T68 | P0 | 监控路径与实际路径区分 | selected/traffic/probe/home DERP 分字段；监控专用链路单列，无法分离字节时明确包含监控流量 |
| T69 | P0 | Manager 可选及独立部署 | Server-only 完整可用；Compose profile 或分机启动；互停服务不破坏现有监控/转发 |
| T70 | P0 | 独立高风险审批 | 由 Manager 可信入口确认，Server 机器身份不能批准；拒绝过期、重放和计划变更后的旧授权 |
| T71 | P0 | DERP 接管与冲突控制 | 只修改受管资源；检测已有服务/端口/配置冲突；不擅自覆盖，不提供开放中继 |
| T72 | P0 | DERP 失联安全恢复与自动回退 | 未提交的已有服务升级/配置切换：关键检查失败立即恢复，超时未收到绑定有效确认默认回退，不因本机检查正常跳过；首次部署无旧版本及 Map 已发布时采用 T80 定义的安全待处理/补偿规则 |
| T73 | P0 | Observer 订阅直配及凭据边界 | 用户信任的现有订阅/普通配置可直接启用、更新目标和独立 Agent Token，或选用一次性引导；默认关闭；不要求配置来源隔离或新增 UI。已绑定凭据与队列按目标和节点隔离，目标变更不得自动转发旧凭据/历史；配置删除/禁用立即停止对应 SDK；凭据不进入遥测或诊断导出；披露订阅提供方信任风险（含可选 `inbounds` 回环端口暴露边界）并支持撤销 |
| T74 | P0 | 被动采集的明确含义 | 观测钩子不主动发探测；遥测通信及上游自身发现流量另计；异常探测可关闭 |
| T75 | P0 | 可操作性自检 | doctor/安装向导识别 LocalAPI 权限、实际 Tailnet 路由/对端身份、A/C、域名/证书有效期、DNS Rebinding（含 RFC6598）、FakeIP、显式拨号 IP 与目标身份不符、DNS 冲突、MTU、控制平面、可达性和端口冲突；A 不以 MagicDNS/官方 HTTPS 未启用为错误；区分 SDK 与浏览器 DNS 问题并给出域名级修复提示 |

### 5.6 补充正式需求（T76–T81）

| ID | 优先级 | 需求 | 验收标准 |
|---|:---:|---|---|
| T76 | P0 | 公网 Web、备用遥测、外部通知独立授权与隔离 | Web/遥测独立开关、独立路由与认证，默认关闭；公网遥测仅已注册绑定身份，禁止初始注册、凭据签发、策略下发、远程诊断和管理写入；P1 Webhook 同样单独授权，不要求首版实现外部通知；关闭任一入口不影响另一入口或 Tailnet；验证伪造转发头、Origin 越权、错误回退及 Android 防回环 |
| T77 | P0 | 时钟偏差估计、离线延迟区分与异常时间戳保护 | 独立双向时间戳估算 offset/uncertainty；区分 sent/received/observed、送达滞后；离线两小时不误判为时钟偏差；保留原始时间，未来/异常时间隔离，限制历史聚合及当前状态影响；同会话单调时间计算时长 |
| T78 | P0 | 多采集器新鲜度仲裁与计数器去重 | 身份/会话、有效期、指标语义与窗口优先于采集器类型；陈旧 Full 不覆盖新鲜 Lite；冲突标记及证据可追溯；共享实际核心计数器不重复累加，迁移/重启/乱序可复现验证 |
| T79 | P0 | DERP 候选区域专项测量及探测预算 | 用户授权 Survey，限定候选目标、时间窗、探测类型、频率、并发与总预算，可取消；无双端/同口径数据不生成完整实测结论；可选低频重点链路采样独立授权、默认关闭；Passive 不主动探测 |
| T80 | P0 | DERP 限时确认、提交及故障回滚状态机 | 区分首次部署、已有服务升级、控制面 Map 发布/人工 Patch；本机关键故障立即恢复，未提交升级确认超时即回退；审批与确认绑定任务版本、摘要、目标、期限并防重放；已发布 Map 时按补偿顺序保持可用中继，无法远程恢复标记 RollbackPending；测试 Manager 失联但本机健康仍回退的场景 |
| T81 | P0 | Embedded Tailscale 入站端口转发 | 仅经用户配置在现有 `proxies[].type=tailscale` 下显式启用（`inbounds`），复用同一 `tsnet.Server` 且不增节点、不改 FlClash UI；首版仅支持 TCP 与 `tsnet` 内监听（`:<port>`），目标强制限定字面回环 IP（`127.0.0.0/8` / `::1`），显式拒绝域名、LAN/公网/CGNAT/FakeIP、`allow-lan` 及 Funnel；独立直连拨号防代理/TUN 回环；默认关闭保持 `T32` 惰性，启用时异步启动且重载零泄漏；与 `observer.enabled` 彻底解耦（`T44`）；单出站规则数与连接数有界；明确披露订阅端口暴露与 Android Doze 限制 |

### 5.7 发布范围矩阵（规范性）

| 功能域 | v1.0 / P0 | P1 或 P2 |
|---|---|---|
| 控制平面 | 官方 Tailscale，单 Tailnet；Provider 抽象 | P1 Headscale（复用 A/C）；P2 多 Tailnet |
| 客户端 | Lite、Full Linux/Docker/Windows x64、Embedded Android arm64-v8a（含可选 TCP 回环入站 `T81`）；FlClash 原 UI 不变 | P1 Embedded UDP 入站转发；其他架构按实测；独立 Android VPN P2 |
| 网络观测 | 被动/异常诊断、授权 Survey、可选重点链路低频测量、MTU/DNS 证据及覆盖率 | P1 通用 TCP/HTTP 业务探测、底层详细环境增强 |
| 通信 | A：Tailnet HTTP 默认；C：自有域名公共 CA HTTPS 可选；独立可选公网 Web 与已注册 Agent 备用遥测（HTTPS）；高风险审批 HTTPS 或本机 CLI | P1 公网告警 Webhook；官方 Tailnet HTTPS 证书集成、Observer 私有 CA 不在范围 |
| DERP | 分析、可选 Manager/Runner、官方 Map 自动条件发布或 Patch 导出、自定义端口、证书、站内健康及配额阈值告警、回滚 | P1 Headscale 管理适配；Peer Relay 仅建议 |
| 其他 | 认证、隐私、备份、兼容矩阵、签名清单、发布准入 | P1 通用告警/角色、数据导出、中英文、IPv6-only 完整覆盖、更新检查；P2 多 Tailnet |

P0 中的「可选」指功能必须随 v1.0 交付，但用户不必启用。P1 的架构预留及安全约束可以提前落实，P1 功能本身不是 v1.0 发布门槛。

---

## 6. 网络观测、诊断与统计口径

### 6.1 三层观测模型

| 层 | 可采集对象 | 禁止错误推断 |
|---|---|---|
| L1 Underlay | 接口、UDP、IPv4/IPv6、Path MTU/大包探测、NAT 映射特征、Mihomo 拨号/上游代理、DNS 解析路径、网络变化 | `dialer-proxy` 存在不代表所有 TCP/UDP 都经该代理；不能凭配置断定实际出口；小包通不代表大包不发生 MTU 黑洞 |
| L2 Tailscale Overlay | 路径、RTT、对端、流量、发现过程、DERP、Peer Relay、节点角色（Exit Node / Subnet Router）、Ephemeral 及密钥有效期 | Home DERP 不等于业务 DERP；Overlay Direct 不证明公网无代理；方向数据不可盲目对称填充 |
| L3 业务 | 获准的 TCP/HTTP 可达性、建连时间和诊断结果 | 业务建连时间不等于 Overlay RTT；不把三层延迟相减当成真实分段测量 |

### 6.2 链路状态和数据质量

Link 是 Tailnet 内源节点对目标节点的一条有方向的观测关系，不是物理专线。节点可见性受控制平面及策略限制，未授权或不可见节点不能假定可枚举。链路不要求一直活跃。

| 字段/维度 | 语义 |
|---|---|
| `selected_path` | 核心选择的候选/首选路径；不必然等于每个数据包实际路径 |
| `traffic_paths` | 指定时间窗口中确实观测到的业务/加密数据路径及字节/包计数 |
| `probe_path` | 该次具体探测所使用路径 |
| `home_derp` | 本机/对端 Home DERP 元信息，标明所属节点 |
| `actual_derp_region` | 实际可归属的中继区域；无法确定填 null |
| `path_type` | direct_ipv4 / direct_ipv6 / derp / peer_relay / mixed / unknown |
| `activity` | active / idle / negotiating / unknown |
| `reachability` | reachable / timeout / unreachable（有明确证据时）/ untested |
| `lifecycle` | running / stopped / reloading / suspended（有证据）/ suspended_suspected / unknown |
| `reporting` | healthy / unavailable / unknown |
| `node_roles` / `ephemeral` | 角色集合（exit_node、subnet_router 等，可同时存在；无角色为空集合），分别记录宣告、获准和实际使用状态；临时节点标识及 `key_expiry` 独立记录 |
| `freshness` | fresh / stale / missing |
| `source` | observed / probed / inferred / configured / unknown |
| `confidence` | high / medium / low / unknown；同时保留证据、能力及采样窗口 |

默认 freshness：连续两次计划采样缺失后进入 stale；桌面/服务器默认心跳/批上报 30 秒，90 秒无有效上报进入 reporting unavailable。Android 省电模式按协商周期动态调整（默认心跳 2–5 分钟，最长有效期由协商周期、容忍倍数及抖动上限决定）；事件快推不替代有上限的心跳。阈值可配置，失联不是 VPN 离线证据。迟到样本能修正历史，不能将过期数据覆盖为当前状态。

**非对称路径、特殊节点与多实例冲突仲裁规则：**

- **方向独立**：`A→B` 与 `B→A` 独立建模、独立统计，允许并如实展示非对称路径（如 `A→B` 直连而 `B→A` 走 DERP），禁止单侧自动对称补全。
- **多采集器仲裁（T78）**：先验证可信身份、逻辑节点、实际网络核心及会话，再排除失效/陈旧数据；按同一指标、同一方向、同一统计窗口及采集语义比较。仅在新鲜度与证据可比时，以 `Full / Embedded 核心实测 > Lite 轮询 > 远端间接推断` 为参考；不可比指标分别展示，矛盾证据标记 conflict 并保留来源。主视图不得由陈旧高优先级样本覆盖新鲜低优先级样本。重登新节点 ID 不自动合并。

- **计数器去重**：每个实际核心的计数源、启动世代、对端、方向、路径类型和统计层级具有稳定去重键；多个采集器读取同一计数源时只选一个可信连续序列计算增量，不对两套快照或重叠窗口求和。计数器重置、迁移、来源切换时建立新基线或明确缺口；无法识别同源时不得相加。
- **临时节点与密钥过期**：`ephemeral` 节点默认不纳入长期在线率/预期常驻节点覆盖率分母，不触发常规长期失联告警；其真实活跃链路、流量、事件及实际有观测的时间仍纳入对应业务统计。过期或临期 `key_expiry` 单独标记，不混同为网络中断。
- **出口与子网路由归因**：经过 Exit Node 或 Subnet Router 的业务转发在拓扑与链路详情中标注实际 Overlay 承载体（`本机 ↔ 出口/子网节点`）及是否正在承担出口角色。

### 6.3 数据来源与能力降级

| 数据源 | 采集内容 | 要求 |
|---|---|---|
| LocalAPI / `tailscale status --json` | 可见节点、活动及当前端点、计数等 | 版本适配；Relay 字段有值不能单独证明走 DERP |
| 原生 metrics | 节点级路径流量、Home DERP、健康 | 不冒充逐链路流量；计数器重置正确处理 |
| IPN/网络事件 | 登录、生命周期、网络/状态变化 | 不直接上传完整配置或日志 |
| 增强核心 Magicsock/DERP/Peer Relay 适配 | 选路、实际收发、对端、发现、中继事件 | 最小钩子；使用实际可获得的证据，不修改决策算法 |
| Mihomo Adapter | 出站实例、拨号事件、上游选择、网络错误 | 记录实际观测与配置，分别声明能力 |
| 主动 Tailscale Ping / TSMP | 探测路径、RTT、响应/超时 | 标记类型及主动诊断，不混入被动样本 |
| Netcheck | UDP、映射特征、区域延迟 | 仅授权的主动诊断；适配版本、网络命名空间与可能产生的端口映射 |
| TCP/HTTP | 业务可达性与建连指标 | 授权目标/端口、并发与响应大小受限 |

Lite 首选现有本地接口，权限不足应降级或解释；不得默认启用公网/远端调试接口。Full 和 Embedded 通过核心补丁实现深度观测，其能力须经过测试。没有 Agent 的节点只能从其他节点已有状态或获准探测获得间接证据；如果 A、B 两侧均无有效观测，不可由第三台设备重建 A↔B 实际路径。

### 6.4 核心事件

事件协议至少定义：`path.selected`、`path.changed`、`path.degraded`、`path.recovered`、`endpoint.changed`、`discovery.started`、`discovery.result`、`derp.connected`、`derp.disconnected`、`network.changed`、`proxy.changed`、`instance.reloaded`、`probe.completed`、`agent.offline`（仅采集器失联语义）、`telemetry.dropped`。

事件包含发生时间、来源节点、目标（适用时）、实例/会话、序号、事件类别、前后状态、原因代码、证据及关联 ID。无法证实原因时 `reason_code=unknown`。首次协商短时 DERP、已建立直连退化、实际流量混合、中继长时间维持须区分。采样型客户端的事件须标注轮询误差，不能承诺捕获短于采样间隔的变化。

### 6.5 调度默认值

| 任务 | 默认 |
|---|---|
| 内部事件 | 实时非阻塞入队，有界 |
| 状态采集 | 10 秒；活跃链路增量上报 |
| 关键事件即时上报 | 路径退化、路径变更、故障等事件 1–3 秒防抖后优先批量推送（支持 ≤ 30 秒看板更新 SLA） |
| 流量计数快照 | 30 秒 |
| 稳态上报 / 心跳 | 30 秒，可随机抖动及批量压缩（未发生关键变化时按此周期汇总） |
| 移动端省电自适应 | Android 熄屏或无活跃流量时将心跳拉长至 2–5 分钟；关键事件仍可快推，但不可取消有上限的心跳；系统休眠/强杀导致的缺口标记未知；可通过用户选择的订阅或普通内核配置关闭省电策略 |
| 常规 Ping | 默认不启用周期探测；用户授权的重点链路低频测量仅在 Adaptive 的可选策略下启用，与异常探测分别计数 |
| Netcheck | 用户授权初始化、网络变化或异常触发；严格被动时关闭 |
| 主动异常诊断 | 触发后短时运行；本地开关可否决 Server 请求 |
| 业务探测 | 明确选择目标并授权，P1 |

#### 6.5.1 采集模式与专项测量（T79）

| 模式 | 行为 | 默认 |
|---|---|---|
| Passive | 仅观察现有核心数据，不主动执行 Ping/Netcheck/候选探测；遥测通信本身可能影响路径 | 可选择 |
| Adaptive | 被动采集，异常事件触发有限诊断；允许用户额外授权重点链路低频测量 | 默认；周期测量默认关闭 |
| Survey | 用户显式启动的临时候选区域/基线测量；完成或到期后恢复原模式 | 默认关闭，不由计划创建隐式启动 |

每类探测分别记录授权、触发原因、目标白名单、数据来源、类型、路径、采样窗口、预算及取消状态。候选区域目标仅来自真实控制平面 DERP Map 或本地管理员显式登记且获准的候选 VPS，禁止把 Server 任意 URL/地址下发解释为授权，限制解析结果和重定向；对私有/回环/链路本地等地址按明确授权边界拒绝越权。允许本地禁用所有主动诊断；禁用优先于远端策略。Passive 下若核心没有被动 RTT 或丢包样本则显示 N/A，不补齐曲线。不能从遥测流量或历史路径自动推断连续 RTT。Survey 默认单节点至多 2 个并发任务、每任务至多 10 分钟、候选每种协议至多 3 次请求、每任务总请求上限 30（与全局预算共同生效）；具体限额由 Phase 0 验证后冻结。用户开启重点链路低频测量时初始建议每 5 分钟最多 1 次/链路，仍受总预算限制；界面明确探测可能维持 NAT 或改变路径。

Path MTU 与 DNS 诊断必须声明适用层级、实际探测方法、包大小、DF/分片能力（如适用）、解析器及地址族；不把普通小包 Ping 当作 MTU 测量，不支持时明确降级。不得通过自动修改 MTU、DNS 或强制中断业务来制造诊断结果。

建议的默认异常阈值：已知活跃直连退化为持续 DERP 达 30 秒，或同类可用 RTT 样本连续 3 次超过基线 P95 的 2 倍且至少 100 ms；无足够样本不启用延迟规则。首次协商、Idle 和仅 Home DERP 变化不触发退化告警。阈值可配置。

建议默认每节点同时至多 2 个主动诊断任务、同链路 5 分钟冷却、单次最多 3 次 Ping（单次超时 3 秒）、每节点每小时最多 12 次诊断会话；Netcheck 另设每节点 15 分钟冷却。手动诊断仍受绝对预算、权限、超时限制。实际限额通过 Phase 0 调优并文档化，禁止无上限扫描。

### 6.6 统计口径

- DERP 时间占比 = 已确认 DERP 独占活跃时长 / 所有已知路径活跃时长；Mixed 单列，或明确注明采用的分摊方法，默认不对 Mixed 猜测时长。
- 直连时间占比使用同一分母，IPv4/IPv6 可分别展示。Idle、未知、失联不放入已知活跃分母。
- DERP 流量占比 = DERP 统计字节 / 同层级、同方向、同窗口已知总字节；明确统计点、是否包含控制/探测流量、数据层级和完整性。双端收发计数不得直接相加为唯一业务流量。
- 24 小时页面同时显示各类时长、24 小时完整覆盖率、活跃路径已知比例，数据不足时展示 `N/A` 而不是 0% 或 100%。采样间隔只有在观测连续且未超过有效期时才近似累计。
- P50/P95/P99 只从成功、同类型、同方向的 RTT 样本计算，展示样本数、时间范围与路径类型；不将超时伪装成固定 RTT，不将不同探测协议直接合并。
- 抖动默认定义为同类相邻有效 RTT 的绝对差均值，可展示 P95；不是单向延迟抖动。A→B 和 B→A 的 RTT 都是往返测量，不是单向时延。
- 探测丢包率 = 已发送且有效的超时探测 / 已发送且有效的探测；未执行、取消、无权限不计为丢包。原生 ACL 丢弃、设备计数器与真实端到端业务丢包必须分开。
- 恢复耗时从已确认退化到恢复观测，附时间精度；缺失区间不能伪造持续时间。
- Server/Manager 专用监控链路默认与业务总览分开；无法从加密计数器分离某条链路上的遥测字节时，须注明包含遥测。不得声称被动模式绝对不影响 NAT 映射或路径保持。

示例：24h 中直连 12h、DERP 3h、Peer Relay 1h、空闲 6h、未知 2h，则 DERP 活跃时间占比为 3/16=18.75%，完整覆盖率为 22/24≈91.67%。不能将其解释为全天 18.75% 或流量占比。

### 6.7 可解释诊断规则

| 规则 | 观测条件 | 可能原因 / 下一步 |
|---|---|---|
| R01 | 单节点多对端同时退化 | 本机网络/UDP/代理问题；比较其他节点、接口变化 |
| R02 | 单链路反复退化 | 双端 NAT 组合、特定路由或策略；双端取证 |
| R03 | UDP 探测不可用 + 直连失败 | UDP 受限；核查探测环境和底层代理 |
| R04 | IPv6 可用性变化 + IPv6 路径丢失 | IPv6 通路变化；不能仅凭地址消失证明根因 |
| R05 | 同区域多链路 RTT 升高 | DERP 或共同公网线路异常；跨节点对照 |
| R06 | 实际代理切换与退化关联 | Underlay 异常候选；检查代理状态及 UDP |
| R07 | DISCO 响应但 TSMP 失败 | 加密数据通路/策略异常候选 |
| R08 | Overlay 正常但业务失败 | 应用服务、访问策略或防火墙候选 |
| R09 | 移动实例失联且有后台证据 | 疑似休眠/系统限制；无证据则未知 |
| R10 | 远端仍可达但 Agent 无上报 | 采集器或上报通道异常候选 |
| R11 | 多点检测同一 DERP 失败 | 中继故障候选；对比区域、网络和验证服务 |
| R12 | 部署后 RTT/可达率下降 | 路径选择、候选线路或中继容量不符预期 |
| R13 | 小包 Ping 正常但大包探测/业务传输超时或骤降 | Path MTU 黑洞或嵌套隧道（如代理+WireGuard）分片丢包；建议下调 MTU 或核查代理链路 |
| R14 | Overlay 可达但域名/业务访问异常且存在 FakeIP/DNS 分流拦截 | MagicDNS / Split DNS 与 Mihomo DNS/FakeIP 冲突；建议核查 DNS 接管顺序与例外规则 |
| R15 | 控制平面显示密钥过期或节点为 Ephemeral 下线 | 节点 Key Expiry 到期或临时节点正常销毁；提醒重新认证或剔除常规告警，不误判为线路故障 |

诊断结果必须包含规则版本、时间窗、受影响节点/链路、证据引用、反证或缺失数据、置信度、建议操作。若存在时钟偏差超限告警，跨节点关联规则须自动下调置信度并标注时间同步提示。无证据时输出未知或待确认，不自动修改 VPN；首版不依赖外部 AI。

---

## 7. 客户端与控制平面

### 7.1 三种接入方式与能力矩阵

| 能力 | Lite | Full | Embedded | 无 Agent 节点 |
|---|---|---|---|---|
| 自身注册为新 Tailnet 节点 | 否，复用已有 | 是或迁移 | 复用已有出站身份 | 否 |
| 系统级 VPN/TUN | 依赖已有客户端 | 支持 | 依赖 FlClash 原 TUN 与分流 | 不涉及 |
| 可见节点及已知路径 | 支持 | 支持 | 支持 | 单侧间接 |
| 路径切换历史 | 轮询及可用事件 | 核心事件目标 | 核心事件目标 | 单侧间接 |
| 逐对端逐路径计数 | 原生接口受限 | 核心补丁目标 | 核心补丁目标 | 无 |
| 主动 RTT/Netcheck | 视权限和版本 | 授权后支持 | 视实例能力和版本 | 只能被其他节点探测 |
| 代理底层诊断 | 无 | 原生网络 | 可观测的上游拨号与代理 | 无 |
| 移动端生命周期 | 受限 | Android Full 按系统 VPN 生命周期核验 | 视宿主可提供事件 | 仅推断 |
| 官方 Tailscale / Headscale | 官方 v1.0 兼容；Headscale P1 | 官方 v1.0 兼容；Headscale P1 | 官方 v1.0 兼容；Headscale P1 | 不要求修改 |

表中的核心补丁能力是发布目标，不能据此认为上游公开接口已提供所有指标。

### 7.2 Agent Lite

支持 Linux、Docker 及 Windows 上的已有 Tailscale。Go LocalAPI 为主要适配方式，必要时使用受限 CLI；避免依赖日志字符串。不得暴露 LocalAPI、自动启用远端 webclient、持有管理员控制平面写入密钥或使用 privileged 容器。Unix Socket 的只读挂载不等于 API 只读，须验证访问者身份、接口权限及最小调用面。

Docker 场景必须检测 Socket 对应的实际网络实例和 Tailnet 路由；共享 Socket 并不意味着共享网络命名空间或获得 Tailnet 数据通路。默认情况下，若无法验证上报确实使用指定 Tailnet，则拒绝上报并提示配置，不擅自回退公网；仅在已完成可信绑定、Server 和 Agent 双方启用备用遥测且符合网络不可达条件时，才按 8.1.1 上报；不把身份验证失败当作网络不可达。

### 7.3 Agent Full

完整 VPN 功能继承经验证的官方 Tailscale 开源核心，支持原版兼容的登录、持久化身份、系统网络、MagicDNS、IPv4/IPv6、Exit Node 使用/发布、Subnet Router、DERP/Peer Relay 等；控制平面不支持的功能必须禁用或明确降级。

网络核心、CLI、监控 SDK 可以位于一个安装包中的多个进程。系统 VPN 需要适当的管理员权限、TUN/驱动和服务安装；不得将 T7 误解为完整 VPN 不需要权限。监控进程尽可能与高权限网络服务隔离，内部接口仅暴露监控需要的信息。

升级/迁移：用户有明确的本地操作或安装授权；备份旧状态、停止旧服务、核对版本和状态加密格式、启动新客户端、核对节点稳定身份和原有业务；失败停止新服务并恢复旧服务。禁止两个核心并发写同一状态目录。远程主机迁移应提前准备独立登录/控制台或其他恢复路径。节点重登可能获得新身份，历史可由用户确认关联，但不得强行合并。

### 7.4 Windows 完整客户端

- 独立安装包（应用层可未签名，提供 SHA-256、独立签名发布清单、可信验证公钥及构建溯源，说明 SmartScreen 提示；网络驱动复用经核对的上游签名 `wintun.dll`），包含网络服务、CLI、GUI、监控模块及卸载程序；不得要求关闭 Windows 安全防护。
- 支持登录/退出、连接/断开、MagicDNS、Exit Node 与其他上游已验证的本地设置；控制服务器选择仅预留扩展入口，v1.0 只正式支持官方 Tailscale，不以入口存在宣称 Headscale 兼容。远程 Server 不可代用户修改。
- 支持托盘、普通用户 UI、开机运行和受支持的无人值守模式；明确权限提示，IPC 必须验证调用者。
- 显示本机节点状态、当前可观测链路、监控注册状态、诊断入口、日志脱敏及升级状态；完整全局视图仍由 Web 提供。
- 正式发布验证 Windows 10/11 x64，ARM64 目标为可构建并在实机及驱动验证后发布。
- 2026-12-20 补充 D03、T28。Windows Full 同时面向 Windows Server 2022 和 2025 x64 桌面体验版的独立服务器和成员服务器。每个版本分别记录 G04、AT11、AT12 的安装、驱动、迁移恢复和远程访问结果。保留 Windows 10/11 x64 原发布基线，隔离检查不能替代实机验收。Server Core 与域控制器不在本次范围内。
- 2026-12-22 负责人补充 D03、T18、T28、T40。Windows Full 桌面应展示当前本机可观测的通信对端、路径证据、活跃状态与收发情况，支持折叠导航和无干扰刷新。按 [ADR-0061](docs/adr/0061-windows-connections-and-sharing.md) 将以下三项纳入后续客户端开发和独立验收，原安装包不据此追加能力声明。
- 不能承诺替代闭源官方 GUI 的全部细节。与官方 Windows 客户端的明确能力对照如下。

| 特性 / 能力 | v1.0 Windows Full 支持情况 | 说明 |
|---|---|---|
| 系统级 VPN / Wintun / 服务自启 / 托盘 | 支持 | 复用上游开源核心与官方签名 `wintun.dll` |
| MagicDNS / Exit Node 使用与发布 / Subnet 访问 | 支持 | 按上游开源 core 能力提供 |
| 本地设置 / 日志脱敏 / 监控开关与诊断 | 支持 | 提供原生增强与监控状态展示 |
| 无人值守模式（Unattended） | 支持 | 依赖系统服务权限正确配置 |
| WSL2 互通 | 兼容验证项 | 纳入 Windows 兼容性矩阵实机验证与标注 |
| Tailscale SSH 服务端 | 不支持 | 首版不纳入支持范围 |
| Taildrop 文件收发 | 后续客户端扩展，单独验收 | 当前用户显式选择自有设备和文件，接收需安全保存，不自动接收或覆盖 |
| Taildrive 目录共享 | 后续客户端扩展，单独验收 | 查询、显式创建与撤销本机共享，遵守现有策略，不自动授权 |
| Tailscale 账号切换 | 后续客户端扩展，单独验收 | 仅同一 Windows 用户已登录的账号，停旧采集、复核新身份，不转交凭据或待发数据 |
| Fast User Switching（多 Windows 账户快切） | 不支持 | 仅支持单机服务级/当前用户正常使用模型 |
| 商业 EV 代码签名证书 | 首版不要求 | 应用层允许未签名；SHA-256 加独立签名发布清单；驱动层复用合规的上游签名 Wintun |
| Windows ARM64 正式发布 | 暂定（仅构建验证） | 视实机驱动及测试结果决定是否纳入正式支持 |

### 7.5 Mihomo / FlClash Embedded

必须复用每个 Tailscale 出站实际持有的 tsnet 实例及生命周期，不启动第二套 VPN、不额外注册监控节点。共享相同实际 tsnet 身份的出站可关联为多个配置对象，但不能虚构多个 Node。

Mihomo 可能使用独立的 Tailscale 分支和自定义底层拨号器。Full 继续跟随官方上游，Embedded 跟随 Mihomo 已固定依赖；分别维护最小观测补丁，共用 Observer SDK 和版本化协议。不得为了统一依赖而强行替换 Mihomo 的网络适配逻辑。

允许修改范围：Tailscale 出站 Adapter、观测钩子、经 [ADR-0002](docs/adr/0002-tailscale-inbound-forwarding.md) 授权的 Tailscale TCP 回环入站转发（`T81`）、订阅/普通配置解析、必要的生命周期连接与构建脚本。禁止改变原代理协议、DNS、分流规则、TUN、NAT 穿透或 DERP 选择算法；若发现上游网络缺陷，优先跟随上游修复，另以 ADR 审核必要补丁。

上报必须优先使用被观测出站自身的 `tsnet` Dial（或经验证的等价内部通道），不能交给任意代理组。默认不落到公网；仅在 Server 和已注册 Agent 双方显式启用备用遥测，并在有效客户端配置中指定经绑定验证的认证公网地址时，允许因 Tailnet 网络不可达按 8.1.1 回退；TLS/认证/授权失败不回退。不得额外启用或延长本来未启动的出站来满足遥测；若用户授权启动实例，明确这是有网络副作用的操作。正常运行中上报会产生 Tailnet 流量，需记录影响。 SDK 应共用同一 HTTP Client/上报协议，通过有效配置中 Server URL 的 `http` / `https` scheme 选择 A/C；拨号与 TLS 分离，HTTP 也必须使用经过验证的原出站 tsnet 通道，不得使用普通系统默认网络或代理组回退。

Observer 与可选 Tailscale 入站配置（拟议概念字段；允许直接写入用户信任的 Mihomo 订阅或普通配置，只由内核解析，不新增 FlClash UI）：

```yaml
# 未来增强内核的示例，不是原版 Mihomo 已支持的字段。
# 每个需要监控或反连的 tailscale 出站配置对应的 Observer 与可选 Inbounds 参数。
proxies:
  - name: Tailscale
    type: tailscale
    hostname: mihomo-1
    auth-key: "<tailscale-auth-key>"  # 既有上游组网凭据，与 Observer 无关
    udp: true
    observer:
      enabled: true                # 未配置 observer 或未显式启用时默认关闭
      server: http://100.100.10.20:8080
      server_node_id: "<stable-server-node-id>"
      server_tailnet_ip: ""         # C 可选实际 Tailnet IPv4/IPv6；空则正常解析
      token: "<observer-agent-token>" # 独立、可撤销，私有订阅可直接配置
      mode: adaptive
      transport: tailnet
      public_fallback_enabled: false
      public_fallback_url: ""       # 可选独立 HTTPS 遥测入口，须与 Server 授权绑定
      mobile_battery_adaptive: true
    inbounds:                      # 可选（T81）：默认空（关闭）；启用时复用同一 tsnet.Server
      - name: local-http
        network: tcp               # v1.0 仅支持 tcp
        listen: ":8080"            # 仅在 tsnet 接口监听，不占用宿主物理端口；严禁 funnel/allow-lan
        target: "127.0.0.1:8080"   # 强制限定为字面回环 IP（127.0.0.0/8 或 ::1）
        max-connections: 64        # 可选上限 512
        idle-timeout: 300          # 可选空闲超时（秒），上限 3600
```

方案 C 使用同一结构，将 `server` 改为 `https://observer.example.com`，可选 `server_tailnet_ip: 100.100.10.20` 或实际 Tailnet IPv6 地址。保持 `transport: tailnet`，SDK 通过当前出站的专用 Dialer 连接经验证的节点；保留原 URL 的 HTTP Host、TLS SNI、证书域名校验及端口。A 的 IP URL 与显式 IP 如同时配置必须一致；C 不自动降级 A。示例字段、路径和占位符均为拟议接口，最终以 PROTOCOL/ARCHITECTURE 中的 schema 为准；多出站应分别配置身份与凭据，共享实际 tsnet 实例时去重观测，不额外入网。

**Tailscale 入站端口转发边界（D07/T81，ADR-0002）：** 若在 `proxies[].type=tailscale` 下配置非空 `inbounds`，仅复用同一出站持有的 `tsnet.Server`（调用 `Listen("tcp", ":<port>")`），严禁新建第二个 VPN/节点；目标强制限定为 `<literal-loopback-ip>:<port>`（`127.0.0.0/8` 或 `::1`），明确拒绝任何域名（含 `localhost`，防 DNS Rebinding / FakeIP）、LAN 私网、CGNAT、FakeIP 与公网 IP，且显式拒绝 `allow-lan: true` 与 `funnel: true`（严禁 Tailscale Funnel 公网暴露）。转发到本机回环时必须使用独立直连 `net.Dialer`，禁止走代理组或 Android TUN，避免递归回环；配置加载阶段当 `inbounds` 非空时以异步不阻塞方式启动 `tsnet.Server`（未配置时保持 `T32` 惰性不唤醒），并与 `observer.enabled` 彻底解耦（关闭监控绝不中断既有入站转发，`T44`）。同时明确披露：信任订阅携带 `inbounds` 时即可暴露声明的本机回环端口，严禁使用不可信/公开订阅并应配合 Tailscale ACL 限制访问源；Android 熄屏/Doze 保活受系统省电策略约束，不承诺替代常驻服务器。

**直接接入为默认推荐流程：** 用户在 Server 生成针对具体 Agent/Node/Instance 的独立可撤销 `token`，把 Server URL、预期 `server_node_id` 与 token 写入自己维护的私有订阅（或普通配置），使用现有 FlClash 订阅更新/导入机制即可。初始节点绑定仍仅经已验证 Tailnet 完成（8.2）；不能将 Tailscale Auth Key 作为 Observer Token，不能把同一 Agent Token 用于不同节点/实例冒用身份。可选采用 `bootstrap_token`（替代 `token`）进行短效一次性引导，注册后内核将长期机器凭据持久化于应用自己的私有安全目录。可选 `token_ref` 仅用于已有安全凭据引用的场景，不要求用户手动写入 Android 私有目录。三种凭据输入必须语义互斥，缺失或配置冲突给出脱敏诊断；已消费的引导 Token 不再发起注册。不得因初次注册或监控启用而新增 UI、第二 VPN 或额外 Tailnet 节点。

**订阅信任边界（D07/T73）：** 用户接受并使用的订阅即配置输入，允许携带完整 `observer` 字段与可选受限回环 `inbounds` 规则，允许更新其启用状态、地址、节点 ID、认证参数、可选备用上报及回环端口映射配置。不再要求远程订阅与本地 Override 物理隔离，也不要求 Dart/FFI 传递来源标签或 Go 判断字段来源。普通本地配置同样支持。必须在部署文档明确：订阅提供方、订阅存储端及其分发链路可接触其中的明文密钥并控制所声明的入站回环映射；恶意或被篡改的订阅可以改变监控或暴露本机回环端口行为，不能宣称内核能防止所有此类攻击。推荐使用自行控制的私有订阅、受信 HTTPS 分发、按实例签发最小权限 Token 并结合 Tailscale ACL 限制入站访问，禁止将含有效凭据的订阅公开分享。使用公开/陌生订阅时不应放入真实凭据或 `inbounds`。默认无配置时监控与入站均关闭；合法订阅显式启用视为配置授权，不另设本地许可步骤。

**凭据与重载保护：** 配置参数可随订阅更新，移除 `observer` 或 `enabled: false` 时停止该采集器（但不得中断同出站仍启用的 `inbounds` 转发）；移除 `inbounds` 时同步关闭所有入站 `net.Listener` 与活跃转发连接。变更目标 URL/预期节点身份/Tailnet/实例或公网备用目的时须停止旧连接、重新验证、按目标绑定隔离凭据与队列；已缓存机器凭据或旧 Server 的遥测不得自动发送到新 Server。新目标需使用新目标签发且匹配的凭据或重新注册；同一已验证 Server 的 A/C 切换按明确配置和身份验证处理，禁止静默降级。公网备用 URL 必须由首次 Tailnet 绑定时的 Server 授权验证，不因仅有订阅开关或换 URL 就取得公网权限；已注册、双方授权和 8.1.1 的回退条件不变。内核不能保证保护用户主动在恶意订阅中写入并共享的密钥；但必须避免自身泄漏、日志打印、无关诊断导出、跨目标自动复用和未经验证的凭据传输。一次性引导消费与长期凭据保存之间的崩溃窗口需可安全恢复或要求重新授权；已失效引导 Token 即使残留在原订阅/历史备份也不得重放。建议用户移除已消费 Token，不强行回写或篡改远程订阅源。

FlClash 的 Flutter UI 保持原样；仅允许内核解析、最小非 UI 配置传递/构建适配及使用应用自身私有目录保存必要状态。普通用户不需要 root、手动访问私有目录或安装新 CA。G03 必须在 Android 实机上使用固定上游版本，验证订阅字段能进入内核、直接 Token 与可选引导注册、配置更新启停/换目标、凭据脱敏和生命周期；若原订阅解析会丢弃字段，先做最小非 UI 适配，不得擅自新增设置页。部署文档提供订阅配置、关闭、更新/撤销 Token 及查询状态（现有脱敏日志/Server/可用自检）的操作方式。

Android 须适配原宿主的 Socket 保护与网络生命周期（含熄屏/Doze 自适应降频上报）；配置重载、代理停止、网络切换时取消任务并释放旧资源；强杀、休眠时不保证发送最后状态。监控队列应在允许的应用数据目录有界持久化；系统休眠/权限收回可能造成不可恢复缺口。

v1.0 面向官方 Tailscale，Android SDK 默认采用方案 A（Tailnet HTTP），可选方案 C（自有域名 HTTPS）。A 无应用层证书；C 使用系统/Go 公共可信根验证服务端证书链及完整域名，无需安装额外 CA，也无需为手机申请服务证书。Tailscale 的加入、节点间 WireGuard 加密及 DERP 传输不依赖 Observer HTTPS；C 只是额外应用层 TLS。C 的公共 CA 证书申请前提示自有域名 CT 公开风险（见 8.2.1）。增强 APK 使用独立 Release Keystore；未经原 FlClash 签名授权不能保证覆盖安装或读取原应用私有状态，允许原有配置导出/导入并重新登录。用户必须知道同一时刻通常只能启用一个系统 VPN。

### 7.6 控制平面 Provider

统一只读能力接口与独立写入接口，具体 API 由后续架构文档定义：

- 只读：控制平面类型、版本/能力、可见节点、可获得 DERP Map；本地数据足够时不要求管理员 API Key。
- 写入：仅 Manager 可用的 DERP 计划快照、校验、应用、核对、回滚；不同 Provider 不共享密钥或隐式写权限。

| 项目 | Tailscale 官方（v1.0） | Headscale（P1 规划，v1.0 仅预留接口） |
|---|---|---|
| 客户端加入 | 登录 / Auth Key / OAuth Client | 自定义控制 URL / 登录 / Preauth Key |
| 节点发现 | LocalAPI，授权后可选官方 API | LocalAPI，授权后可选 Headscale API |
| DERP Map 管理 | 经授权的 Tailnet Policy `derpMap`（优先 OAuth Client，保留 HuJSON 注释，支持 Patch 导出） | 受支持版本的 `derp.paths` / 配置或等价机制 |
| 独立 derper 成员校验 | 同机 Runner 托管的 `tailscaled` + `--verify-clients`（推荐 Tag 防过期） | Headscale `/verify` 或适用的受支持机制 |
| Observer 应用通信 | A：Tailnet HTTP；C：自有域名公共 CA HTTPS；不依赖官方 HTTPS Certificates/MagicDNS | 复用 A/C；控制平面 HTTPS 信任遵循经验证的上游能力，Observer 不新增私有 CA 功能 |
| ACL/Grants/Peer Relay | 按选定上游能力 | 版本探测；不能假定全部与官方等价 |

首版不实现自有控制平面，且仅正式支持官方 Tailscale；Observer 不要求开启 MagicDNS 或官方 HTTPS Certificates。Headscale P1 复用同一 A/C 应用通信架构，独立完成控制平面、客户端兼容及 DERP 管理适配，不将 Observer 私有 CA 作为 P1 功能。Server 绑定单一控制平面和 Tailnet；不得只根据 `100.64.0.0/10`、域名相同或自报 Tailnet 名称认定身份。使用注册授权、控制平面实例标识、稳定节点 ID、应用层凭据和可验证的 Tailnet 来源组合绑定；不同版本身份识别方式由 Provider 验证。

---

## 8. 通信、数据与安全

### 8.1 网络通信矩阵

| 来源 → 目标 | 通道 | 限制 |
|---|---|---|
| 浏览器/CLI → Server | A：Tailnet HTTP（默认）；C：Tailnet 自有域名 HTTPS（可选）；独立可选公网 Web HTTPS | A 仅经 Tailnet 私有入口访问，明确 HTTP 安全上下文限制；C 严格校验；公网 Web 默认关闭、强认证及限速，不开放初始化、机器注册或管理执行接口 |
| Agent Lite/Full → Server | A/C（指定 Tailnet 系统网络）/ 独立可选公网遥测 HTTPS | 实际 Tailnet 路由、对端身份与已绑定机器凭据；双方授权后仅网络不可达触发公网备用；不向公网请求策略或诊断任务 |
| Embedded → Server | A/C（现有 tsnet Dial）/ 独立可选公网遥测 HTTPS | 同实例身份；信任用户采用的订阅/普通配置；验证 Server 节点与凭据绑定；C 严格 TLS；备用拨号不依赖故障 Tailnet，不发生 VPN/TUN 递归 |
| Server → 外部告警接收端（P1） | 管理员显式配置的公网 Webhook HTTPS | 仅单向出站推送脱敏告警摘要，强制防 SSRF 校验 |
| Server → Manager | 经验证的 Tailnet 认证 API（HTTP 或自有域名 HTTPS） | 独立机器身份，仅计划提交/状态读取，不具备审批权；不得通过 Origin 转发 |
| DERP 管理员 → Manager | 独立 Tailnet 自有域名公共 CA HTTPS 审批页 / 本机授权 CLI | 默认无 HTTPS 证书时仅 CLI；禁止明文 Web 审批、公开访问或 Cloudflare Tunnel；操作与计划版本绑定 |
| Manager ↔ Runner | 经验证的 Tailnet 认证通道（HTTP 或自有域名 HTTPS） | 独立机器身份，任务及确认绑定授权、摘要、版本与期限；严禁公网；优先 Runner 拉取，结果幂等 |
| Manager → 控制平面 | 受授权官方 Tailscale API（优先 OAuth Client） | 仅必要 DERP 变更；官方 API 位于公网，Headscale 适配于 P1 支持 |
| derper → 成员验证端 | 同机 Runner 托管 `tailscaled` Unix Socket | 同机本地校验，默认 fail-closed |
| 客户端 ↔ derper | Underlay 公开中继网络（自定义端口 + TLS） | DERP/STUN 数据平面，不走 Cloudflare Tunnel；不是 Observer 管理 API |
| Agent → 候选区域 | 受限网络诊断 | 仅授权的 DERP/STUN/TCP/TLS/MTU 探测，不承载遥测上报 |

D06 约束 Observer 的业务通信：默认仅 Tailnet；Server 的公网 Web、已注册 Agent 备用遥测、P1 公网 Webhook 分别启用。Manager/Runner 严禁公网监听或 Tunnel 暴露。上游控制服务、DERP 数据平面、制品下载、ACME 等必要通信不属于 Observer 遥测备用。项目默认不向维护者或第三方发送遥测；用户主动配置 Tunnel 或 Webhook 后，相关数据会经过对应第三方基础设施，应在启用前披露处理边界（8.3）。

原生 Linux Server 首次初始化优先复用经核验的宿主 Tailscale。宿主模式将私有监听同时锁定到系统 Tailscale 网卡及本机精确的 Tailnet 地址，通过本机受限适配器逐次核验本机和对端。未发现宿主客户端、服务、状态目录、套接字或网卡时可自动选择独立模式。已准备但尚未启动的 Full 仍按宿主处理，检测异常不得悄悄更换身份。独立模式内嵌 `tsnet.Server` 并持久化节点身份，无系统 TUN 或宿主 Tailscale 依赖，使用 `tsnet.Listen`。已有实例保留原选择，显式切换时隔离两套身份、账号、授权和历史，未就绪须可恢复。两者均默认使用 A 的 Tailnet HTTP。C 在私有 Listener 上封装 TLS 并加载公共 CA 证书，不调用 Tailscale 自动证书申请接口。独立入网通过本机可信终端引导审批，无公开初始化网页，无公网应用端口映射，不需要 MagicDNS。

#### 8.1.1 独立 Tunnel Origin 与接口隔离（T76）

```mermaid
flowchart LR
    T[Tailnet 节点] --> TL[宿主或独立节点的 Tailnet HTTP / 自有域名 HTTPS]
    W[公网 Web 浏览器] --> CF[Cloudflare HTTPS]
    A[已注册 Agent 备用上报] --> CF
    CF --> C[cloudflared]
    C -->|独立内部网络 / 受控本地地址| O[可选 Origin Listener]
    TL --> S[Observer Server]
    O -->|按已授权路由过滤| S
    S -->|只读状态 / 提交计划：Tailnet| M[私有 DERP Manager]
```

- 不能假定 cloudflared 可直接访问 tsnet 用户态监听。Origin 为独立可选的普通本地 HTTP(S) Listener，限定隔离容器网络或等价的仅本机受控通道；默认不启动，不映射宿主公网端口。仅 cloudflared 获准访问 Origin，需采用专用接口/本地地址绑定、隔离网络与来源认证等经验证的机制，禁止监听其他容器网络的通用地址后仅依赖路由约定；Server 的 Tailnet Listener 与 Origin 分别注册路由及鉴权中间件。Origin 不能成为无认证后门；若使用 HTTPS，必须校验证书与 SNI，不设置 `noTLSVerify`。仅允许经明确威胁建模的同机隔离网络使用本地 HTTP；否则采用可信 TLS。不得把 Manager/Runner 加入 Tunnel Origin 网络。
- 公网 Web 与公网备用遥测应优先使用不同主机名及严格隔离的路由/监听器；启动前分别授权，关闭时撤销对应路由并拒绝直接访问。Web 可访问获准的监控页面、查询与计划草拟/状态；修改凭据、身份绑定、初始设置、远程探测、改变监控安全策略等敏感管理动作仅限 Tailnet 可信入口。Manager 高风险审批永远使用独立 Tailnet 自有域名公共 CA HTTPS Listener 或本机 CLI，不通过公网 Server 代理。
- 备用遥测仅允许已完成 Tailnet 身份绑定的 Agent 向专用上报路由提交有界批次，返回必要 ACK；不开放注册、凭据签发/轮换、策略拉取、诊断命令或通用查询。公网 Web 用户会话不能充当 Agent Token。两个入口均关闭时不得启动 Origin。防爆破、会话/CSRF、请求体/解压限额、反滥用限流分别适用。
- 不信任公网 `X-Forwarded-For`、`Host`、`X-Forwarded-*` 或伪造 Cloudflare 头作为 Tailnet 身份；仅可信代理链可提供日志辅助，身份由应用认证决定。Host 白名单、源站访问控制及代理头清理必须测试。
- 公网回退必须由 Server 和 Agent 有效配置分别启用（Embedded 可由用户信任的订阅设置）；仅对经有限重试确认的 Tailnet DNS/路由/连接网络不可达生效。TLS/证书/主机名校验失败、认证失败、403、限流或明确拒绝不回退；非网络错误遵循对应退避/修复流程。备用目的地址由有效客户端配置提供，并须匹配经已验证 Tailnet 绑定获得的 Server 授权；不跟随跨域重定向或 Server 远程采集策略改变，订阅修改目标后须重新验证与授权，不能自动复用旧备用凭据；Tailnet 恢复后优先切回。上报幂等且无双重计数，记录回退原因、时间、通道与恢复。Android 使用经验证的宿主保护拨号/独立底层路由，不能递归进入故障出站；无安全可用拨号时缓存，禁止强行开启第二 VPN。
- Webhook 属 P1，仅单向推送脱敏摘要；独立授权和地址白名单，限制重定向、DNS 重绑定、私网/环回/链路本地及云元数据地址，限制请求大小、速率和超时。

#### 8.1.2 Tailnet 私有入口通信模式（D06 / T54）

| 项目 | A：Tailnet HTTP（P0，默认） | C：自有域名 HTTPS（P0，可选） |
|---|---|---|
| URL 示例 | `http://100.100.10.20:8080` | `https://observer.example.com` |
| 网络 | 指定 Tailnet 身份/私有通道 | 同一 Tailnet 私有通道 |
| 加密 | Tailscale/WireGuard 端到端；无应用层 TLS | WireGuard + 应用层 TLS |
| 地址 | Tailnet IP，默认不依赖 DNS | 用户自有域名解析至目标 Tailnet IP，或选填 `server_tailnet_ip` 专用直拨 |
| 证书 | 不需要 | 公共 CA 完整证书链及私钥 |
| 官方 HTTPS Certificates / MagicDNS | 均不要求 | 均不要求 |
| Android 系统 CA / FlClash UI | 无需修改 | 无需修改 |
| 公网 Web/API 端口 | 不开放 | 不开放 |

A 是默认简易部署，C 是显式配置的安全增强模式，不是 A 的自动故障备用。Server、Lite/Full、Embedded 和 CLI 共用同一套版本化应用协议与鉴权，URL scheme 决定 HTTP 或 HTTPS；不得静默尝试另一 scheme。C 的 TLS 失败（不受信、域名不匹配、过期等）必须拒绝，禁止 `InsecureSkipVerify`、自动改为 HTTP 或走公网备用。

**Tailnet 路径与对端约束：** HTTP 必须直接经已验证的 Tailnet 数据通道，而非普通 LAN、互联网、系统 HTTP 代理、出口节点的任意公网目的或 Tunnel Origin。Server 仅在经验证的宿主专用或 tsnet 私有 Listener 接受 A 的连接，校验可验证的源节点身份和 ACL/Grants，并执行应用层鉴权。Lite/Full 在发送注册或长期凭据前必须确认实际出站走指定 Tailnet 且目标是有效配置中 `server_node_id` 绑定的预期 Server 节点；不能仅检查 CGNAT 地址段、DNS 名或普通 HTTP 可达。Embedded 使用现有出站 `tsnet` 拨号和可验证的对端映射；无法验证通路/目标身份时拒绝发送并缓存。具体跨平台路由与身份验证方法、可信配置引导及节点重登后的重新绑定在 Phase 0 验证。禁用不受控代理环境变量及跨主机/跨协议重定向；TLS 模式仍需验证 Tailnet 通路，不能因域名解析为公网地址就直接拨号。

**方案 C 部署：** 用户指定自有域名，使用 DNS-only 记录或可信私有 DNS 将其解析到 Server 的实际 Tailnet IPv4/IPv6 地址；若用 Cloudflare DNS，不能使用普通橙云代理代替 Tailnet 路径。SDK 可使用经授权的 DNS 解析服务获取地址，但必须校验解析结果与预期节点身份，并通过指定 Tailnet 通道拨号，保留原域名作为 TLS SNI/主机名验证依据，不因连接 IP 而跳过校验。证书使用公开受信任 CA；支持用户提供证书/私钥，以及经用户授权、受控 DNS-01 自动申请与续期（初始 DNS-01 适配可复用已有 Cloudflare 模块）。DNS-01 不要求公网 Web 80/443 可访问；DNS 凭据仅限必要 DNS Zone 权限、独立安全存储。证书更新须验证完整链、主机名、私钥匹配和有效期，失败保留仍有效的旧证书并提示到期风险。C 的证书申请/续期和 DERP 证书管理属于不同服务与权限，不得共用不必要的密钥。自有域名可能通过公共 DNS 或 CT 日志公开；不主动申请官方 `*.ts.net` HTTPS 证书。

**DNS Rebinding 与 FakeIP 排障（T39/T54/T75）：** 局域网 DNS、路由器或递归解析器的 DNS Rebinding Protection 可能过滤自有域名返回的 RFC6598/私有地址；Mihomo FakeIP 可能返回虚拟地址（例如 `198.18.0.0/16`），具体取决于环境与配置。SDK 支持可选 `server_tailnet_ip`（合法 Tailnet IPv4/IPv6 地址）：在 C 中有此字段时，专用 Dialer 直接拨号该地址和 URL 端口，无需解析该主机名，但仍必须通过现有指定 Tailnet 实例的可信节点映射核对 `server_node_id`，保持原 URL 主机名作为 HTTP Host/TLS SNI 及证书验证名称；不能只按 CGNAT 地址段判断身份。无此字段时正常解析并进行同样的路由/身份校验。A 已用 IP 时无需额外字段；如配置则不得与 URL 指定地址冲突。IP 过期、身份不符、解析到 FakeIP/公网或无法验证时不得发送凭据、不得改用普通网络、不得把 TLS/身份校验失败当作公网回退条件；合法的网络不可达回退仍只遵守 8.1.1。此机制不修改全局 DNS、FakeIP 或代理规则，也不改变其他业务拨号。

`doctor` 应区分域名未解析/可能 Rebinding 拦截、FakeIP 虚拟地址、错误地址族/路由、预期节点 ID 不匹配、证书主机名/链错误等情况，提供可核查的解决步骤（SDK 使用显式 IP 或正确 DNS；浏览器需单独配置 Split DNS、指定域名的 Rebinding 例外或 FakeIP Filter）。显式 IP 仅解决 SDK/CLI 的连接地址问题，不自动修复浏览器 DNS；不要建议全局关闭 Rebinding 防护。具体诊断能力视平台可观测性降级，不无证据宣称已确定拦截根因。

**默认 A 的 Web 边界：** HTTP 在 WireGuard 通道内受保护，但不提供独立的应用层 TLS 服务身份验证或 HTTPS 浏览器安全上下文。部署向导与 Web 应明确告知，仅在已加入 Tailnet、确认目标地址与私有连接的可信客户端访问。首次管理员初始化须使用本地生成的限时一次性引导凭据，避免其他获准访问网络的节点抢占初始化。使用独立 Host 白名单、Tailnet 源身份与应用登录、HttpOnly/适当 SameSite 会话 Cookie、CSRF token、Origin 校验、限流和短期会话；HTTP 下不可声称 Cookie 具备 Secure 传输属性，所有 P0 Web 功能须在普通 Tailnet HTTP 非安全上下文下正常使用或提供等价操作；不强制依赖 Service Worker、WebAuthn、异步 Clipboard 等必须安全上下文的浏览器 API（见 10.2）。C/公网 HTTPS 使用 Secure Cookie、独立会话/Origin，不得与 A 或其他公网域名共享高权限 Cookie。需要应用层 TLS 或严格安全上下文时显式选择 C。任何公网客户端入口均禁止明文 HTTP；同机受控 Tunnel Origin 的内部 HTTP 是 8.1.1 单独约束的例外，不是公网 HTTP 服务。

**Manager / Runner：** 各自保持独立 Tailnet 身份和机器认证。Server→Manager、Manager↔Runner 的受限机器 API 可在验证的 Tailnet 通道使用 HTTP，或显式选配公共 CA HTTPS；所有授权、任务和提交确认仍遵循 T52/T58/T70/T80。高风险 Web 审批仅允许 Manager 自己的独立 HTTPS 服务（自有域名、公共 CA、仅 Tailnet 监听），不复用 Server Cookie 或公网入口。没有 HTTPS 配置时默认使用 Manager 本机 CLI 审批，Server 仍可查看状态及提交计划；不能为了便利在 HTTP 页面提交管理员审批凭据。安装 Manager 不强制购买域名。DERP 公网数据面仍按第 9 节使用 TLS，与 A/C 无关。

### 8.2 身份、权限及凭据

- 用户身份（Server 用户名密码 + 可选 TOTP、Manager 独立管理员密码/TOTP）、Agent 身份、Manager、Runner、控制平面 OAuth Client/API Key、Tailscale 节点身份分别管理，不复用同一 Token。
- 机器凭据使用高熵、独立、可轮换和撤销的 Agent Token。Lite/Full 及 Embedded 均可使用预签发、限权、绑定具体 Agent/Node/Instance 的 `token` 直接接入；也可选择短效一次性 `bootstrap_token` 完成首次 Tailnet 注册后颁发长期机器凭据。Embedded 允许将独立 Observer Token 写入用户信任的私有订阅/普通配置，不要求另设本地凭据文件；其他部署优先安全 Secret 引用。避免命令历史、日志、公开订阅/Compose、公共制品或诊断导出中的有效密钥；明确用户主动明文配置的披露风险。禁止复用 Tailscale Auth Key、控制平面密钥或其他 Agent 凭据。
- 认证身份与设备/实例/节点绑定。Server 根据认证上下文决定允许上报的来源，不信任客户端任意指定的 `source_node_id` 或 `tailnet_id`；即使通过可选公网备用入口上报，也必须持有有效的已绑定 Agent 凭据，间接观测有单独来源类型。
- Tailnet ACL/Grants 建议划分 `tag:observer-server`、`tag:observer-agent`、`tag:observer-derp-manager`、`tag:observer-derp-runner`、`tag:derp-verifier` 与管理者访问范围；不要求用户无差别修改已有所有设备标签或打开整个网络权限。
- A 必须遵守 8.1.2 的 Tailnet 对端/路由验证；A 无证书并不表示允许在任意网络明文发送凭据。C 和所有公网 HTTPS 的证书链及主机名必须校验（用户自有公共 CA 或 Cloudflare 边缘公开受信任证书），不允许跳过验证、跨协议降级或要求 Android 安装系统 CA。Observer 不新增私有 CA 管理；上游控制面证书验证仍遵守上游安全要求。凭据存储遵循系统/应用安全目录及文件权限，支持轮换撤销。
- Server 的策略下发仅限采集频率、重点链路、启用的诊断类型和预算。Agent 有效客户端策略优先（Embedded 可由用户信任的订阅设置，包括公网备用上报开关）；严禁任意 Shell、任意 URL 请求、扫描任意网段、修改 VPN 或代理配置。
- Web 使用安全会话、CSRF 防护、登录防爆破限速及 API 速率限制（开启公网 Tunnel 入口时强制高强度密码并建议开启 TOTP）。Manager 高风险审批支持双模式：**独立可信 Tailnet HTTPS Web 审批页（自有域名公共 CA）**（使用与 Server 完全隔离的独立管理员密码/TOTP 登录）或 **Manager 主机本机 CLI 审批**（`observer-derp-manager approve <plan-id>`，未配置 HTTPS 时的默认审批方式），并核对计划摘要/目标/动作/版本/有效期。Server 页面发起计划不等于审批。无对 Server 的信任传递、无共享审批密钥、无凭机器调用自动批准。

#### 8.2.1 身份生命周期、A/C 与公开证书提示

- 初次注册/预签发 Token 的首次使用只能通过已验证 Tailnet 路径完成。Server 使用本地控制面/tsnet 可验证对端身份机制（如 WhoIs 或适用等价接口）与预签发 Token 的目标绑定或一次性引导授权，核对稳定 Node/Instance；不能只凭源 IP 或自报 ID 信任身份。每个 Agent 使用独立 Token；共享订阅用于多个节点时需分别签发凭据或使用每节点独立引导，不得共享同一已绑定 Token。一次性引导由服务端原子消费/绑定，重复提交不得创建不同身份；持久化凭据失败或崩溃须支持同身份、限时可审计的安全恢复（不得允许其他节点重放），或撤销未完成授权并重新生成引导。失效的引导 Token 不再注册，不能保证从源订阅/备份物理删除。预留迁移关系，旧 Token 不得冒用新 Node；重登/迁移须验证或重新注册，轮换受限重叠、撤销立即阻止后续上报/任务。SDK 的缓存凭据及历史队列按 Server 身份/Tailnet/本地节点与实例命名空间隔离；变更目标须验证新目标并使用其有效凭据，不自动将旧 Server 的凭据或历史数据发送到新目标。公网备用 Token（或同等独立限权凭据）须继承已验证绑定与经 Server 授权的 HTTPS 备用入口，仅有遥测权限，不能用于首次绑定。泄漏可撤销并从 Tailnet 重新注册。
- Manager 独立 HTTPS 审批页不得嵌入 Server iframe，不接受 Server 会话或转发的授权；使用独立可信主机名、Cookie 作用域、CSRF 防护、密码/TOTP 与摘要确认。审批与最终提交确认是不同动作，均绑定具体计划/版本/期限；Server 提交者无自动批准权限。
- 官方 Android VPN / Mihomo tsnet 登录与节点通信由上游控制平面和 WireGuard 密钥认证实现；Direct/DERP/Peer Relay 的数据仍端到端加密，不需要客户端申请应用 HTTPS 证书。Observer HTTPS 是额外应用层保护，服务端证书供 SDK/浏览器验证，不要求每个 Android 节点持有公开服务证书。
- A 不申请 Observer HTTPS 证书，不因使用 A 新增证书透明度（CT）日志记录。C 使用公开 CA 时，证书所含的自有域名（包括用户提供的 SAN）会随公开信任证书的 CT 记录公开，申请前显式告知；公共 DNS 记录也可能被查询。项目不申请官方 Tailnet HTTPS 证书，因此不因该证书机制公开 Tailnet 节点 FQDN；不承诺用户既有 DNS/证书、上游控制面或其他配置从未公开。证书域名公开不等于服务公开可访问，历史 CT 记录不会因撤销/停用证书而消失。Cloudflare Tunnel 公网域名和 DERP 公共证书另按各自披露及安全要求处理。

### 8.3 隐私与采集白名单

| 默认允许 | 可选/最小化采集 | 禁止进入遥测、日志、缓存、导出 |
|---|---|---|
| 稳定节点/实例标识、节点显示名、Tailnet IP、版本、路径及区域、聚合字节、RTT、探测结果、脱敏错误、能力声明 | 公网端点 IP、端口、接口名称、上游代理显示名、详细底层网络诊断；由用户本地授权并限制保留 | WireGuard/节点私钥、Auth/Preauth Key、代理账号密码、订阅 URL 及凭据、完整原始配置、业务内容、完整访问记录、未脱敏日志 |

用于注册的凭据可由用户显式写入私有订阅/普通配置，并仅用于专门认证通道和相应凭据存储，不进入监控事件、通用监控队列或诊断导出。用户自己导出原代理配置、订阅服务商保存原文件或设备备份可能包含其主动填写的明文凭据；Observer 不能保证清除这些副本，不应主动回写长期凭据到订阅源。应披露订阅提供方可读并修改配置、凭据泄露及更换目标的风险。默认不向项目维护者或第三方发送 Observer 遥测；显式启用 Cloudflare Tunnel 或外部告警后，数据经过用户配置的第三方基础设施。Cloudflare 公网边缘通常终止 HTTPS，再经加密 Tunnel 到 cloudflared 和 Origin；公网遥测内容及 Web/API 数据可能受其处理，不能宣称这条路径与纯 Tailnet 具有同样的端到端隐私。启用前分别提示第三方、数据范围、可关闭方式，外部告警仅推送必要脱敏摘要。上游 Tailscale 自有诊断/控制面行为须另行披露。

### 8.4 数据实体与关系

- Tailnet：一个已绑定的网络命名空间及控制平面实例。
- Device：物理机/VM/移动设备，可由本地注册身份管理，不依赖硬件指纹。
- Instance：客户端或代理内核运行实例的稳定标识。
- Node：控制平面内的逻辑节点身份，可关联多个出站/实例的观测；节点改名不改变主键。
- Session：一次启动/观测会话，用于时间、序列及计数器重置。
- Link：源 Node、目标 Node 及观测方向；观测记录保留实际采集者/实例。
- DERP Region/Server：区域及实际中继节点分别建模。

使用 `tailnet_id + 稳定节点 ID` 作为节点身份命名空间；Link 以 Tailnet、源和目标 ID 为键。不能将 HostName、Tailnet IP、进程 PID 或节点公钥轮换前后的值直接作为唯一长期业务身份。身份不可确定时保留待关联状态，由可信证据或用户明确确认。

### 8.5 协议要求

采用版本化 JSON + HTTP(S)（私有 A/C；公网备用严格 HTTPS） 批量上报，可选 gzip。事件、状态、计数器、探测结果使用公共 envelope：`schema_version`、可信 Agent、`instance_id`、`session_id`、`sequence`、`observed_at`、批次 `sent_at`、Server `received_at`、`source`、`confidence`、质量字段、会话内单调偏移及计数源标识。时钟估计与数据送达滞后独立记录（T77）。

示例（拟议协议，不是已存在 API）：

```json
{
  "schema_version": 1,
  "tailnet_id": "tn_01",
  "agent_id": "ag_01",
  "instance_id": "inst_01",
  "session_id": "session_01",
  "sequence": 10428,
  "observed_at": "2026-12-09T00:30:00Z",
  "sent_at": "2026-12-09T00:30:02Z",
  "monotonic_offset_ns": 15000000000,
  "source_node_id": "node_work",
  "target_node_id": "node_mihomo_1",
  "event": "path.changed",
  "source": "observed",
  "confidence": "high",
  "path": {
    "previous": "direct_ipv6",
    "current": "derp",
    "derp_region_id": 900
  },
  "activity": "active",
  "rtt_ms": null,
  "reason_code": "unknown"
}
```

幂等键至少包含可信 Agent、Instance/Session、Sequence。Server 仅在持久化提交后 ACK；重复批次不重复计数。接受有界乱序和迟到数据，记录序列缺口及重复/冲突；同幂等键载荷不同需告警并拒绝覆盖。协议/压缩/请求体/解压大小、字段长度、批次条数、速率及存储配额有限；未知版本拒绝或明确降级。

#### 8.5.1 时间质量、迟到数据及聚合（T77/T78）

| 字段 | 语义 |
|---|---|
| `observed_at` | 客户端原始事件时间，保留且不覆盖 |
| `sent_at` / `received_at` | 批次发送/Server 接收时间；后者由 Server 记录 |
| `delivery_delay_ms` | 从事件至接收的表观送达滞后（受时钟偏差影响；可为负，不能当作 clock skew） |
| `clock_offset_ms` | 通过独立近期双向时间戳测量估计的 Server 时间减客户端时间 |
| `clock_uncertainty_ms` | 估计的不确定性，包含往返时延、不对称及估计老化；未知为 null |
| `monotonic_offset_ns` | 同一会话内相对启动的单调时间，仅用于本机顺序、持续时长及重置检测 |

时钟估计可随注册/心跳做有限双向时间交换，采用客户端发送 t1、Server 接收 t2、Server 发送 t3、客户端接收 t4，估计 offset=((t2−t1)+(t3−t4))/2；网络往返时延估计为 (t4−t1)−(t3−t2)。在时间戳可信且单程时延非负的假设下，半往返时延可作为网络不对称造成的 offset 误差上界参考，而非精确误差或下界；还需考虑时钟跳变、采样误差和估计老化。负值或不可信测量标记无效，不宣称精确同步。单次旧事件 `received_at − observed_at` 不能估计时钟偏差。未获得可信估计则 unknown。超过建议 ±30 秒阈值或估计不确定性过大时标记时间质量，降低跨节点关联置信度；离线两小时后补传不是时钟偏差。

原始时间必须保留。可另存可信校正时间及估计版本用于有据的历史分析；跨重启不沿用失效估计。未来时间、明显异常或超出可信范围的记录进入有界隔离/质量标记，不允许污染实时主视图、创建无界未来分区、绕过留存或重复计数。历史按可信事件时间聚合；迟到数据到达后在允许回算窗口内重算受影响分钟/小时区间并更新版本，超过回算/留存期限则按有界策略保留缺口或丢弃，不静默伪造历史。计数器由同一实际来源、世代、统计层及方向的连续序列计算增量，乱序或重置需重建局部增量；不对不同采集器重叠样本求和。具体窗口、质量阈值和 ACK/游标语义在 PROTOCOL.md 冻结。

### 8.6 API 功能面（路径为建议，非最终契约）

| API | 职责 |
|---|---|
| `POST /api/v1/agents/register` | 注册及节点/实例能力绑定 |
| `POST /api/v1/telemetry/batch` | 批量遥测与 ACK |
| `GET /api/v1/agents/policy` | 获取本地可否决的监控策略 |
| `GET /api/v1/nodes`、`/links`、`/topology` | 查询当前节点、链路及拓扑 |
| `GET /api/v1/links/{id}/history`、`/events` | 历史及事件查询 |
| `POST /api/v1/diagnostics`、`GET /api/v1/diagnostics/{id}` | 限权诊断任务与结果 |
| `GET /api/v1/derp/regions`、`/derp/analysis` | 观测及收益分析 |
| `POST /api/v1/derp/plans`、`GET /api/v1/derp/jobs` | Server 提交计划及读取任务状态 |
| `GET /api/v1/stream` | SSE；重连、事件游标、分页补查 |
| `GET /metrics` | 授权指标导出（P1） |
| Manager 独立 API | 可信审批、Runner 注册/任务、部署/发布/回滚；不由 Server 权限继承 |

所有接口都须有 OpenAPI/版本规范。SSE 不能作为唯一持久化事件来源。任务执行应具有去重、截止时间、取消或安全停止语义，以及不支持能力时的明确响应。

### 8.7 存储与留存

Server 与 Manager 独立数据库；建议 SQLite WAL 和版本化迁移。Server 不保存 DERP 写入凭据或可执行任务令牌，展示部署状态通过受限 API/脱敏同步实现。

Server 逻辑表建议：`tailnets`、`devices`、`instances`、`nodes`、`agents`、`agent_sessions`、`links`、`link_samples`、`link_probes`、`link_intervals`、`link_rollups`、`path_counters`、`network_samples`、`proxy_samples`、`events`、`derp_regions`、`derp_servers`、`derp_samples`、`diagnostics`、`watch_rules`、`alert_rules`、`users`、`audit_logs`、`settings`。

Manager 逻辑表建议：`managed_hosts`、`runners`、`managed_resources`、`deployment_plans`、`approvals`、`deployment_jobs`、`deployment_revisions`、`health_checks`、`audit_logs`、`settings`；密钥使用独立受保护存储或引用。

| 数据类型 | 建议默认留存 |
|---|---|
| 原始状态、流量和探测样本 | 7 天 |
| 分钟聚合 | 90 天 |
| 小时聚合 | 365 天 |
| 路径、故障事件 | 365 天 |
| DERP 变更和审计 | 365 天；运行中的恢复版本不得被自动清理 |
| Agent 本地离线缓存 | 24 小时目标，且默认容量受限（64 MiB，平台可调） |

磁盘预算可配置；满载有界丢弃低优先级/旧遥测，保留缺口与必要审计，不阻塞数据面。SQLite 在线备份必须使用原生一致快照（VACUUM INTO 或 Online Backup API），禁止直接复制正在使用的 WAL 文件组合。过期样本按时间窗小事务清理；需要 incremental_vacuum 时在建库/迁移时启用对应 auto_vacuum 模式。制定 WAL checkpoint、长读事务、数据库及 WAL 磁盘预算、磁盘满与回收策略；默认建议每日自动一致备份、保留最近 7 份，可配置，定期演练恢复。备份身份、配置和数据库版本可核对；敏感备份加密或严格保护，Server/Manager 分库、分密钥备份。

---

## 9. DERP 分析、自动部署与管理

### 9.1 业务边界与权限

DERP 分析属于 Server 基础监控能力，即使未安装 Manager 也可用。自动部署、配置发布、成员验证、升级、停止、删除、回滚属于独立 Manager/Runner 管理域。默认关闭 Manager；启用后不需要第二套日常监控后台。

首版自动化以用户已有 VPS、域名与授权为前提。候选主机可以暂未部署 DERP；需要用户预先安装 Runner（一次性引导）并使其通过 Tailnet 可达，或提供经验证的已有管理接入。不自动购买 VPS、修改全机网络、防火墙或任意容器。若需开放端口、配置 DNS、ACME、安装服务，必须在预检和审批中明确范围；无法获得授权时提示用户完成前置条件。

### 9.2 选址与收益模型

对重点链路 A↔B，从两端分别采集现有 DERP 区域及候选 R 的延迟、可达性、波动、失败率与覆盖率。已有被动数据不足时通过 T79 授权 Survey 测量；不因打开页面默认扫描区域。尽量同一方法和时间窗；STUN RTT、TCP/TLS 建连时延、真实转发 RTT 分开，无法独立测量不填充。

单一中继的粗略估算：

`RTT(A↔B via R) ≈ RTT(A↔R) + RTT(B↔R)`

该模型忽略中继处理、排队、TCP 重传、不对称路由及代理叠加，不能作为最终实测值，也不能保证两端会选择同一区域或使用新中继。只有一侧数据时显示单侧指标，不推算完整收益。

支持用户录入候选服务器区域、域名、IP 地址族、运营商/供应商、带宽、流量额度、月费用和部署方式。没有费用或容量时显示未提供，不编造价格。比较改善直连、Peer Relay、DERP 三条路径；展示预期收益、数据质量、部署成本及风险。Peer Relay 仅提供建议，首版不自动修改客户端策略。

收益评估必须分别统计中继期间延迟变化、使用新 DERP 的真实占比、总体可达率、P95、未知时长；可以提供在「中继占比不变且全部改走候选区域」假设下的时间加权平均 RTT 模型，但不得宣称为实际业务平均 RTT 或 P95。新中继未被使用时显示未验证，而不是判定优化完成。

### 9.3 部署目标与 Runner 权限

首版支持经验证的 Linux VPS 以受控 Docker 或 systemd 部署独立 `derper`。产品范围不支持纯 IP 部署（要求有效域名），支持自定义 DERP TLS TCP 与 STUN UDP 端口；不放在 Cloudflare Tunnel 后。建议一地区一个节点、跨区域容灾，不构建复杂 mesh。自定义 Region ID 默认在 900–999 分配未占用值，冲突中止；默认禁止改变 `omitDefaultRegions` 和未受管区域。既有 DERP 默认只读，写操作需明确接管及适配验证。

Runner 支持固定动作：`preflight`、`install`、`configure`、`start`、`stop`、`healthcheck`、`upgrade`、`rollback`、`remove`（包含本机验证用 `tailscaled` 的托管启停与状态检查）。命令与参数须由白名单定义，绑定本机受管资源 ID、配置目录、版本、哈希/签名及任务授权；拒绝自由 Shell、任意文件路径、任意镜像、任意挂载、其他服务控制。

验证用 tailscaled 优先复用经检查的同机兼容实例；否则使用独立持久状态目录、专用 Unix Socket、独立入网身份和明确的服务名，验证依赖与 derper 必须采用同一 git revision 构建。不得覆盖宿主已有 tailscaled 的 Socket、状态或路由；如需仅应用级验证/管理接入，须先实测所选模式。成员校验依赖、Runner 控制身份及业务客户端身份分别建模。

若需要系统权限，使用独立的最小授权本机 helper/受限执行机制；不要将可控制整台主机的 Docker Socket 暴露给 Server 或通用网络服务。必须明确 Docker 权限的实际风险，不得将「容器独立」等同于宿主机权限安全。Runner 首选拉取任务，避免新增公网管理端口。Runner 凭据可撤销；移除 Runner 或 Manager 不得自动停止已有 DERP。

### 9.4 部署流程

```mermaid
flowchart TD
    A[历史分析 / 授权 Survey] --> B[Runner 注册与预检]
    B --> C[生成计划及风险差异]
    C --> D{Manager 独立审批}
    D -->|拒绝| X[保持原状]
    D -->|通过| E[部署候选 / 本机限时验证]
    E --> F{关键健康与多点可达验证}
    F -->|失败| Y[立即恢复 / 安全待处理]
    F -->|通过| G[原 HuJSON + ETag 校验]
    G --> H{自动写入已授权?}
    H -->|是| I[If-Match 条件发布]
    H -->|否| P[导出 Patch: AwaitingManualPublish]
    P --> Q[管理员手工合入后核对]
    I -->|412 / 冲突| J[中止 / 重建计划重新审批]
    I -->|成功| V[传播与端到端验证]
    Q --> V
    V -->|失败| R[补偿回滚 / RollbackPending]
    V -->|通过| K[有效确认与提交]
    K --> L[持续监控 / 授权维护]
```

任务状态至少包括 Draft、Validated、AwaitingApproval、Approved、Deploying、Verifying、Publishing、AwaitingManualPublish、Monitoring、AwaitingCommit、Committed、Completed、Failed、RollingBack、RollbackPending、RolledBack、Cancelled。首次部署、升级和 Map 变更可拆为独立可恢复步骤；每步记录资源版本、授权、确认截止时间、是否已发布 Map、恢复点及外部变更。重复任务幂等；重启后恢复持久化状态或进入待人工处理。外部系统非单事务，采用补偿流程，不承诺绝对原子回滚。人工 Patch 导出不等于发布成功，也不自动触发无限期等待的升级回滚计时；计划/候选有明确有效期，人工合入后必须核验真实 Map 并重新验证变更。

### 9.5 部署预检

| 检查 | 要求 |
|---|---|
| 主机与权限 | Linux/架构、磁盘、内存、执行方式、Runner 注册、项目管理边界 |
| 域名与证书 | 有效域名、DNS 指向（直连 DNS 记录，不能依赖普通 Cloudflare HTTP 代理转发 DERP）、地址族实际可达、TLS 信任；HTTP-01 需可访问 TCP 80；DNS-01 由受控 ACME 模块签发并部署手动证书；自有证书核对到期及更新方式 |
| 监听与防火墙 | 默认 DERP TCP 443、STUN UDP 3478，**支持用户自定义 DERP TCP / STUN UDP 端口**；冲突必须停止并提示；严禁为 `derper` 套用 Cloudflare Tunnel |
| 管理通道 | Manager、Runner 的 Tailnet 路由及应用认证可用 |
| 版本/完整性 | 固定版本，签名/校验和、成员校验依赖兼容 |
| 控制平面权限 | 官方 OAuth Client 最小必要 scope（`policy_file` 及官方规定依赖 `devices:core:read`、`devices:posture_attributes`，按固定版本再核对）；验证 HuJSON/ETag；无写权限/GitOps 只导出 Patch |
| 现有配置 | 检查 region ID（`900–999`）、域名、资源所有权和版本冲突；不覆盖不受管项与 `omitDefaultRegions` |
| 失败恢复 | 确认可用替代 DERP、可恢复版本、Dead Man's Switch 回退配置及本地控制台/人工恢复说明 |

默认不把 derper 放在不兼容的普通 HTTP 反向代理、全局负载均衡器或 Cloudflare Tunnel/代理后（STUN UDP 与 `Upgrade: DERP` 协议特征不兼容七层代理）；DERP 协议与 TLS 特性须单独验证。支持 Caddy/Nginx 共机时应通过独立监听端口、独立地址或经过验证的兼容拓扑解决端口冲突，不自动接管现有反代。

#### 9.5.1 端口与证书组合

| 模式 | DERP TCP | STUN UDP | TLS/证书实现 |
|---|---:|---:|---|
| 标准独立部署 | 443 | 3478 | HTTP-01（需 TCP 80）或外部 DNS-01/自有证书 |
| 已有反向代理 | 8443 等独立端口 | 3478 或指定端口 | 受控 ACME DNS-01 + derper 手动证书模式，或自有证书 |
| 自定义部署 | 用户授权端口 | 用户授权端口 | 以固定上游实际 TLS 行为为准；非标准 TCP 端口必须使用经验证的 `-certmode=manual` 或等价安全模式，不允许意外变成 HTTP |

DERP Map 写入实际 `DERPPort` / `STUNPort`，预检端口、地址族、防火墙及 TLS 主机名；客户端矩阵必须验证官方与 Mihomo 分支确实使用配置的端口。DNS-01 由 Runner 的受控 ACME 模块或明确授权的等价外部组件执行（不能假设原版 derper 原生支持 Cloudflare DNS-01）；只授予所需 DNS Zone 的必要编辑/读取权限，不要求 Global API Key，密钥独立存储/轮换，不进入日志、计划或 Server。续期后原子更新文件并按上游验证方式安全重载/重启，失败保持有效旧证书，过期风险站内告警。

### 9.6 成员准入

- Tailscale 官方环境（v1.0）：`--verify-clients` 配合同一台 DERP VPS 本机、同一 git revision 的 `tailscaled`；Runner 自动部署或复用经验证的实例，专用 Socket/状态目录及版本兼容检查见 9.3。验证节点使用单独由用户提供的带 Tag Auth Key（如 `tag:derp-verifier`），检查实际密钥到期设置及 ACL 可见性；不能仅凭 Tag 假定永不过期或能看到所有需校验节点。Runner 身份不能直接假定替代验证节点。Auth Key 与 Manager Policy OAuth Client 分离，不默认扩张策略写入凭据权限去自动签发节点密钥。
- Headscale 环境（P1 规划）：独立 derper 可按受支持版本使用 `-verify-client-url` 指向已验证的 Headscale `/verify` 服务；必须明确关闭默认可能存在的 fail-open 行为（`-verify-client-url-fail-open=false`）。验证服务不可达时默认拒绝未经确认的连接并告警，不能为了恢复自动开放匿名中继。
- 外部/内嵌 DERP 只读纳管时必须展示真实验证设置；未经验证不得认定为安全受管节点。
- 测试合法成员成功、无效成员拒绝、验证端不可达、证书不可信、成员变化等情形；准入与网络 ACL 语义需依据上游测试，不能把成员校验当作业务授权替代品。

### 9.7 DERP Map 发布与回滚

官方 Tailscale（v1.0）：在明确授权的 Tailnet Policy 中添加/更新项目管理的 `derpMap`。优先使用单独 OAuth Client（`policy_file`，以及官方要求的 `devices:core:read`、`devices:posture_attributes`；按锁定版本实测最小权限），兼容明确授权的 API Key。`policy_file` 可改变整个 Policy 而非仅 DERP，依赖 scope 也有其权限影响，Manager 独立存储并在程序中限制写入范围。采用支持 HuJSON 的语法级局部编辑，必须保留非受管字段、注释与格式（除目标修改处不可避免的局部语法变化）；验证非受管区域字节/语义未改变，不满足则中止自动写入并提供 Patch。提供只读 Patch/HuJSON 片段导出用于 GitOps 或缺写权限场景，进入 AwaitingManualPublish，不标记已发布。

Headscale（P1 规划）：支持固定版本的独立 DERP Map 文件管理（例如 `derp.paths`）或该版本经验证的等价配置机制。需要合法的配置写入/加载权限；不得假定存在跨版本通用 DERP 写 API、自动热重载或无损重启；须实测所选版本的校验、加载和传播方法，明确必要的维护窗口。已有嵌入 DERP 及非项目文件不得擅自覆盖。

发布顺序：读取原始 HuJSON 和 ETag → 计算受管范围差异 → 独立审批（绑定快照版本、差异与目标）→ 部署、健康与成员校验 → 二次读取及版本比对 → 上游校验 → 携带 `If-Match` 条件发布（或导出 Patch）→ 核对真实配置及 Map 传播 → 至少两个已授权测试节点验证新 Map → 真实转发或受控测试 → 有效确认并提交。没有两端观测标记验证不完整；未选用新 DERP 不算已实测收益。

官方 Provider 必须使用 ETag + `If-Match`；上游 Go Client 的 HuJSON ACL 写入支持该机制。HTTP 412、ETag 缺失/不匹配、外部编辑时中止写入，重新读取、重建差异、重新审批；禁止无条件全量覆盖或自动重试旧授权。回滚亦读取最新 ETag，并仅补偿受管差异；外部修改导致冲突或权限不足时进入 RollbackPending。P1 Headscale 如缺原子条件更新，提供保守冲突检测和人工介入，不承诺消除全部竞态。

默认保留所有原有正常中继，禁止自动禁用官方 DERP 或最后可用的候选区域。删除/下线需要单独审批、影响分析、更新 Map、传播确认及必要等待，再移除服务。默认客户端选路由上游决定，不通过修改核心选路或强断生产直连来强行测试 DERP。可使用专门测试节点、受控测试环境或自然流量验证。

按负责人的后续决定及 [ADR-0089](docs/adr/0089-full-private-path.md)，Full 可由两端用户独立同意后按对端选择私有中继，支持手动指定、比较延迟/探测丢包/抖动后自动择优以及直连恢复回切。此选项独立于观测，默认关闭，只使用经核验的同一 Tailnet 与双方允许的设备。保持上游发现与安全验证，不可用时返回原路径。T45 对 SDK 和观测钩子的非侵入要求不变。

### 9.8 持续管理

- 健康：derper 进程、TLS 证书、TCP 可达性、STUN、同机验证 `tailscaled` 存活与密钥状态、转发指标及多点观测，标注测量来源。Runner 失联与 DERP 数据面故障分开。
- 月度流量配额与告警：P0 站内展示与阈值告警（建议 70%/90%），按用户配置自然月或实际计费周期统计；区分 derper 中继转发字节、网卡收发字节及 VPS 供应商真实计费量，说明统计方向、重置、缺口和估算误差。不将中继计数直接等同计费账单。P1 通用告警及外部 Webhook 独立实现。
- 证书：根据 HTTP-01、Cloudflare DNS-01 或用户证书模式设置续期、到期告警及受控重新加载；不假定任意自有证书都能自动续期。默认告警阈值建议 30/7 天。
- 升级：固定可信版本、逐节点升级、预检兼容与替代中继、保留前一可用版本、限时健康验证、失败本机恢复。已批准的维护计划可以在约束范围内自动执行；默认不静默更改版本或删除服务。
- 回滚与超时自愈：遵循 9.8.1 / T80 的限时确认、立即恢复、首次部署处理、Map 补偿及重启恢复规则；不能以本机健康为由跳过未提交升级的确认超时回滚。
- 审计：每次计划、审批、主机动作、控制平面差异、健康结果、升级和回滚均记录操作者、版本、目标、时间、结果；不记录密钥或完整敏感策略。

#### 9.8.1 限时确认与回滚状态机（T72/T80）

对已有服务的升级/配置切换，Runner 在任何破坏性动作之前持久化上一可用版本、配置、证书引用、状态、任务 ID、计划摘要、恢复动作和限时确认截止时间（建议默认 5 分钟，按实际传播/测试场景验证并设上限）。必须在新版本生效时启动确认计时；重启后恢复计时和状态，禁止将重启当作确认或无限续期。最终确认必须由经认证的 Manager 发出，绑定已批准计划、资源、目标版本、摘要、任务 nonce 与期限，并具有幂等与防重放检查；不能由 Server 发出，不能用普通心跳代替。Manager 只有在关键本机及约定的外部验证通过后才确认。审批授权部署不等于最终提交确认。

| 场景 | 必须行为 |
|---|---|
| 已有 DERP 升级/改配置，关键本机健康检查失败 | 立即进入恢复，不等待截止时间 |
| 已有 DERP 升级/改配置，超时未收到有效提交确认 | 默认回退上一已验证版本/配置，即使本机自检正常；过期确认不得阻止回退 |
| 有效确认且验证通过 | 持久化 Committed，解除计时；后续故障遵循新的健康/维护策略，不误触发旧任务回滚 |
| 首次部署尚未发布 Map，无旧版本 | 停止发布/中止候选，安全清理仅本次受管资源或保持隔离待处理；不得伪造上一版本 |
| 首次部署或变更已发布 Map，远端验证失败 | 优先条件回滚/补偿 Map 并验证传播；不能恢复控制平面时标记 RollbackPending，保持最后可用的本机服务，禁止盲目卸载仍被引用的中继 |
| 已有 DERP 升级同时改变了 Map/端口 | 必须规划可独立恢复的兼容旧端点或先部署新候选再发布；若回退本机会破坏仍发布的唯一端点，不执行该组合计划，拆分步骤；禁止删除原可用区域 |
| 人工 Patch 未发布 | AwaitingManualPublish，独立候选有效期；超期重新预检/审批；不得假装已发布或自动清理可能已被外部发布的服务 |
| Manager / Tailnet / 控制平面失联 | Runner 执行已授权的本机限时恢复；远程 Map 回滚不可保证，保留其他中继与人工恢复入口并在可达后核对实际状态 |

本机服务回退与控制面 Map 回滚是两个不同的补偿操作。控制面回滚必须使用最新 ETag 与受管差异，不覆盖其他管理员变更。任何无法确认是否已发布的任务不得盲目删除候选资源；记录实际状态及恢复说明。验收至少包含本机检查全部正常但 Manager 丢失确认、确认重放、确认到期、重启恢复、首次部署无旧版、Map 已发布但 API 不可达、人工 Patch 未合入和并发修改。

---

## 10. 产品界面与操作流程

统一 Web Dashboard，通过用户名密码（可选 TOTP）登录；不要求用户为 DERP 日常管理再维护一套完整后台；涉及高风险授权时跳转至 Manager 独立可信 Tailnet HTTPS Web 审批页（自有域名公共 CA、独立密码/TOTP；未配置 HTTPS 不开放审批页）或使用 Manager 主机本地 CLI 确认。

| 页面 | 必须展示的内容 |
|---|---|
| Overview 概览 | 可见/受管节点、活跃链路、已知路径比例、异常、观测覆盖率、Server/Manager 健康 |
| Nodes 设备 | Device/Instance/Node、接入类型、节点角色集合（宣告/获准/实际使用）、Ephemeral/Key Expiry 状态、版本、能力、运行及上报状态、最后观测、关联链路 |
| Links 链路 | 有方向矩阵、可见性与单侧/非对称标记、Direct v4/v6、DERP、Peer Relay、Mixed、Unknown、拓扑及筛选 |
| Link Detail 链路详情 | RTT 样本/分位数、路径时间轴、事件、流量、DERP 占比、缺口、时钟偏差标示、代理及网络事件叠加 |
| Events 事件 | 时间、节点、链路、类型、证据、来源、严重程度；筛选、关联及去重 |
| Diagnostics 诊断 | 可能根因（含 MTU/DNS/密钥过期）、置信度、证据、缺失项、建议、已授权诊断入口及状态 |
| DERP 分析/管理 | 官方/自建区域、自定义端口与 DNS-01 状态、候选延迟、收益与月度流量配额/成本、P0 站内健康/证书/配额告警、真实转发、Manager 可用状态、计划、Patch 导出及部署历史 |
| Agents 客户端 | 注册、部署指引、能力、权限自检、版本、公网备用状态、缓存与上报状态、撤销凭据 |
| Alerts 告警（P1） | 通用规则（含密钥临期）、聚合已有 DERP P0 站内告警、Webhook 配置（防 SSRF）、静默、确认、恢复、历史 |
| Settings 设置 | 单 Tailnet 绑定、当前 A/C 模式与证书状态/安全提示、用户名密码/TOTP、独立公网 Web / 备用遥测 / P1 Webhook 策略、存储留存、在线备份、审计、隐私及监控策略 |

### 10.1 可视化原则

所有图表需要清晰标记采样时间、单位、方向、数据来源、覆盖率及空值。默认颜色：直连绿色、中继按 DERP/Peer Relay 分类、未知/空闲用中性色；同时提供文字、图例和可访问性支持，不能仅靠颜色传递状态。

大规模网络不展示不可读的全连线图；默认展示活跃链路或异常，矩阵可筛选设备类型、节点、时间、路径和监控覆盖。无样本时展示 `未观测`、`未测试` 或 `缺失`，而不是 0 ms、100% 直连。

### 10.2 重点操作验收

- 从概览到任意可见链路详情最多经过合理的少量点击，能直接选择 24h / 7d / 自定义时间范围。
- 从路径退化事件可跳转到双端设备、相关代理/网络事件和诊断证据。
- 选择主动诊断时展示目标、探测类型、预计次数、权限及是否可能影响连接；结果按实际探测时间保存。
- 从 DERP 分析生成计划前，展示候选数据、未知项、资源/权限/HuJSON 变更差异、预检结果、Dead Man's Switch 机制、审批方式（独立 Web/CLI）与回滚风险；支持一键导出只读 Patch 片段。
- Manager 未启用时，DERP 分析页仍可使用，部署操作明确不可用并提供启用指引；Manager 离线不阻塞其他页面。
- 安装指南生成最小可行配置、独立 Agent Token 或可选一次性引导方式及 `doctor` 自检，敏感配置仅经授权的短时显示/下载，不在日志或诊断包中泄露。默认生成 A 私有 IP URL 和预期 Server 节点 ID；C 的自有域名/证书、可选显式 Tailnet IP 及 DNS Rebinding/FakeIP 排障单独提供；Embedded 指引使用私有可信订阅直接配置，不要求独立 Override、官方 HTTPS 或 Android CA。

- HTTP 模式须提供安装配置、YAML、HuJSON Patch、部署脚本的文件下载和可选择文本框（可手动复制）；HTTPS 安全上下文可使用 `navigator.clipboard`，HTTP 下若不可用则降级为可用的兼容复制或手动复制，不能只依赖已弃用的 `document.execCommand('copy')`。复制失败应提示，不虚报成功。所有 P0 页面和操作不得因为缺少安全上下文而不可用；高风险 Manager Web 审批仍只允许 HTTPS 或本机 CLI，不适用此降级。敏感配置的用户主动下载/复制须明确提醒私有保存，不自动进入诊断导出。

---

## 11. 部署与交付

### 11.1 支持的部署组合

| 部署形态 | 组件 | 用途 |
|---|---|---|
| Server Only | Server 1 个服务 | 只做监控、诊断、DERP 分析 |
| Server + Manager（推荐自动管理用户） | Server、Manager 2 个独立服务；同 Compose 可选 profile | 同一主机统一管理，独立权限 |
| 分布式管理 | Server 与 Manager 位于不同主机，各自加入 Tailnet | 提高安全/故障隔离 |
| 原版客户端接入 | Agent Lite + 现有 Tailscale | 不替换网络功能 |
| 完整客户端 | Agent Full | Linux/Docker/Windows 独立替换 |
| 代理接入 | 增强 Mihomo / FlClash | 无需独立监控 App 或额外 VPN |
| 自建中继 | 每台 VPS 的 Runner + derper（必要的验证依赖） | 经授权的实际中继部署 |

### 11.2 Server / Manager Compose 示意

以下仅是未来项目的部署形态，不是已发布镜像，也不是完整可直接执行的配置。需在实现阶段补全认证、可选 C 证书配置及身份初始化。

```yaml
services:
  server:
    image: ${OBSERVER_SERVER_IMAGE}
    restart: unless-stopped
    volumes:
      - ./server/config:/config:ro
      - ./server/data:/data
      - ./server/state:/state
    cap_drop: [ALL]
    security_opt: [no-new-privileges:true]
    # 可选 Origin 的独立网络由启用时的 Compose override 添加；默认不启动 Origin。
    # 默认内嵌 tsnet 提供 Tailnet HTTP；无需域名/证书；按本地配置选用 C，不映射公网端口。

  derp-manager:
    image: ${OBSERVER_MANAGER_IMAGE}
    restart: unless-stopped
    profiles: [derp]
    volumes:
      - ./manager/config:/config:ro
      - ./manager/data:/data
      - ./manager/state:/state
    cap_drop: [ALL]
    security_opt: [no-new-privileges:true]
    # 默认使用本机 CLI 高风险审批；独立自有域名 HTTPS 审批页按需启用。

  cloudflared-tunnel:
    image: ${CLOUDFLARED_IMAGE}
    restart: unless-stopped
    profiles: [public-tunnel]
    # 仅在用户独立启用公网 Web 或备用遥测后启动。
    # 通过专用 Origin 网络访问 server，绝不直接连接 tsnet Listener 或 Manager。
    networks: [observer-origin]

networks:
  observer-origin: {}  # 与 Manager/Runner 隔离；cloudflared 仍需受控公网出站
```

只部署监控：`docker compose up -d`；启用管理：`docker compose --profile derp up -d`。启用公网功能时须由部署向导同时生成明确的 Server Origin 配置和 Compose override，在保留 Server 原有必要出站网络的同时，将 Server 追加到仅 cloudflared/Server 可访问的 `observer-origin` 网络，并限制 Origin 仅监听指定网络地址，再启动 `public-tunnel` profile；仅启动 cloudflared 容器不会自动产生 Origin。Web 与备用遥测开关、主机名/路由、应用鉴权独立配置。默认不映射公网 Web/API 端口，不共享身份或密钥目录，不挂载 Docker Socket；Manager 严禁接入 Origin 网络。以上是架构示意而非完整可运行 Compose，实际网络、Secrets、TLS 与端口绑定必须经部署测试。

Agent Full 系统 TUN 模式需按平台提供 `/dev/net/tun`、路由与必要网络权限；不能照搬 Server 的无 TUN 配置。Agent Lite 提供 Docker 部署时的 Tailscale LocalAPI Unix Socket 挂载（不是 Docker daemon Socket）与原生 systemd/Windows 方案，明确安全限制。所有镜像/安装包均需持久化适用的身份与数据目录。

Server 与 Full 的同节点组合共享容器内网络，保留独立数据卷和低权限接收端。开发镜像仅向 GHCR 显式交付，PR 检查不发布。

#### 11.2.1 A/C 部署操作要求

| 步骤 | A：默认 | C：可选 |
|---|---|---|
| 1. Server 入网 | 复用已验证的宿主身份或持久化独立 tsnet 身份，获取 Tailnet IP | 同 A |
| 2. 私有监听 | HTTP，默认 8080（可改） | TLS Listener，端口可配置；通常 443 |
| 3. DNS / 证书 | 无需域名、无需证书 | 自有域名解析到 Tailnet IP，提供公共 CA 证书或授权 DNS-01 签发续期 |
| 4. 注册与访问 | 私有 IP URL + 预期节点 ID + 独立 Token（或可选一次性引导）与身份绑定 | 自有 HTTPS URL + 同一绑定流程，校验证书/域名，可选显式 Tailnet IP |
| 5. FlClash | 在用户信任的订阅直接配置 HTTP URL、Server 节点 ID 与独立 Agent Token | 同一订阅结构改 HTTPS URL，可指定 Tailnet IP 绕 DNS；不改 UI/Android CA |
| 6. Manager | 可选启用，默认本机 CLI 高风险审批 | 可选配置独立自有域名 HTTPS 审批服务，仍仅 Tailnet |

最小部署向导应默认选择 A，并生成相应地址；如果用户选择 C，必须先完成证书、DNS 和实际 Tailnet 连通校验，再安全切换注册/访问地址，保留本地恢复手段。切换 A/C 是用户主动配置变更，不是连接失败时的自动降级。Cloudflare Tunnel 的公网 Web/备用遥测是独立可选服务，按 8.1.1 授权，既不要求选 C，也不因 C 启用而自动开放。无域名、未开启 MagicDNS、未开启官方 HTTPS Certificates、未配置任何公网功能的 Server-only 部署必须能够完成正式验收。

### 11.3 发布产物

| 产物 | 首版交付 |
|---|---|
| `observer-server` | Linux amd64/arm64 镜像及二进制 |
| `observer-agent-lite` | Linux amd64/arm64、Windows x64；Linux Docker |
| `observer-agent-full` | Linux amd64/arm64 原生及 Docker；Windows 由安装套件提供 |
| `Observer-Setup-x64.exe` 或 MSI | Windows 完整客户端；应用层允许未签名，签名发布清单 + SHA-256，驱动层复用合规上游签名 `wintun.dll` |
| `mihomo-observer` | 受支持的 Mihomo 增强内核，至少验证 Linux amd64/arm64、Windows x64 和 Android 构建 |
| `FlClash-Observer-arm64.apk` | Android arm64-v8a 独立 Release Keystore 签名安装包；仅内核增强、原 UI 不变 |
| `observer-derp-manager` | Linux amd64/arm64 镜像/二进制 |
| `observer-derp-runner` | Linux amd64/arm64，附受控 derper 制品及版本验证方式 |
| `observer-cli` | 支持平台的查询、诊断和 doctor 工具，可随套件分发 |

实际名称、镜像地址、系统最低版本和构建矩阵在发布规范中固定。Windows ARM64、其他 Android ABI、Linux ARMv7、macOS 等不能仅凭交叉编译声称已正式支持。

### 11.4 公众发布与上游维护

主仓库管理 Server、SDK、Agent、Desktop、Manager/Runner、协议、文档及测试；官方 Tailscale 衍生核心、MetaCubeX Tailscale 衍生核心、Mihomo 集成、FlClash 构建维护独立上游补丁链，避免长期混合修改。

主项目与 SDK 的原创代码和文档统一采用 [MIT 许可证](LICENSE)，由项目负责人于 2026-12-24 确认，见 [ADR-0073](docs/adr/0073-project-license.md)。保留 Tailscale 的上游许可声明。Mihomo/FlClash 等 GPL 上游的衍生制品应按对应许可提供相应源码、构建脚本、许可及声明。第三方材料的许可证以所选固定 commit 和完整依赖审查为准，特别核对 Windows 驱动及商标/名称分发限制。

发布提供 `LICENSE`、`NOTICE`（适用时）、`SECURITY.md`、贡献指南、变更日志、SBOM、制品 SHA-256、独立签名发布清单、可信验证公钥及获取/验证说明、兼容矩阵、迁移卸载指南。Android APK 必须代码签名；Windows 应用层允许未签名，发布清单仍须签名，哈希不能替代发布者身份认证。不得暗示官方发行，不要求关闭系统安全防护。签名密钥与普通 CI 凭据隔离，提供轮换/吊销及制品溯源。

建立上游安全修复跟踪、补丁重放、兼容测试和制品复现流程。SDK 不修改网络决策；升级失败不得导致无法访问的旧设备被强制迁移或静默重登。

架构/发布规范必须冻结安全更新 SLA 与支持周期：建议严重安全漏洞在确认后 24 小时内完成影响评估，尽快给出缓解/禁用方案并公布修复状态，目标 7 天内提供可验证修复（取决于上游可用补丁）；未能满足时记录原因及临时缓解，不虚构安全保障。制定受支持版本、停止支持公告、紧急升级与回滚/禁止不安全降级规则。CI 执行依赖漏洞扫描、SBOM 核对、构建可追溯性与签名清单验证。

---

## 12. 非功能性要求

### 12.1 性能与规模预算（待压测验证）

首版建议基线：50 个逻辑节点、至少 10 个同时活跃的客户端、每个活跃客户端不超过约 10 条活跃观测链路；在文档中公布测试硬件、操作系统、网络模式、业务负载及采集策略。移动端另做真实设备测试。此基线不是节点数量的硬编码产品上限；实际更大规模时依靠分页、增量和资源保护。

| 指标 | 建议验收目标 | 测量说明 |
|---|---|---|
| Agent Lite 常驻内存 | ≤ 30 MiB | 正常小型网络、热身后；不包含原版 VPN |
| Full/Embedded SDK 额外内存 | ≤ 15 MiB | 同一版本开启与关闭对照；不含宿主核心本身 |
| SDK 平均额外 CPU | ≤ 单核 1% | 稳态被动观测；异常诊断另计 |
| Server 常驻内存 | ≤ 150 MiB | 上述基线，无 Manager；历史查询峰值单独记录 |
| Manager/Runner 资源 | 有界并独立测量 | 待 Phase 0 确定数值，部署峰值与稳态分开 |
| 网络吞吐损失 | ≤ 3% | 同版本、同链路类型、同负载多次对照；报告误差 |
| 路径事件处理 | 不阻塞数据面 | 队列满、磁盘慢、HTTP 超时的故障注入 |
| 通常状态更新 | 关键变化 ≤ 30 秒级；稳态心跳 30 秒（移动端省电时 2–5 分钟） | 路径变更/退化 1–3 秒防抖后立即推送，满足看板 ≤ 30 秒更新目标；离线、迟到及移动端省电模式另计 |
| Agent 监控上报流量 | 目标 ≤ 20 MiB/天 | 默认策略及小型网络；注明是否包含协议开销、探测另计 |
| 离线缓存 | 24 小时目标 + 64 MiB 默认限额 | 先达到的限制为准；溢出显式缺口 |
| Server 推荐初始磁盘 | 5–10 GiB | 按节点、活跃链路、留存配置实际估算 |
| Android 电量 | 无明显不可接受的新增消耗 | 真实设备前后台及自适应省电模式对照；Phase 0 固化量化阈值 |

以上是初始工程目标，不是现有性能测量。T6 为 P0：Phase 0 必须公布基准硬件、负载、测量方法、统计窗口和误差，冻结正式量化验收基线（含 Android 电量、Manager/Runner 资源及探测预算），经 ADR/负责人批准后作为发布硬门槛。任何调整需记录原因、影响及替代验证；禁止静默删除性能测试或在未达到正式基线时宣称通过。

### 12.2 扩展性与可靠性

50 节点共有 2,450 条有方向关系，若每 10 秒全量写入，一天约 2,116.8 万条记录。因此禁止默认全矩阵轮询写入或主动扫描；采用活跃链路增量采样、事件去重、稀疏存储、时间聚合、分页和有界队列。

监控钩子不得执行阻塞式数据库/HTTP I/O，不得持有核心锁等待外部系统。SDK 崩溃或死锁的影响须通过代码级约束、受控错误处理及必要进程隔离降低；同进程内嵌模式不能承诺任意崩溃绝不影响宿主。监控关闭时应回归原有行为。

Server/Manager/Runner 均需支持持久化状态、异常重启、安全停止、健康自检。网络失联不能触发无上限重试；采用指数退避、随机抖动、容量限制和可观测丢弃。已接收数据按可靠持久化确认，备份恢复可复现。首版不承诺 HA、零停机升级或全网断网时实时告警。

### 12.3 安全与可维护性

认证、权限、白名单、依赖与制品安全测试是发布门槛。所有高权限操作须有明确的信任边界和最小执行接口；用户能撤销 Agent/Runner 及 DERP 授权，执行状态不依赖会丢失的临时内存。

对外发布安全问题报告渠道，形成上游版本、安全修复及回滚记录；构建与 CI 不使用真实用户的凭据或数据。日志默认脱敏，诊断包可审查后导出。项目应有清晰模块边界、接口文档、单元及集成测试，便于 AI 和贡献者在不改变约束的情况下开发。

---

## 13. 验收测试与发布准入

T1–T81 的逐项验收见第 5 节；以下是发布前必须覆盖的系统级测试集合。每项保留环境、输入、版本、步骤、实际结果和失败证据，不以 UI 模拟数据通过验收。

| 测试 ID | 场景 | 验收结果 | 需求追踪 |
|---|---|---|---|
| AT01 | 官方 Tailscale 加入、A/C 通信及互通（Headscale P1） | Lite、Full、Embedded 分别测试；关闭官方 HTTPS Certificates、未启用 MagicDNS 时 A 仍可入网/访问/注册；C 使用自有域名公共 CA，登录、路由、审批、持久化及原有 VPN 能力通过验证 | T18–T21,T47,T54,T57 |
| AT02 | IPv4/IPv6 Direct、DERP、Peer Relay | 路径与独立验证证据一致；不支持能力明确降级 | T1,T2,T23,T36 |
| AT03 | 首次协商与直连退化/恢复 | 事件正确区分；时长误差可解释；Mixed 不重复计数 | T3,T23,T24,T68 |
| AT04 | 已知路径无流量/未知/陈旧/Ephemeral/Key Expiry | 不误报直连、DERP、离线或零延迟；临时节点只从长期在线率分母排除，真实活跃流量及链路历史保留 | T4,T11,T67 |
| AT05 | 单侧/双侧无 Agent、非对称、受限可见性、多采集器 | 无虚构路径；新鲜 Lite 不被陈旧 Full 覆盖；同源计数器不重复累计，冲突标记 | T1,T2,T11,T35,T66,T78 |
| AT06 | RTT、抖动、丢包、时钟与迟到数据 | 样本口径独立；两小时离线补传不误判时钟偏差；双向估计/未知/异常时间隔离；迟到重算历史，当前状态不被旧记录污染 | T2,T9,T17,T37,T77,T78 |
| AT07 | UDP/NAT/IPv6/MTU/DNS 与代理异常 | 能展示实际证据、大包 MTU 黑洞、MagicDNS/FakeIP 冲突及分层可能原因 | T8,T10,T34 |
| AT08 | Mihomo 多出站与共享 tsnet | 复用原实例，节点身份去重，不产生额外节点 | T32,T35 |
| AT09 | Android 配置重载、停止、休眠、省电、强杀、网络切换 | 原 FlClash UI 无修改；订阅/普通配置可启停，删除/禁用停止 SDK；无重复任务、旧 SDK 上报、回环；省电心跳仍有上限，缺口正确标记 | T33,T38,T39,T67,T73 |
| AT10 | 订阅直配、目标变更及凭据保护 | 用户信任的订阅可显式启用、更新配置；直接 Token 可完成绑定；错误节点/路由拒绝、旧凭据和旧队列不自动传新 Server、未获 Server 授权不能启用公网备用；无凭据进入日志/诊断导出；确认不承诺隔离恶意订阅 | T39,T40,T66,T73 |
| AT11 | Windows 完整安装/登录/RDP/无人值守/卸载 | 合规签名驱动、GUI、服务及能力表一致；签名发布清单可独立验证；无残留冲突且不要求关闭防护 | T18,T19,T28,T56 |
| AT12 | Linux/Windows/Android 迁移与失败回滚 | 可保留身份时验证一致；不兼容时安全重新登录或恢复 | T22,T30,T42 |
| AT13 | Server 失联/全 Tailnet 断开与公网备用 | 默认无公网；独立 Origin 不依赖 tsnet；只有双方授权且网络不可达才备用，TLS/认证/授权失败不得回退；恢复优先 Tailnet；Android 防回环及幂等缓存 | T17,T26,T39,T53,T76 |
| AT14 | 乱序、重复、丢包、进程重启、缓存溢出 | 幂等、ACK 持久化、计数器重置、缺口、无死锁 | T17,T35,T64 |
| AT15 | Server-only、共机、分机、Manager 停止 | 监控及既有 DERP 独立；各自身份/凭据不共享；Manager 绝不通过 Tunnel 暴露 | T52,T69 |
| AT16 | Server 被模拟攻破、审批重放/篡改 | 仅凭 Server 权限不能执行 DERP 高风险操作；独立 Web/CLI 审批生效；拒绝旧计划授权 | T52,T58,T70 |
| AT17 | Runner 越权、任意命令/路径/资源 | 拒绝并审计；不影响非受管主机服务 | T7,T48,T71 |
| AT18 | DERP 预检、DNS-01、自定义端口与同机验证 | 实际 TLS/UDP 端口和 Map 一致；非标准端口手动证书模式；最小 DNS Zone 权限、续期、同 revision 独立 Socket 验证合法通过非法拒绝 | T48,T50,T71 |
| AT19 | Headscale 验证端不可达（P1 验收项） | fail-closed 生效并告警；不开放匿名中继（P1 交付前验收） | T47,T50,T71 |
| AT20 | 官方 DERP Map HuJSON 条件发布与 Patch | ETag/If-Match；412 后中止重审批；保留非受管内容与注释；Patch 进入 AwaitingManualPublish，手工合入后核对真实 Map | T49,T58,T80 |
| AT21 | 并发编辑、升级失败与 Dead Man's Switch | 本机关键失败立即恢复；本机正常但确认超时仍回退未提交升级；首次部署、已发布 Map、确认重放和重启恢复独立测试，冲突/失联明确 RollbackPending | T49,T51,T72,T80 |
| AT22 | DERP 未被选中与月度配额告警 | 未使用标为未验证；站内阈值告警 P0；区分中继/网卡/计费量，P1 外部通知不阻塞 | T5,T46,T50,T79 |
| AT23 | A/C、专用拨号、TLS 降级防护、CT 与公网隔离 | A 无证书、无官方 HTTPS/MagicDNS 依赖且仅经验证 Tailnet；伪造 CGNAT、错误路由/对端、跨主机/协议重定向拒绝；C 公共 CA 正常，显式 IPv4/IPv6 拨号绕过 DNS/FakeIP 时仍校验节点、Host/SNI、链与域名；错误 IP/证书/过期拒绝且不降级；CT 提示；公网独立开关、伪造头/身份、公开注册均拒绝 | T39,T53,T54,T66,T76 |
| AT24 | 本地隐私与诊断包 | 私钥、Auth Key、订阅凭据、业务内容不进入遥测或导出 | T40,T55 |
| AT25 | SDK 关闭/开启/异常诊断性能 | 依第 12 节测量，不可接受退化时阻塞发布 | T6,T44,T45,T65,T74 |
| AT26 | SQLite 在线备份、分批清理、WAL 与磁盘满 | 一致快照/恢复验证，分批删除与 checkpoint 有界，长读及磁盘满不锁死数据面 | T60,T64 |
| AT27 | 首次部署、doctor 与 HTTP 前端兼容 | 默认 A 无域名/官方 HTTPS/MagicDNS 可入网、注册、诊断及本机 CLI 授权部署；C DNS-01 无公网端口签发续期、DNS Rebinding/FakeIP/错误对端自检，区分 SDK 与浏览器排障；普通 HTTP 下 Clipboard 不可用仍能手动复制和下载配置/Patch；不自动切换模式 | T28,T39,T48,T54,T75 |
| AT28 | 源码、依赖、校验、签名、兼容性与升级 | 许可合规、签名清单与可信公钥、SHA-256、驱动合规、Android 独立签名、漏洞处理及版本矩阵 | T27,T41,T55–T57 |
| AT29 | 公网 Web / 备用遥测独立开关与接口越权 | 任意开关组合下均只暴露获准路由；公网机器身份不能注册、读取策略、执行诊断、修改管理配置；Origin 不能访问 Manager/Runner；模拟 Tailnet 数据面失联仍能备用上报 | T17,T39,T53,T54,T76 |
| AT30 | 多采集器计数器与乱序迁移 | 共享核心、重复采集、重启、计数重置、窗口重叠、乱序及冲突场景无重复增量；保留证据 | T24,T35,T78 |
| AT31 | Passive / Adaptive / Survey | Passive 无主动探测；默认 Adaptive 无周期 Ping；Survey 须授权且有界可取消；无双侧数据不填完整收益；低频重点链路探测默认关闭 | T2,T5,T65,T74,T79 |
| AT32 | DERP 首次部署、独立回退及人工 Patch | 模拟本机健康但 Manager 不确认、过期确认、重启、首次无旧版、Map 已发布 API 失联、人工 Patch 未发布；按 T80 补偿策略保留可用中继 | T49,T72,T80 |
| AT33 | FlClash 无 UI 订阅接入及可选引导 | 在 Android 实机上以普通应用权限通过现有订阅更新/导入直接提供 Observer 配置与独立 Token，A/C 上报成功；可选一次性引导消费、失效重放拒绝、持久化崩溃安全恢复或重新授权；订阅更新/重启/重载/关闭行为正确，跨目标凭据隔离；原 Flutter UI 无新增或修改、不要求独立 Override 或来源标记 | T33,T39,T44,T66,T73 |
| AT34 | 凭据生命周期、独立审批及第三方隐私 | 注册绑定、轮换撤销、迁移与公网备用限权；独立 HTTPS Web 或本机 CLI 审批防共享会话/重放，默认 A 无明文审批接口；自有域名 CT 与 Tunnel 数据处理披露；P1 Webhook 单独进行 SSRF/重绑定验证 | T52,T54,T58,T66,T70,T76 |
| AT35 | Embedded Tailscale TCP 入站端口转发（Option A） | 在 Mihomo 与 Android 实机（FlClash 使用普通应用权限、原 UI 不改）验证：`proxies[].type=tailscale` 下 `inbounds` 复用同一 `tsnet.Server` 监听本节点 Tailnet TCP 端口并直连环回目标；仅允许 `127.0.0.0/8` 与 `::1` 字面量目标；配置 `allow-lan`、Funnel、非环回/域名目标或端口冲突时构造阶段明确报错；`inbounds` 启停与 `observer.enabled` 解耦；连接数上限、空闲超时与优雅关闭无泄漏且日志不暴露敏感凭据 | T32,T73,T81 |

AT19 的 Headscale 部分及 AT34 的外部 Webhook 部分为 P1 验收；其余 P0 要求必须满足。未交付 P1 能力不得用 P0 测试结果宣称支持。

### 13.1 Phase 0 技术准入（正式开发前优先验证）

| Gate | 需要得到的证据 | 不通过时的处理 |
|---|---|---|
| G01 核心路径归因 | 官方核心与 MetaCubeX 分支均能观测实际选路及逐对端逐路径计数；明确收发归因和混合路径 | 调整最小补丁与数据模型；不能用猜测满足 T23/T24 |
| G02 Mihomo 拨号及生命周期 | 获取真实代理/UDP 证据；多出站、懒启动、重载、共享实例无冲突；`proxies[].inbounds`（`T81`）复用同一 `tsnet.Server` 启动、并发/空闲控制、优雅关闭与构造期校验无泄漏 | 固定可用上游版本或跟进修复；不可擅改分流算法 |
| G03 Android 无 UI 订阅配置及上报 | 允许使用已 root 的 Android 真机，应用以普通权限运行。原 FlClash UI 不改，现有订阅/普通配置透传 `observer` 与 `proxies[].inbounds`（`T81`），独立 Agent Token 直接启停注册、可选引导及崩溃恢复、凭据脱敏、换目标隔离；复用 tsnet、DNS Rebinding/FakeIP 下显式 IPv4/IPv6 拨号和节点验证、A/C 通信、C 公共 CA 严格校验、防降级、独立公网备用防回环、入站直连环回绕过代理/TUN、省电、独立签名 APK；不要求官方 HTTPS/MagicDNS/系统 CA/独立本地 Override 或来源标记 | 若订阅字段被丢弃，先验证最小非 UI 适配；无法安全绑定目标/验证路由或泄漏凭据则阻塞正式支持；禁止擅自加 UI 或绕过 TLS/身份校验 |
| G04 Windows 完整替代 | 独立服务、合规上游签名驱动、RDP、无人值守、卸载；应用层可未签名但签名清单/校验与兼容验证通过 | 不能仅发布 Lite 并声称 Full 完成 |
| G05 官方控制平面（预留 Headscale） | 实际登录、关闭官方 HTTPS/MagicDNS 的 A，C 自有域名及公共 CA、CT 提示、路由、OAuth 依赖 scope、HuJSON + ETag/If-Match 及 412 冲突测试 | 关键功能失败不得标记正式兼容；禁止无条件覆盖 |
| G06 DERP 管理 | Runner 最小权限、同 revision 验证 tailscaled、DNS-01/自定义端口、条件发布/人工 Patch、T80 自动回退与 Map 补偿 | 修正 Provider/Runner；不以手工部署冒充 P0 自动化 |
| G07 隔离与恢复 | Manager 独立 HTTPS Web/本机 CLI、A/C 可信 Tailnet 路由与对端验证、HTTP Web 会话/CSRF 和 TLS 降级防护；独立 Origin 与公网路由开关、防回环、凭据生命周期、时钟估计、缓存故障注入 | 修正信任边界；优先安全与数据可信度 |
| G08 资源与性能 | 三种接入、采集模式及真实设备对照；内存/CPU/吞吐/电量、存储、Survey 预算；冻结正式量化验收基线 | 记录测量与负责人批准的 ADR，不能静默降级 |

G01–G08 均是尚未完成的技术验证任务。文档确认产品目标不等于工程可行性已得到证明。首版发布必须满足所有 P0 条目，或由项目负责人正式修改需求基线，明确降级和原因。

---

## 14. 开发阶段与范围边界

| 阶段 | 交付物 | 退出条件 |
|---|---|---|
| Phase 0 技术验证 | 最小观测补丁、Mihomo/Android 原型、Windows 服务/驱动原型、官方控制平面（预留 Headscale 抽象）及 DERP 验证、ADR | G01–G08 有可复现证据或明确解决计划；核心阻塞项先解决 |
| Phase 1 SDK 与协议 | 公共模型、Adapter 接口、事件、队列、认证、幂等、能力与单 Tailnet 绑定 | 统一 SDK 测试、协议兼容和安全测试通过 |
| Phase 2 Server + Lite | 宿主与独立 tsnet 私有 A/C 服务、注册、存储、节点/链路矩阵、历史、基础诊断、Web、CLI | 无官方 HTTPS/MagicDNS 的 A 与自有域名 C 均通过；Server-only 可用；Tunnel 按独立授权验证 |
| Phase 3A Full Linux/Docker | 上游核心补丁、完整 VPN、迁移、包与性能验证 | 系统级联网和深度观测通过 |
| Phase 3B Mihomo / FlClash | Embedded、代理分层、无 UI 订阅直配、`proxies[].inbounds`（`T81`）、APK 与生命周期 | 在 Android 真机上以普通应用权限完成实测，原 UI 无修改，核心对照测试通过（含 `AT35`） |
| Phase 3C Windows Full | 完整 GUI/服务/安装器、驱动、无人值守、迁移 | Windows x64 发布门槛通过；与 3A/3B 并行 |
| Phase 4 DERP | Survey、Manager/Runner、同机验证 tailscaled、官方 HuJSON 条件发布与 Patch 导出、T80 自动回退 | AT15–AT22（AT19 为 P1）及相关 AT31/AT32 通过 |
| Phase 5 深化诊断与长期运行 | 诊断关联、性能、资源、留存、收益评估；P1 按范围交付 | P0 功能完整、诊断与历史可用 |
| Phase 6 正式公开发布 | 兼容矩阵、全平台回归、安全/许可审查、签名发布清单、签名 APK 及文档 | 全部 P0 验收通过并记录；明确未实现 P1/P2，Windows 应用层不强制代码签名 |

项目不应先完成所有 UI 再验证底层核心。Phase 0 必须优先覆盖最有风险的 Mihomo/Android、Windows 完整 VPN、逐路径流量及 DERP 控制平面操作。阶段并非工期承诺。

建议后续仓库规范：`ARCHITECTURE.md`（模块和接口）、`PROTOCOL.md`（字段与版本）、`SECURITY.md`（威胁模型）、`DERP.md`（部署状态机与权限）、`DEPLOYMENT.md`（安装说明）、`UPSTREAM.md`（版本与补丁）、`TESTING.md`（验收用例）、`ROADMAP.md`（阶段）及 `AGENTS.md`（AI 开发约束）。这些文件应引用本 PRD 的稳定需求 ID，不独立改变 D01–D10。正式开发时将当前版本保存为仓库根目录唯一权威 `PRD.md`；旧版本通过 Git 历史/Tag 保存（如需归档，明确标记为非规范性）。`AGENTS.md` 必须指明根目录 PRD 是唯一权威需求基线，其他设计文件不得自行改变产品范围；发生冲突按第 15.3 节处理。建议 CI 执行 Markdown lint 与 Mermaid 语法检查。

---

## 15. 待验证事项及默认决策记录

### 15.1 产品方向是否仍不明确？

项目负责人已确认 v1.2 评审修订、D06 的 A 默认/C 可选、v1.3.1 的 D07 订阅直配且原 UI 完全不改，以及 v1.4（ADR-0002）的 `T81` Embedded Tailscale 入站端口转发；D01–D10、T1–T81 为本版最终需求基线。以下工程默认值仍需 Phase 0 或相应架构文档验证、定量和细化；未获批准不得更改产品边界。

| ID | 补充默认决策 | 原因/影响 |
|---|---|---|
| A01 | DERP 使用用户自有 VPS、手动首次引导 Runner；后续自动部署 | 限制权限与首版范围；不包含云账号采购/全自动接管 |
| A02 | 首版管理独立 derper；已有外部/Headscale 内嵌实例默认只读 | 避免覆盖非项目控制的服务；扩展写入需专用适配验证 |
| A03 | Manager 独立授权确认，不从 Server 继承审批权 | 统一后台不等于共享高权限；必要时出现独立确认步骤 |
| A04 | 自动管理默认新增并保留旧区域；停止、删除、Map 发布等须审批 | 保留回退路径；已批准计划内允许自动执行 |
| A05 | Windows x64（应用层可未签名 + 独立签名发布清单与 SHA-256、合规上游签名 Wintun）、Android arm64-v8a（独立 Keystore） | 控制分发成本但保持发布可信性；其他架构按实测 |
| A06 | Server 优先复用经验证的宿主身份并保留独立模式，Manager 始终有独立 Tailnet 身份；Manager 严禁暴露公网；验证用 `tailscaled` 由 Runner 在目标 DERP VPS 本机托管 | 实现明确网络身份和权限隔离；验证实际节点密钥到期设置及可见性 |
| A07 | 默认 Adaptive，Passive/Survey 独立；事件快推、移动端有上限心跳、缓存/留存及探测预算初值 | Phase 0 冻结验收基线；周期重点链路探测默认关闭 |
| A08 | A 默认 Tailnet HTTP，C 可选自有域名公共 CA HTTPS（自有证书或受控 DNS-01）；不使用官方 HTTPS Certificates、不强制 MagicDNS、不支持 Observer 私有 CA；DERP HTTP-01/DNS-01/自有证书独立 | 不修改 Android CA；C 公共证书 CT 提示，Manager 无 HTTPS 时本机 CLI；端口、路由和信任组合实测 |
| A09 | Headscale 兼容（T47）、细粒度用户角色、告警（含公网 Webhook）、中英双语、导出及 IPv6-only 完整覆盖可在 P1 交付 | 保留需求与抽象，集中资源保障 v1.0 官方 Tailscale 闭环 |
| A10 | 主仓库名称、Go/Web/SQLite/Wails 等为默认建议。负责人已确认主项目及 SDK 采用 MIT | 许可决定见 [ADR-0073](docs/adr/0073-project-license.md)，不将技术框架偏好误写成用户已确认决策 |
| A11 | Server 公网 Web 与已注册 Agent 备用遥测分别授权；P1 Webhook 独立；独立 Origin 网络 | 保护私有管理域；第三方处理及回退边界明确 |
| A12 | 不修改 FlClash UI；用户信任的订阅直接配置启停、独立 Agent Token 与仅限环回的 `proxies[].inbounds`（`T81`），可选一次性引导 | 不强制来源隔离、独立 Override 或 root；在 Android 真机上以普通应用权限验证字段透传、身份绑定、凭据/目标隔离及 `T81` 入站安全限制；无可行安全路径阻塞正式支持，不擅自加 UI |
| A13 | ETag 条件更新、限时确认与分步骤 DERP 补偿 | 本机健康不能替代确认；人工 Patch、首次部署与 Map 回滚独立处理 |
| A14 | 计数源去重、时钟双向估计、迟到聚合回算 | 避免错归因和重复统计；协议参数在架构阶段冻结 |

### 15.2 工程待定项与处理方式

| 项目 | 当前状态 | 应形成的结果 |
|---|---|---|
| 上游固定版本/commit 与依赖兼容 | 尚未确定 | 版本锁定表、差异清单、CI 兼容矩阵 |
| 实际收发路径的核心钩子与归因 | 尚未验证 | 原型、可重复网络测试、计数器定义与误差 |
| Mihomo 实际 TCP/UDP 代理语义 | 取决于固定版本和拨号实现 | 对应 Adapter 能力及测试；不能假定全部流量经上游代理 |
| Android 既有签名/订阅直配/身份迁移 | 尚未验证 | 在 Android 真机上以普通应用权限使用现有订阅配置及必要非 UI 适配、直接 Token/可选引导、凭据不泄漏、跨目标隔离、独立 Keystore、迁移或重登；原 Flutter UI 完全不变 |
| Windows 驱动分发许可/安装与无人值守 | 尚未验证 | 上游签名 Wintun 分发核对、签名清单/公钥、实机与未签名应用 SmartScreen 指引 |
| Headscale DERP Map 应用/加载方式（P1） | 规划至 P1 | 保留 ControlPlane Provider 抽象；P1 验证受支持版本配置适配与恢复 |
| 官方策略写接口并发控制与 HuJSON 保留 | 上游支持 HuJSON/ETag/If-Match，目标版本与实际 API 待实测 | OAuth 依赖 scope、412 冲突、条件回滚及 Patch 导出 |
| DERP 验证依赖的可见性与版本匹配 | 待实测 | Runner 同机部署验证用 `tailscaled`（Tag 身份）、成员准入与自定义端口矩阵 |
| A/C 私有通道、TLS 与 Tunnel Origin、独立 Manager 审批 | 待实现 | 默认 A 无域名/证书/官方 HTTPS/MagicDNS；C 公共 CA、自有 DNS/CT/续期；验证 Tailnet 实际路由和对端、HTTP Web 会话、TLS 禁止降级、独立 Origin 与 Manager HTTPS Web/本机 CLI 及越权测试 |
| work 等第三方/不可控设备权限 | 未知；不阻塞通用产品 | 无 Agent 时明确单侧覆盖限制 |
| 性能预算、Android 电量及规模上限 | 尚无原型压测 | 基准环境、数据、明确的量化指标与 ADR |
| 时钟、同源计数器、迟到历史 | 待协议及测试 | 双向估计、不确定性、窗口/计数源键、回算和有界异常隔离 |
| DERP 回滚和确认、端口与续期 | 待状态机和实测 | T80 分步骤恢复、确认超时、DNS-01 外部签发、客户端自定义端口兼容 |
| 项目正式名称、最终许可证 | 名称暂定，主项目及 SDK 已确定采用 MIT | 名称与商标仍待审查，第三方许可按实际制品核验 |

不得通过默认假设把这些事项标记为完成。关键 P0 能力不满足时，应更新设计、测试或由负责人正式变更基线；禁止静默降低支持范围。

### 15.3 基线变更管理

D01–D10、T1–T81 使用稳定编号。仓库根目录唯一权威 `PRD.md` 为本版本；历史文件不作为开发依据。新增、修改、删除均记录原因、影响、安全、兼容性与验收；冲突须提交负责人/ADR，不得擅自选用历史基线。不得擅自恢复 D07 已取消的订阅来源隔离要求或强制新增本地 Override；订阅直配不豁免 Tailnet 对端验证、TLS、独立授权及凭据最小权限。AI 不得擅自开启公网回退或公开 Manager/Runner、给 Server 控制面写权、修改客户端网络、增加或改变 FlClash UI、降低 Windows/Headscale 已定范围、伪造指标、跳过 TLS/成员验证、无条件覆盖 Policy 或绕开许可证。禁止擅自恢复官方 HTTPS 证书依赖、强制 MagicDNS 或新增私有 CA 功能；禁止在未经验证的非 Tailnet 通路使用 A、将 C 自动降级为 A、或通过明文 HTTP Web 提交 Manager 高风险审批；禁止允许 `T81` 入站转发开启 `allow-lan`、Funnel 或任何非字面量环回/域名目标，禁止将 `inbounds` 启停与 `observer.enabled` 绑定或经由代理链/TUN 回传本地目标。

---

## 16. 上游参考资料

以下为 2026-12-09 整理时核对或作为后续实现验证依据的公开上游资料；v1.2 补充 HTTPS/CT、OAuth scope、ETag、DERP 端口及 Tunnel Origin 参考。v1.3 及 v1.3.1 保留上游资料作为技术验证依据（官方 HTTPS 文档仅用于了解已排除方案及 CT 边界，不是部署依赖）。可变文档、主分支及问题报告不能替代固定 release/commit 的实测兼容性结论。GitHub issue 用于识别工程风险，不代表当前所有版本都存在该问题。

1. Tailscale DERP 机制、Home DERP、自建中继与 DERP Map：<https://tailscale.com/docs/reference/derp-servers>
2. Tailscale Peer Relay：<https://tailscale.com/docs/features/peer-relay>
3. Tailscale 原生客户端 metrics、路径级聚合及版本：<https://tailscale.com/docs/reference/tailscale-client-metrics>
4. Tailscale tsnet 用户态网络和应用内监听：<https://tailscale.com/docs/features/tsnet>
5. Tailscale derper 上游部署、成员验证版本匹配及端口：<https://github.com/tailscale/tailscale/blob/main/cmd/derper/README.md>
6. Headscale 稳定版 DERP、外部 Map 与 `/verify`、fail-open 设置：<https://headscale.net/stable/ref/derp/>
7. Mihomo 上游 Tailscale 出站项目背景：<https://github.com/MetaCubeX/mihomo/issues/2783>
8. Mihomo 代理拨号及 UDP 绑定的版本相关风险：<https://github.com/MetaCubeX/mihomo/issues/3142>
9. Mihomo 配置重载与旧 UDP Socket 的版本相关风险：<https://github.com/MetaCubeX/mihomo/issues/3502>
10. Mihomo 上游及许可：<https://github.com/MetaCubeX/mihomo>
11. Tailscale 开源核心：<https://github.com/tailscale/tailscale>
12. FlClash 上游与许可：<https://github.com/chen08209/FlClash>；<https://github.com/chen08209/FlClash/blob/main/LICENSE>

13. 官方 Tailnet HTTPS / CT 日志（仅用于对比与隐私说明，本项目不集成该证书机制）：<https://tailscale.com/docs/how-to/set-up-https-certificates>
14. Tailscale 数据平面、控制平面与 WireGuard 加密：<https://tailscale.com/docs/concepts/tailscale-encryption>；<https://tailscale.com/docs/reference/connection-types>
15. Android 登录与 VPN：<https://tailscale.com/docs/install/android>
16. 官方 OAuth Client 及 scope 依赖：<https://tailscale.com/docs/features/oauth-clients>；<https://tailscale.com/docs/reference/trust-credentials>
17. 官方 HuJSON / ETag / If-Match 客户端实现：<https://github.com/tailscale/tailscale/blob/main/client/tailscale/acl.go>；<https://tailscale.com/docs/reference/syntax/policy-file>
18. DERP TLS 端口及 Map 字段：<https://github.com/tailscale/tailscale/blob/main/cmd/derper/derper.go>；<https://github.com/tailscale/tailscale/blob/main/tailcfg/derpmap.go>
19. Cloudflare Tunnel Origin 与 TLS 配置：<https://developers.cloudflare.com/tunnel/get-started/>；<https://developers.cloudflare.com/tunnel/reference/origin-parameters/>；<https://developers.cloudflare.com/tunnel/troubleshooting/https-origins/>
20. Wintun 上游制品及许可核对：<https://www.wintun.net/>

---

**基线结论：** Tailnet Observer v1.0 为单 Tailnet 自托管监控与诊断平台，官方 Tailscale 首版正式支持、Headscale P1；Lite/Full/Embedded 与 Windows 完整客户端；FlClash 原 UI 完全不改，仅内核订阅/普通配置解析与必要非 UI 构建集成，允许用户信任的订阅直接配置独立 Agent Token 与仅限字面量环回目标的 `proxies[].inbounds`（`T81`），无需来源隔离或独立 Override；披露订阅风险并实施凭据/队列目标绑定。独立可选 Manager/Runner 自动管理授权 DERP，支持条件更新、专项测量、自定义 TLS 端口、外部 DNS-01、限时确认和分步骤回滚。默认 Adaptive、仅 Tailnet；A（Tailnet HTTP）默认、C（自有域名公共 CA HTTPS）可选，均为 P0，不依赖官方 HTTPS Certificates 或 MagicDNS，不新增私有 CA 功能或修改 Android CA；HTTPS 不自动降级。Manager 高风险 Web 审批仅独立 Tailnet HTTPS，无证书时本机 CLI。公网 Web 和已注册 Agent 备用遥测独立可选、必须 HTTPS，P1 Webhook 另行授权。T1–T81、AT01–AT35、G01–G08 为最终需求和验收基线，Phase 0 原型与发布准入仍未完成；不得以文档确认代替实测。
