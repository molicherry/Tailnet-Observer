# ARCHITECTURE.md — 系统架构与模块边界规范

> [Phase 1 协议与 SDK](adr/0003-phase1-protocol-sdk-freeze.md) 已冻结。[Phase 2 首轮实现](adr/0004-phase2-local-ingest.md)含 Lite、私有 HTTP 处理器与 SQLite 存储。[ADR-0005](adr/0005-private-runtime-boundaries.md) 说明独立 tsnet 入口和 Windows 服务宿主的边界。下图描述完整目标架构。
>
> [Phase 3A](PHASE3A-FULL.md) 依据 [ADR-0021](adr/0021-linux-full-telemetry.md) 将 Linux 系统核心、只读采集进程和私网接收端分离。`internal/full` 只从固定上游补丁的脱敏快照生成被动观测。`internal/lite` 复用持久队列和 SDK。`internal/ingest` 核对模式及授权，`internal/storage` 按私有来源留存原始值，`internal/history` 查询时计算增量。没有新增另一个 VPN 实例。
>
> [ADR-0022](adr/0022-linux-full-migration.md) 将 T22、T30、T42 的服务切换权限限定在本机管理员命令
> `cmd/observer-migrate` 与独立 systemd 恢复任务。它们不依赖上报通道或服务端在线。
> 备份和恢复记录仅保留在本机，SDK、采集器、Web 和 Docker 镜像均不具备此权限。
>
> 权威依据：[PRD.md](../PRD.md)（第 4、6、7、8 节；`D01–D10`、`T1–T81`）

---

## 1. 总体组件拓扑

[ADR-0086](adr/0086-derp-product-boundary.md) 规定内网中继的两个镜像和五个默认角色。[ADR-0088](adr/0088-shared-relay-identity.md) 规定默认管理站的接收端、中继和管理桥复用 Full。第二站点的转发进程独占用户态入网状态，隔离的 Runner 通过固定的本机接口签名拉取，不保存第二份 VPN 身份。转发进程逐连接核验成员。Server 只向 Manager 本机套接字提交草案。Runner 拉取获批指令，中继独立保存试用日志及确认期限。分机时只有已绑定的管理桥接受远端拉取。见[部署与权限](zh-CN/PRIVATE-DERP.md)。该模式不写入策略，不改变普通 Tailscale 的选路。

```mermaid
flowchart TB
    UI["浏览器 / CLI"] -->|"Scheme A: Tailnet HTTP / Scheme C: 自有域名 HTTPS"| S["Observer Server"]
    subgraph Clients["被观测设备"]
        L["Agent Lite + 现有 Tailscale"]
        F["Agent Full + 增强 tailscaled"]
        E["FlClash + 增强 Mihomo / tsnet"]
    end
    L -->|"Tailnet 遥测"| S
    F -->|"Tailnet 遥测"| S
    E -->|"复用出站 tsnet 遥测"| S
    S --- DB[("Server SQLite WAL")]

    P["公网 Web / 已注册 Agent"] -->|"独立授权 HTTPS 路由"| CF["可选 cloudflared"]
    CF -->|"隔离网络 observer-origin"| O["Origin Listener"]
    O -->|"按授权路由过滤"| S

    S -->|"Tailnet 受限计划提交 / 只读状态"| M["独立 DERP Manager"]
    UI -->|"独立 Tailnet HTTPS Web 或本机 CLI 审批"| M
    M --- MDB[("Manager SQLite WAL")]
    M -->|"Tailnet 受限任务 / 确认"| R["DERP Runner"]
    R -->|"本机受控部署与 T80 自动回退"| D["derper + 同机验证 tailscaled"]
    M -->|"OAuth HuJSON + ETag/If-Match 或 Patch"| CP["Tailscale 官方 API (v1.0) / Headscale (P1)"]
```

---

## 2. Go 模块与包依赖边界

| 包路径 | 职责 | 允许依赖 | 禁止依赖 |
|---|---|---|---|
| `pkg/protocol` | 版本化遥测 Envelope、能力声明、事件/错误码、计划摘要模型 | 仅标准库 | 任何 `internal/*`、`pkg/sdk` |
| `pkg/sdk` | 公共 Adapter 接口、非阻塞有界事件队列、采样/探测调度、上报器 | `pkg/protocol`、标准库 | `internal/server`、`internal/manager`、`internal/runner` |
| `internal/lite` | 只读采集与已验证通道上的快照上报 | `pkg/sdk`、`pkg/protocol`、`internal/ingest` | 控制平面写操作 |
| `internal/ingest` | Lite 和 Server 共用的 v1 快照字段白名单 | `pkg/protocol`、标准库 | 存储、网络调用 |
| `internal/storage` | Server/Manager 各自独立的 SQLite WAL 连接、迁移、在线备份（`VACUUM INTO`）、分批留存清理 | `pkg/protocol`、数据库驱动 | 跨库共享实例或混合密钥 |
| `internal/diagnostics` | 三层模型聚合、时间质量/偏差估计（`T77`）、多采集器仲裁（`T78`）、`R01–R15` 可解释规则 | `pkg/protocol`、`internal/storage` | `internal/manager`、`internal/runner` |
| `internal/controlplane` | `ControlPlaneProvider` 抽象（只读能力、v1.0 官方 API / P1 Headscale 预留） | `pkg/protocol` | 直接持有 `Server` Web 会话状态 |
| `internal/server` | 私有处理器、注册绑定、遥测入库、分析查询、可选隔离 Origin、向 Manager 提交计划 | `pkg/protocol`、`internal/ingest`、`internal/storage`、`internal/diagnostics` | **`internal/manager`、`internal/runner`**、控制平面写凭据 |
| `internal/manager` | 计划校算、独立审批、OAuth/HuJSON/ETag 发布、Patch 导出、Runner 任务编排 | `pkg/protocol`、`internal/storage`、`internal/controlplane` | **`internal/server`**、任何公网/Tunnel Origin 监听 |
| `internal/runner` | 白名单本机部署动作、同 revision `tailscaled` 校验托管、`T80` 限时确认与超时自动回退 | `pkg/protocol` | `internal/server`、自由 Shell 执行 |

---

## 3. 通信模式与拨号设计（`D06` / `T39` / `T54`）

### 3.1 方案 A（默认）与方案 C（可选）

按 [ADR-0071](adr/0071-server-full-install.md)，默认合装的原生 x86_64 Server 与 Full 复用一个系统节点。系统守护进程持有 VPN 身份，低权限接收端只读核验。独立实例加装时，本机管理员可预置只读内容并启用一次性 Unix 套接字。私网管理员只能提交本次编号。本机执行器复核后仅准备 Full 程序、账号和单元，不执行入网、替换、启动或模式切换。

按 [ADR-0070](adr/0070-host-server.md) 与 A06，`integrations/tsnetserver` 负责选择私有监听和提供身份校验。全新原生 Linux 优先核验宿主守护进程，并同时绑定 `tailscale0` 和精确的 Tailnet IP。身份适配器只允许本地 Unix 套接字上的偏好、无对端状态和 WhoIs 读取，检查套接字路径、所有者和内核对端凭据。独立模式使用 `tsnet.Listen`。两套身份各有配置、账户、授权和数据库，提交切换前必须验证可用性，详见[接收端模式](SERVER-MODES.md)。

按 [ADR-0072](adr/0072-local-collection-and-rebind.md)，本机采集另设受授权约束的只读适配器，允许读取状态及 Full 帧。采样前后复核接收节点。存储层校验派生身份，并在最终写入期间与撤销操作串行。没有发往自己的网络令牌。独立的上报量计数器只记录成功的私网请求体大小，和同一采集器、同一区间内的链路统计分开展示。

已注册采集器保留原目录，新目标在单独目录准备并核实授权。CLI 切换时获取运行锁，校验候选状态后原子替换选择记录。Windows 配对读取端需要新的双端配对。Windows Full 桌面端在批准和注册确认后更新受保护的当前选择。各身份的待发队列和测量参数保持隔离。容器合装仅共享组合内的核心网络、PID 命名空间与只读接口目录。见[部署说明](../deploy/docker/README.md)。

- **方案 A（Tailnet HTTP，P0 默认）** 在所选私有通道监听 HTTP（默认 TCP 8080）。不要求用户开启 MagicDNS、官方 HTTPS Certificates 或配置域名/证书。Client 必须验证实际出站经由指定 Tailnet 且对端符合本地配置绑定的 `server_node_id`，禁止在未验证的非 Tailnet 通路发送凭据。
- **方案 C（自有域名公共 CA HTTPS，P0 可选）** 在同一私有 Listener 上叠加 `tls.NewListener` 加载公共 CA 证书链与私钥。不自动降级为 A 或 HTTP。
- **可选 `server_tailnet_ip` 专用直拨（C 模式下绕过 DNS Rebinding / FakeIP）**：当用户配置 `server_tailnet_ip`（合法 Tailnet IPv4/IPv6）时，SDK 专用 Dialer 直接向该 IP 与 URL 端口建连，但**必须保留原 URL 主机名作为 HTTP `Host`、TLS `SNI` 与证书链校验目标**，同时通过指定 Tailnet 节点映射验证 `server_node_id`。此机制仅作用于 SDK 专用拨号器，不修改系统或 Mihomo 全局 DNS/FakeIP 规则。

### 3.2 独立 Tunnel Origin 隔离（`T76`）

[ADR-0020](adr/0020-tunnel-origins.md) 定义 Phase 2 的 Linux 隔离入口。
`serve ABSOLUTE_DIR --origins` 仅限独立模式，且需要明确的[本机配置](TUNNEL.md)。每个入口各自绑定专用接口与地址，
核验实际连接器来源和唯一 Host。独立 Web 账户只获授监控读取权限。Lite 在成功私网
上报后，经同一私网绑定获取限时上报授权。私网不可达不会自动开启任何入口。

- 当且仅当用户显式开启公网 Web 或公网备用遥测时，启动绑定隔离网络 `observer-origin`（仅供 `cloudflared` 访问）的独立 Origin Listener。
- Origin Listener 与 `tsnet` Listener 严格区分路由表与鉴权中间件：
  - 公网备用遥测路由仅接受已完成 Tailnet 绑定的已注册 Agent 上传有界遥测并返回 ACK，严禁初始注册、凭据签发/轮换、策略拉取或诊断指令下发；
  - 敏感管理动作（初始设置、改密、凭据绑定/撤销、触发远程探测、改变安全策略）仅限 Tailnet 私有 Listener；
  - `DERP Manager` 与 `Runner` 严禁接入 `observer-origin`。

---

## 4. 控制平面抽象（`D02` / `7.6`）

`internal/controlplane` 定义双接口分离：
- **只读 Provider（Server / Agent 辅助可用）**：查询控制平面类型、版本能力、可见节点与现有 DERP Map；
- **写入 Provider（仅 `Manager` 持有凭据与调用）**：读取原始 HuJSON Policy + `ETag`、计算受管 `derpMap` 差异、执行 `If-Match` 条件发布与回滚。
- v1.0 仅交付官方 Tailscale Provider，Headscale Provider 接口在架构中预留并于 P1 实现。

---

## 5. 核心接口契约（`pkg/protocol` / `pkg/sdk` Phase 1 已冻结）

`pkg/protocol` 与 `pkg/sdk` 核心契约已按 [ADR-0003](adr/0003-phase1-protocol-sdk-freeze.md) 冻结并落地实现（除既有 `Adapter`、`Dialer`、`Uploader` 外，新增正式注入接口 `MagicSockObserver`、`MagicSockConnInjector`、`SystemDialFunc`、`UnderlayDialBinding`，以及非阻塞有界双层队列 `BoundedQueue`、防降级 `VerifiedHTTPClient`、`FallbackController`、主动探测治理 `ProbeGovernance` 与目标隔离客户端 `TargetIsolatedClient`）；`test/arch/boundary_test.go` 已通过 AST 守卫禁止 `pkg/sdk` 调用 `*.Sys()` 及全部生产代码出现 `InsecureSkipVerify`。`internal/controlplane` 等 `internal/*` 接口保留为 Phase 2+ 实现骨架：

```go
// pkg/sdk：采集适配、专用拨号与异步上报冻结契约（严禁阻塞数据面、调用 .Sys() 或修改 VPN 决策）
type Adapter interface {
    Capabilities(ctx context.Context) (protocol.Capabilities, error)
    SubscribeEvents(ctx context.Context, out chan<- protocol.Event) error
    Snapshot(ctx context.Context) (protocol.NodeSnapshot, error)
}

type Dialer interface {
    // DialContext 复用绑定 Tailnet/tsnet 通道，或仅在满足 8.1.1 时走认证公网备用。
    // 当配置 server_tailnet_ip 时直拨该地址并保留原 URL Host/SNI 验证。
    DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

type Uploader interface {
    SendBatch(ctx context.Context, batch protocol.TelemetryBatch) (protocol.BatchAck, error)
}
```

```go
// internal/controlplane：读写隔离的控制平面接口骨架
type ReadOnlyProvider interface {
    Type() string
    DiscoverNodes(ctx context.Context) ([]protocol.ControlPlaneNode, error)
    CurrentDERPMap(ctx context.Context) (protocol.DERPMapSnapshot, error)
}

// 仅允许 internal/manager 实例化与调用
type DERPWriteProvider interface {
    ReadOnlyProvider
    GetPolicyWithETag(ctx context.Context) (rawHuJSON []byte, etag string, err error)
    PutPolicyIfMatch(ctx context.Context, rawHuJSON []byte, etag string) (newETag string, err error)
}
```

---

## 6. 独立存储与 Web 会话矩阵（`PRD 8.1.2`, `8.7`）

### 6.1 分库逻辑表分组（SQLite WAL）

- **Server 数据库**（启用 `auto_vacuum=INCREMENTAL`，在线备份强制 `VACUUM INTO` / Backup API，按时间窗分批小事务清理）：
  - 身份与拓扑：`tailnets`, `devices`, `instances`, `nodes`, `agents`, `agent_sessions`, `users`
  - 观测与统计：`links`, `link_samples`, `link_probes`, `link_intervals`, `link_rollups`, `path_counters`, `network_samples`, `proxy_samples`, `events`
  - 分析、诊断与治理：`derp_regions`, `derp_servers`, `derp_samples`, `diagnostics`, `watch_rules`, `alert_rules`, `audit_logs`, `settings`
- **Manager 数据库**（物理分库、独立目录与独立密钥存储）：
  - `managed_hosts`, `runners`, `managed_resources`, `deployment_plans`, `approvals`, `deployment_jobs`, `deployment_revisions`, `health_checks`, `audit_logs`, `settings`

### 6.2 会话、Cookie 与认证隔离

| 入口场景 | Cookie 属性与会话作用域 | 浏览器能力限制与对策 |
|---|---|---|
| **Server 方案 A（Tailnet HTTP）** | `HttpOnly` + `SameSite` + CSRF Token + Host 白名单；禁止声明 `Secure` | 禁止强制依赖 `navigator.clipboard`、Service Worker、WebAuthn；提供文件下载与文本框手动复制 |
| **Server 方案 C（Tailnet HTTPS）** | `Secure` + `HttpOnly` + 独立 Origin 会话，不与 A 或公网共享高权限 Cookie | 可使用安全上下文 API，仍保留下载降级 |
| **Server 公网 Web（Tunnel）** | `Secure` + 独立公网域名作用域 + 强密码/防爆破（建议 TOTP） | 禁止访问初始注册、改密、凭据绑定、远程诊断或 Manager 审批 |
| **Manager 审批页（仅 Tailnet HTTPS）** | 完全独立主机名、Cookie 作用域与独立管理员密码/TOTP；禁止嵌入 Server `iframe` | 方案 A 未配置域名证书时**不开放 Web 审批页**，仅使用本机 CLI |

