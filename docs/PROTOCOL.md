# PROTOCOL.md — 遥测协议、时间质量与仲裁规范

> 状态：Phase 1 v1 协议已冻结（`schema_version: 1`，见 [ADR-0003](adr/0003-phase1-protocol-sdk-freeze.md)）  
> 权威依据：[PRD.md](../PRD.md)（`T31`、`T35`、`T40`、`T73`、`T77`、`T78`、`T81`；第 6、8.5、8.6 节）

---

## 1. 传输与通用 Envelope（`schema_version: 1`）

- **协议格式**：版本化 JSON + HTTP(S) 批量上报，支持可选 `gzip`（严格限制请求体与解压后字节上限）。
- **幂等键**：`(agent_id, instance_id / session_id, sequence)`；`agent_id` 必须由 Server 认证上下文确定，不信任载荷内自报字段。Server 仅在事务持久化提交后返回 ACK；同幂等键不同载荷必须告警并拒绝覆盖。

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
  "counter_source_id": "tsnet:mihomo-1:boot_03",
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

---

## 2. 时钟偏差估计与时间质量（`T77` / `8.5.1`）

1. **禁止用单次事件滞后推算时钟偏差**：离线两小时后补传会导致 `received_at - observed_at ≈ 7200s`，这属于 `delivery_delay_ms`，不是时钟偏差。
2. **独立双向时间戳交换**：持续上报时用相邻的两轮请求完成一次交换，涉及四个时刻 `(t1, t2, t3, t4)`：
   - `clock_offset_ms = ((t2 - t1) + (t3 - t4)) / 2`
   - `rtt_ms = (t4 - t1) - (t3 - t2)`
   - 仅采用往返时间在 0 至 60 秒内的近期有效样本，结合往返半值与估计老化记录 `clock_uncertainty_ms`。
3. **「仅打标」与异常时间隔离**：
   - 始终保留原始 `observed_at` 不覆盖；
   - 偏差超过阈值（建议 ±30 秒）或不确定性过大时标注时间质量警告，并在跨节点因果规则中自动降低置信度；
   - 明显未来时间或严重越界时间戳进入有界隔离/标记，禁止污染实时主视图或创建无限未来分区；
   - 同一会话内部时长计算优先使用 `monotonic_offset_ns`。

---

## 3. 多采集器仲裁与计数器去重（`T78` / `6.2`）

1. **方向独立**：`A→B` 与 `B→A` 独立存储、独立统计，允许真实非对称路径。
2. **仲裁顺序**：先核验可信身份、逻辑节点与会话有效窗口，再按同指标、同方向、同窗口比对；在新鲜度与证据可比前提下以 `Full / Embedded 核心实测 > Lite 轮询 > 远端间接推断` 为参考。**陈旧的高优先级采集器样本不得覆盖新鲜的低优先级样本**；不可比或矛盾证据保留来源并标记 `conflict`。
3. **计数器去重**：每组流量增量绑定去重键 `(counter_source_id, boot_generation, peer_id, direction, path_type, layer)`；多个采集器观测同一底层核心时仅择一连续序列计算增量，重置或切换来源时重建基线并标记缺口。

---

## 4. 凭据模型与目标切换隔离（`T73` / `8.2.1`）

- 支持三种互斥客户端凭据输入方式（三选一，冲突时拒绝启动并脱敏报错）：
  1. `token`：预签发、绑定具体目标与节点的独立可撤销 Agent Token（Embedded 私有订阅直配推荐）；
  2. `bootstrap_token`：短效一次性引导凭据，首次经已验证 Tailnet 注册后由 Server 原子消费并颁发长期机器凭据持久化至应用私有目录；
  3. `token_ref`：指向受保护本地凭据存储的引用。
- **跨目标隔离红线**：SDK 持久化凭据与离线缓存队列必须绑定命名空间 `(server_node_id, tailnet_id, local_node_id, instance_id)`。订阅或配置更改了 `server`、`server_node_id` 或公网备用入口时，必须立即停止旧连接与旧队列上报，禁止把旧目标凭据或未发送的历史数据转发给新目标。

---

## 5. 规范枚举与核心事件目录（`PRD 6.2`, `6.4`）

### 5.1 核心枚举值

| 字段 | 规范枚举值 |
|---|---|
| `path_type` | `direct_ipv4` \| `direct_ipv6` \| `derp` \| `peer_relay` \| `mixed` \| `unknown` |
| `activity` | `active` \| `idle` \| `negotiating` \| `unknown` |
| `reachability` | `reachable` \| `timeout` \| `unreachable` \| `untested` |
| `lifecycle` | `running` \| `stopped` \| `reloading` \| `suspended` \| `suspended_suspected` \| `unknown` |
| `reporting` | `healthy` \| `unavailable` \| `unknown` |
| `freshness` | `fresh` \| `stale` \| `missing` |
| `source` | `observed` \| `probed` \| `inferred` \| `configured` \| `unknown` |
| `confidence` | `high` \| `medium` \| `low` \| `unknown` |

### 5.2 最小事件目录（15 类核心事件）

`path.selected`、`path.changed`、`path.degraded`、`path.recovered`、`endpoint.changed`、`discovery.started`、`discovery.result`、`derp.connected`、`derp.disconnected`、`network.changed`、`proxy.changed`、`instance.reloaded`、`probe.completed`、`agent.offline`（仅采集器失联语义）、`telemetry.dropped`。

---

## 6. 双向时钟交换与限额框架（Phase 1 已冻结）

### 6.1 持续上报的双向对时（`T77`）

按 [ADR-0111](adr/0111-private-clock-receipts.md) 使用现有批次和 ACK，不增加网络请求。SDK 为本次尝试设置 `sent_at` 和 `clock_exchange.t1`。服务端回显 t1，用本机入库接收和提交后的时间填写 t2、t3。三个字段均为 RFC 3339 时间。SDK 收到 HTTP 响应时在本机记录 t4。批次或响应中未测的时间使用 Go 零值。重试会重新计时，不修改队列中的原始样本。

- SDK 只对同一目标、端点、采集器、实例、启动和会话的下一次私网尝试携带上一份有效回执。须两端都有版本信息、ACK 完整匹配、序号递增且未满 90 秒。注册、前一进程的补传、单次上报和公网备用都不捎带回执。失败时丢弃关联。
- 私网请求头 `X-Observer-Clock-Receipt` 为单值 `1/<sequence>/<t1>/<t4>`，总长 43 至 61 字节。三个数均为正十进制 int64，不含符号、空格或前导零。序号为上一批的结束序号。后两个数是 Unix 纳秒，自 2020 年起，t4 不早于 t1。额外值、格式错误或无法匹配时只丢弃对时信息。
- 服务端每个获准来源最多留一个内存槽。需匹配本进程成功提交为当前快照的上次私网回执，序号和 t1 完全相符。t2、t3 只取自服务端。重复、乱序、被隔离或未获选的上报不能刷新读数。拒绝负往返、超限、时序不符及跨轮明显跳时。客户端计时期间的单调与墙上时钟增量相差超过 1 毫秒也不使用。估计不参与事件校正、授权、网络配置或路径选择。

### 6.2 协议硬限额与 HTTP 响应语义（`ADR-0003` 冻结数值）

- **已冻结上限项（`pkg/protocol/model.go`）**：
  - 协议版本协商窗口：`CurrentSchemaVersion = 1`（允许 `[1, 1]`）；
  - 单批最大事件数：`MaxBatchEvents = 512`，单节点诊断发现上限：`MaxDiagnosticFindings = 64`；
  - 压缩上传请求体上限：`MaxCompressedBatchBytes = 1 MiB`（`1 << 20`）；
  - 解压后 JSON 解码硬上限：`MaxUncompressedBatchBytes = 4 MiB`（`4 << 20`，`DecodeBatchJSON` 通过 `io.LimitReader` 防护 zip-bomb 放大）；
  - 单字段长度上限：`MaxFieldLength = 4096` 字节（UTF-8 安全截断 + `RedactSecrets` 脱敏）；
  - 单 Agent 持续上报配额：`MaxAgentEventsPerSec = 100`；
  - 客户端本地缓冲采用 `DefaultMemoryQueueEvents = 1024`（上限 `16384`）、`DefaultDiskSpoolBytes = 64 MiB`、`DefaultDiskSpoolRetention = 24h`。
    私网 SQLite 队列同时约束每个目标的载荷与事务提交后的主文件大小。临时回滚日志另计。
    过期或容量淘汰从最老完整批次开始，当前可存储的快照标为 `degraded_dropped`。
    见 [ADR-0025](adr/0025-outbox-file-limit.md)。
- **配置解耦模型（`pkg/protocol/config.go`、`T81` / `AT35`）**：
  - `EmbeddedTailscaleConfig` 将 `Observer` 与 `Inbounds` 正交隔离：`observer.enabled: false` 不影响入站转发校验与生效；未配置 `inbounds` 不影响观测运行。
  - `InboundForwardRule` 强制限定 TCP、合法端口、字面量回环目标（`127.0.0.0/8` 或 `[::1]`，拒绝域名及 FakeIP/CGNAT/LAN/公网），禁止 `allow_lan` 与 `listen_funnel`。
- **HTTP 状态码客户端行为**：
  - `200 / 202`：仅持久化提交后返回 `BatchAck`（含 `acked_through_seq`），客户端才可推进本地队列游标；
  - `401 / 403`：身份或授权拒绝，**严禁触发公网备用回退**，标记认证失败并等待凭据更新；
  - `409`：同幂等键载荷冲突或目标绑定不匹配，停止重放该批次并记录审计；
  - `429 / 5xx`：采用指数退避 + 随机抖动；未启用公网备用时仅本地有界缓存。

---

## 7. API 功能面索引（`PRD 8.6`）

下表为目标功能面。[Phase 2 本地验证](PHASE2-LOCAL.md)仅覆盖注册、快照上报与节点查询三个私有 HTTP 处理器。根模块命令不监听网络。[私有服务入口](../integrations/tsnetserver/README.md)可使用经验证的 Linux 宿主网卡和精确地址，或已授权的专用 tsnet 监听，逐请求按真实连接地址查询 WhoIs。

| 端点 | 用途 | 暴露域 |
|---|---|---|
| `POST /api/v1/agents/register` | 首次注册与节点/实例能力绑定 | **仅 Tailnet 私有 Listener** |
| `POST /api/v1/telemetry/batch` | 批量遥测上报与持久化 ACK | Tailnet（默认）/ 授权公网备用（仅限已绑定凭据） |
| `GET /api/v1/agents/policy` | 获取本地可否决的采集与诊断策略 | **仅 Tailnet 私有 Listener** |
| `GET /api/v1/nodes`, `/links`, `/topology` | 节点、链路矩阵与拓扑查询 | Tailnet / 授权公网 Web |
| `GET /api/v1/links/{id}/history`, `/events` | 历史路径时间轴与事件查询 | Tailnet / 授权公网 Web |
| `POST /api/v1/diagnostics`, `GET .../diagnostics/{id}` | 限权主动诊断与 Survey 状态 | 触发仅 Tailnet 私有入口 |
| `GET /api/v1/derp/regions`, `/derp/analysis` | DERP 区域分析与月度配额视图 | Tailnet / 授权公网 Web |
| `POST /api/v1/derp/plans`, `GET /api/v1/derp/jobs` | 向 Manager 提交计划草案 / 查询状态 | Tailnet / 授权公网 Web（仅草拟，无审批权） |
| `GET /api/v1/stream` | SSE 实时增量推送（含事件游标） | Tailnet / 授权公网 Web |
| `GET /metrics` | 授权 Prometheus 聚合指标（P1） | 仅授权监控通道 |
| Manager 独立 API | 高风险审批、Runner 注册/拉取任务、条件发布与回滚 | **仅 Manager 独立 Tailnet Listener / 本机 CLI** |

## 8. Phase 2 首轮私有接口

原配对提供独立查询身份和一份 Lite 写入授权，常驻授权库可单独撤销后者。常驻模式可按 8.5 节增加已批准的只写实例。宿主必须提供可信对端查询函数，按连接地址验证节点。请求须符合绑定的 Host、A/C 模式和独立 Bearer 凭据。来源转发头不能用于身份判定。

- 注册接受至多 8 KiB 的 JSON [Registration](../pkg/protocol/registration.go)，字段为 `schema_version`、`agent_id`、`instance_id`、`target_namespace_key`、`binding`。绑定一致的重复注册幂等返回 204。凭据摘要由宿主提供，数据库不写入凭据。
- 本节的 Lite 批次仅接受 v1 被动快照，事件数组须为空（Full 见 8.7），身份、实例及目标命名空间须匹配注册授权。线上报文上限 1 MiB，支持 gzip，解压上限 4 MiB。每次上报至少消耗一个配额。事务提交后返回 200 和 `BatchAck`。同一键重复投递不刷新接收时间，内容冲突返回 409。
- 节点接口返回当前 Tailnet 的记录数组，包含 `agent_id`、`instance_id`、`node_id`、`snapshot` 和 `received_at`。注册后尚无可用快照时后两项为 null。Agent 凭据不能用于查询。

### 8.1 常驻 Lite 采样时间与补传（T17、T35、T67、T77、AT06、AT14）

按 [ADR-0010](adr/0010-persistent-lite.md)，常驻 Lite 使用已有 v1 快照的
`latest_diagnostic` 传递采样元数据，事件数组仍为空。应先升级 Server，旧版私有接口会拒绝该字段。

| 字段 | 校验规则 |
|---|---|
| `snapshot_id`、`boot_id`、`node_id` | 分别匹配批次 ID、批次中的非空启动 ID 和快照绑定的节点 ID |
| `captured_at`、`monotonic_offset_ns` | 原始非零 UTC 采样时刻与非负单调偏移，重试时保持不变 |
| `reporting`、`lifecycle`、`capabilities` | 与该 Lite 快照中的对应字段一致 |
| `transport_mode` | 与已授权的方案 A 或 C 通道一致 |
| `offline_cache_status` | 只允许 `empty`、`buffering` 或 `degraded_dropped`，反映采样时的缓存状态 |

禁止附带诊断正文、时钟偏移值或时钟质量判断。采样元数据参与幂等摘要。SDK 重试时刷新
`sent_at`，Server 对该字段和 `captured_at` 分别执行时间边界检查。越界快照返回 400，
不持久化回执。按采样时间、会话与序号决定是否更新当前快照。合法迟到批次可获 ACK，
不会用较早的采样替换较新的采样。版本 2 监控库还在同一事务中记录符合 8.3 节的历史帧。
旧版无采样元数据的快照仍用 `sent_at` 排序。`received_at` 表示当前快照的首次接收时刻，
不能据此推算时钟偏移或 VPN 在线状态。

本地标准输入导入使用独立数据库，不能作为真实对端注册、远程上报或 A/C 验收的证据。

#### Lite 节点名称与状态（T1、T4、T35、T40、T67、AT04）

根据 [ADR-0014](adr/0014-lite-node-presence.md)，`node` 和 `node.peers[]` 可各自携带
`presence` 对象。全空时省略以兼容原 v1 摘要。有值时参与内容摘要，保留在最新快照，
不写入有向路径历史帧。不用显示名做注册、鉴权、去重或查询历史的键。

| 可选字段 | 来源与边界 |
|---|---|
| `machine_name` | 首选本 Tailnet 的 `DNSName` 去掉后缀后的单个标签，其次取合法的 `HostName`。仅允许 1–63 个 ASCII 字母、数字和内部连字符，过滤凭据标记。禁止完整域名和 `peer_dns_name`。 |
| `online` | Tailscale `Online` 布尔值，false 表示采样时离线。缺失表示未知。`Active` 只用于链路活动。 |
| `key_expired` | `Expired` 为真或节点密钥在采样时已经到期才标记 true。过期对端的活动与路径未知，仍保留原在线字段。 |
| `key_expiry` | 有可用时间才记录为 UTC 时间戳。缺失不推断永不过期。 |

服务端先于采集器升级。旧采集器不提供上述字段，旧服务端可能拒绝带新字段的批次。

### 8.2 常驻私网 Web 接口（T1、T11、T40、T53、T54、T67、AT04、G07）

[ADR-0012](adr/0012-private-dashboard.md) 的面板使用独立的 `/api/web/v1/` 路径。
仅面板构建在同一个私网 Listener 提供以下接口，拒绝 Bearer、查询串、Host / TLS 不符或
WhoIs 不等于读取节点的请求。静态资源同样检查私网身份。Web Cookie 不能通过机器接口认证。

| 请求 | 用途和限制 |
|---|---|
| `GET /api/web/v1/session` | 发放或检查短期 Cookie，返回状态、CSRF 令牌和有效秒数。未初始化时向对应浏览器显示引导指纹，状态为 waiting、setup、login 或 authenticated |
| `POST /api/web/v1/setup` | 仅在本机授权对应指纹后提交用户名和密码，原子创建首个账户并消费授权 |
| `POST /api/web/v1/login` | 验证用户名和密码。成功建号或登录时轮换 Cookie 和 CSRF 令牌 |
| `POST /api/web/v1/logout` | 立即撤销当前会话并清除 Cookie |
| `GET /api/web/v1/snapshot` | 仅登录后读取绑定实例的最新视图，返回服务端时间、采集端和单向链路白名单字段 |
| `GET /api/web/v1/links/{id}/history` | 登录后读取该实例到当前可见对端的单向历史，返回前再次检查会话 |
| `GET /api/web/v1/topology`、`GET /api/web/v1/events` | 已登录私网会话的全网快照或事件投影，只含获准来源。顶层 `receiver_mode` 指明接收端身份 |
| `GET /api/web/v1/settings` | 私网管理员读取 `receiver_mode`、`report_seconds`、只读账号名列表 `readers`、本管理员会话数 `sessions` 和可选的监控库读数 `storage` |
| `POST /api/web/v1/settings` | 管理员提交 `previous_seconds` 和 `report_seconds`。10、15、30 秒可选，旧值不匹配时返回 409 |
| `POST /api/web/v1/accounts` | `action` 为 `owner`、`create`、`reset`、`delete`、`signout`。始终要求 `current_password`。除退出其他管理员会话外传 `username`，修改管理员、创建和重置另需 `new_password` |
| `GET /api/web/v1/local-full` | 私网管理员读取本机安装状态。仅 `ready` 附带本次预置编号 `offer` |
| `POST /api/web/v1/local-full` | 仅接受 `offer` 和 `current_password`。校验配对、管理员会话、来源、CSRF、密码和安装条件。202 仅表示已领取，须重新 GET 核实结果 |
| `GET /api/web/v1/host-collector` | 支持本机采集的私网宿主接收端返回 `state`。有授权时带 `agent_id` 和 `mode`，成功采样后可带 `last_sample` |
| `POST /api/web/v1/host-collector` | 管理员提交 `mode` 和 `current_password`。仅允许 `agent-lite` 或 `agent-full`，返回 202 后须另查首报 |

按 [ADR-0072](adr/0072-local-collection-and-rebind.md)，设置中的 `host_collection: true` 表示具备本机采集能力。启用状态另查 `host-collector`，取值为 `off`、`starting`、`collecting` 或 `unavailable`。管理员使用现有 `POST /api/web/v1/collectors/revoke` 撤销。只读会话、公网 Origin 和独立接收端不能授权。实时报文注册、申请和上报仍拒绝本机身份。本机写入只经过受保护的进程内采集器，最终写入前还会检查授权。

私网采集器摘要用 `local: true` 标明本机来源，其 `node_id` 必须等于接收节点。CLI 读取端请求名册时用 `X-Observer-Host-Sources: 1` 选择包含本机的结果，旧客户端继续看到网络来源。此请求头不参与授权。更换接收身份时，客户端以独立凭据使用现有申请、查询与注册接口。配对读取端还须完成新配对并能读回名册。注册 204 只确认绑定，不能替代首报。

链路的 `traffic_purpose` 取 `business`、`monitoring` 或 `mixed`。全网投影每个来源的 `usage` 按用途分别提供 `purpose`、`directions`、`measured` 及可选的 `traffic`。只聚合相同窗口的有效方向。`reports` 可选，包含 `start`、`end`、`last`、`requests` 和十进制字符串 `bytes`，表示本次运行最近 300 个秒桶内接收成功的私网上报请求体，含成功重传。缺项不能推断为零。统计口径见[用途统计](PRIVATE-RUNTIME.md#用途统计)。

按 [ADR-0071](adr/0071-server-full-install.md)，`state` 取 `unsupported`、`existing`、`unarmed`、`ready`、`installing`、`installed` 或 `review`。仅安装条件满足且本机管理员已授权时可提交当前 32 位小写十六进制编号。授权变化返回 409，密码错误返回 422，限流返回 429，无法确认领取时返回 503。断开或响应不明确时先查询，禁止自动重发。编号不能单独授予任何权限。面板不会传递主机口令、文件、服务名或命令，不提供 VPN 启停、登录、切换或原版迁移操作。公网入口拒绝此路径。

按 [ADR-0070](adr/0070-host-server.md)，私网设置和全网投影中的 `receiver_mode` 只读，`host` 表示宿主，`standalone` 表示独立节点。随快照返回的 `overview` 也沿用全网投影字段。旧服务可能省略此字段。快照链路的 `observer_server` 标识接收端方向，`host_receiver: true` 额外标识可能混有业务的宿主方向。该方向不计入纯业务统计。不能根据主机名、地址或流量推断这两个标记。网页设置接口拒绝提交 `receiver_mode`，只能在 Linux 本机按[模式切换步骤](SERVER-MODES.md)操作。

[ADR-0101](adr/0101-server-storage-pressure.md) 的 `storage` 仅供私网管理员读取。`read_at`、`measured_at`、`last_full_at` 为服务端 Unix 秒，后两项为 0 表示尚未取得读数、当前进程未记录上报写满。`attempt_failed` 表示上次检查失败，不能将保留的旧值当成当前状态。`paused` 表示最近一次待回写量触发了新批次保护。`database_bytes` 与 `reusable_bytes` 为逻辑主库和库内可复用空间，`main_file_bytes`、`wal_file_bytes` 为文件长度，`wal_pending_bytes` 为待回写页面字节数。`database_limit_mib`、`wal_threshold_mib` 为本机可选设置，0 表示未配置。禁止在 POST 请求修改这些字段。指标不进入遥测或公开接口。

[ADR-0056](adr/0056-private-settings-and-client.md) 仅在私网设置接口接受不超过 4 KiB 的 JSON。
登录响应 `viewer: true` 表示私网只读会话，可查看已授权的监控范围，不得审批、查看注册材料或访问管理员设置。
与公网 `read_only` 相互独立。管理员改密或改名使其全部会话失效。重置或删除只读用户撤销该用户的会话。
私网快照请求可附 `X-Observer-Overview: 1` 在同一次授权检查中请求 `overview`。全网投影不可用时仍能显示单来源快照。

浏览器 API 要求 `X-Observer-Web: 1`，禁用跨源读取。POST 校验精确 Origin 和
`X-CSRF-Token`。建号与登录只接受至多 2 KiB 的未压缩 JSON，字段为 `username`、`password`。
当前单个读取节点的 Web API 每分钟至多 60 次，建号和登录共用每分钟 5 次的预算，超限返回
429。口令操作共用并发限制。登录验证执行一次 Argon2id 计算，更新口令还要为新密码生成新盐与派生值，采用 16 字节随机盐、32 MiB、3 轮、并行度 1 和
32 字节派生值。服务端不保存明文密码。认证库绑定命名空间和读取节点。

引导凭据和登录会话分别最多保留 32 个，各自绝对有效期 15 与 30 分钟。引导授权最长 10 分钟。
服务端内存保存会话。Cookie 为 Host-only、HttpOnly、SameSite=Strict，路径为 `/`。方案 A 使用
`observer_private_a`，方案 C 使用带 Secure 的 `__Host-observer_private_c`。不自动续期。
前端只保存主题、语言和刷新周期，不将令牌或节点数据写入 Web Storage。登录后的管理员可按 8.5 节决定本服务的采集器申请。
注册仍由已批准的机器独立完成。Web 登录不授权 Manager、Runner 或控制面操作。

视图使用 `sampled_at`、`received_at`、`observed_at` 分别标注采样、首次入库和路径证据时刻。
`fresh_until` 取采样和接收时间的较早者，加两次已确认的采样周期（缺少确认时为 60 秒），路径还受独立 `path_until` 限制。
`reporting_until` 为接收时刻加 90 秒。缺少采样时间或超过有效期时不返回现行路径结论。
无注册时 `collector` 为 null，`links` 为空数组。面板不显示未绑定采集器的记录、
原始诊断、机器凭据、原始端点或控制面数据。

`collector` 与 `links[]` 分别直接投影上述四个可选字段，过期或缺少采样时间时只保留
`machine_name`。浏览器在停止刷新时继续检查 `fresh_until`，不延长任何在线或密钥结论。
密钥过期是独立标记，已过期节点数可与在线、离线或未知节点数重叠。

### 8.3 Lite 单向历史试行接口（T3、T11、T37、T40、T67、T68、T77、AT03–AT06）

依据 [ADR-0013](adr/0013-lite-link-history.md)。机器接口 `GET /api/v1/links/{id}/history` 只接受
绑定的独立读取身份和凭据。浏览器使用 8.2 节的会话接口。两者均校验私有通路、Host 和 WhoIs，
各限 12 次每分钟，Web 另计入总限额。`id` 是当前快照内对端的稳定 ID，方向固定为本机到对端。
禁止查询参数、跨目标或跨实例读取。不可见对端返回 404，无有效会话返回 401，限速返回 429。
当前没有独立的核心事件流、公网路由或反向推断。

| 返回字段 | 含义 |
|---|---|
| `source`、`target`、`observer_server` | 来源与目标的稳定 ID，布尔值标识监控链路 |
| `start`、`end` | UTC 窗口。默认滚动 24 小时，时间桶左闭右开 |
| `samples`、`clock_lead`、`excluded`、`limited` | 有效样本数、采样时间晚于接收时间的帧数、因过大或时钟超前被排除的帧数、是否触及查询上限 |
| `totals_ms`、`hours_ms`、`minutes_ms` | 整窗总计、按时间升序的小时桶及末尾一小时的 60 个分钟桶。分钟汇总不可用时返回空数组。每桶按状态分列毫秒数，未归属的时间计入 `gap` |
| `aggregated`、`finding` | 可选。是否使用小时汇总及是否有适用的单向历史诊断 |
| `change_count`、`changes` | 窗口内观察到的路径切换总数及最近 100 条，按时间升序。每条含 `from`、`to`、`previous`、`at` 和可空的 `return_after_ms` |

本节定义带完整采样元数据的常驻 Lite 时长统计。Full 扩展见 8.7。保留原始 `captured_at`、`received_at` 和选定路径证据时间。
已通过报文时间边界检查但采样领先接收超过 30 秒的帧保留回执，隔离出当前状态与区间累计。
小幅领先的历史帧须等服务端时间到达后才能参与统计。送达滞后不等于时钟偏差。
原始历史保留请求的精确 UTC 边界。原始采样及选路记录包含查询末端，流量增量要求
两次采样均在窗口内。探测与时间桶左闭右开。时长按相对窗口起点的毫秒偏移分桶，
整时归档仍按 UTC 小时处理。Web 校验保留原始 UTC 的小数秒精度，图表显示到毫秒。
Embedded 在同进程内按同一采样时刻计算事件的单调偏移，保留原始 UTC，不传输本地
时钟参考值。详见 [ADR-0040](adr/0040-embedded-sample-clock.md)（T37、T77、T78、AT06）。

连续区间要求启动和会话一致、序号相邻、无丢弃标记、单调与挂钟间隔均在 (0, 60 秒) 内且相差
至多 1 秒。单调时长按毫秒取整，裁剪到实测时间界限和桶边界。两端路径一致且证据在区间结束时
仍有效才归属 `direct_ipv4`、`direct_ipv6` 或 `peer_relay`。活跃但无法归属路径的时间记
`active_unknown`，两端空闲记 `idle`，其他可连续观测的区间记 `unknown`。`derp` 与 `mixed`
保留语义，Lite 不生成。切换时刻只确定在前后两次观测之间。恢复耗时基于连续观测中离开直连
进入中继至重新观察到直连的单调时间差。统计口径遵循 PRD 6.6。

依据 [ADR-0018](adr/0018-history-rollups.md)，上述机器和 Web 历史接口可追加 `/7d` 或
`/range/{start}/{end}`。后者使用规范十进制 Unix 秒，按 UTC 整点对齐，最多 365 天，
不允许未来窗口。来源选择、角色和限速对所有时段一致。原始查询至多读取最近 9,216 帧，
超过一天时至多 64,512 帧，包含窗口前至多 60 秒内的相邻证据。读取超时 8 秒。
自监控库版本 3 起，保留最多 7 天、全局最多 1,228,800 帧。状态及路径时间合计超过 32 KiB 的帧
仅保留缺口。重复回执不会增加样本。完整 UTC 小时结束后再等待一份样本有效期进行汇总，
修订号变化将使旧任务失效。每来源每小时至多 512 帧、512 个可见对端、4 MiB 输入与
4 MiB 序列化汇总，超限标记缺口。窗口起点早于原始保留期时统一使用已完成的小时汇总，
`limited` 也表示部分小时缺少有效汇总。分钟分布保留 90 天，小时与切换保留 365 天，
按小时分批清理。跨小时区间分桶裁剪，不从回执反推或从末样本外推。汇总不保留跨小时恢复计时状态。

依据 [ADR-0017](adr/0017-lite-diagnostics.md)，`GET /api/v1/diagnostics` 及
`GET /api/v1/collectors/{agent}/diagnostics` 复用独立读取端权限。Web 在授权快照的
`diagnostics` 字段读取同一被动投影。`state` 分别标识待采样、正常观测、上报失联、采样过期
或时间待核查。`findings` 与历史 `finding` 使用固定规则版本 `lite-1`，提供 `source`、
`target`、`start`、`end`、可选 `until` 及 `evidence`、`missing`、`confidence`、`action`。
R15 只接受有效期内的过期标记。R02 只计有连续证据的直连转中继事件。接口不触发探测。

私网面板按 [ADR-0093](adr/0093-private-diagnostic-evidence.md) 仅在 Full 的诊断页向
`GET /api/web/v1/collectors/{agent}/snapshot` 加单个 `X-Observer-Diagnostics: 1`。
与概览互斥，概览优先。主视角、Lite、Embedded、公网、忙或缺少新鲜快照时不依赖扩展。
`correlations` 可省略。返回时含 `version=links-1`、`at`（与响应的 `server_time` 一致）、
`state=observed|check_clock` 和 `findings`。每条结果只含规则、当前源、起止与失效时间、证据、
置信度、缺失项和固定建议。起止时间是证据边界，不能当成业务故障时长。

- R01 的 `evidence` 每个目标有 `field=active_fallback`、`start`（末次直连）和
  `first_relay`（首次 DERP）。在同一会话与计数器代内校对选路日志、双边计数差值和连续观测。
  按首次中继采样排序，以组内最早时间为锚，排除相邻时间接近但首尾超过 30 秒的连锁归并。
- R10 的 `start` 为对端上报截止时间。证据区间从 `evidence[0].start` 到本机本次采样，
  包含正向入站增量及 `receive_sequence` 或 `receive_heartbeat`。这是低置信度排查线索，
  不将控制面在线标志当作数据通路可达。相同时刻重复帧、过期、断档、补传延迟或身份变更均限制关联。
- R12 由面板按需读取 T46 的两段同方向汇总，在本地做 `compare-1` 对比，不改变 API 和报警设置。

按 T78 处理同一可信身份和统计窗口时，观测选择与增量计算独立。跨来源冲突保留证据，
重算后整窗替换，不能把重叠区间相加。Lite 入站仍拒绝无法提供依据的路径字节计数。

### 8.4 Lite 当前链路与拓扑试行接口（T1、T11、T15、T35、T37、T40、T67、AT04、AT05）

依据 [ADR-0015](adr/0015-lite-link-views.md)。`GET /api/v1/links` 和 `GET /api/v1/topology`
仅供已绑定的私网读取端使用，校验独立 Bearer、WhoIs、Host 和通路。禁止参数、路径别名和
跨实例查询。Web 继续使用 8.2 节的会话快照，不向浏览器下发机器凭据。响应禁止缓存。

| 字段 | 含义 |
|---|---|
| `server_time`、`sampled_at`、`fresh_until` | 服务端 UTC 时间、可空采样时间和截止时间，使用 8.2 节的观测窗口 |
| `source` | 唯一采集源的稳定节点 ID。尚未注册时为空字符串，此时 `links` 为空数组且不提供 `nodes` |
| `links[]` | 每个目标一条出向记录。`target` 为稳定 ID，`observer_server` 标识监控链路。`activity` 可为 `active`、`idle` 或 `unknown` |
| `path`、`evidence`、`confidence` | 活跃且有有效证据时返回 `direct_ipv4`、`direct_ipv6` 或 `peer_relay`，证据为 `observed`，置信度为 `medium`。其余情况均为 `unknown` |
| `observed_at`、`path_until` | 当前选定路径的证据时刻与截止时刻。后者不得晚于快照截止时间。证据缺失或过期时两者均为 null |
| `nodes[]` | 仅拓扑接口提供。每项为 `id` 和可选 `machine_name`。本机名称缺失时可回退至已验证的主机名。同名设备仍按 ID 分开 |

两个接口均只读当前实例的最近可见集合，不返回节点地址、认证和采集实例信息。快照过期保留
方向及名称，活动和路径改为未知。没有样本时不能根据可见性推断通信。查询与输出规模随可见
对端数线性增长，Web 在本地分页。多来源下仍按单个方向读取，各来源的对照见下节。

### 8.5 追加只写 Lite（T1、T2、T11、T35、T40、T54、T66–T68、T78、AT05、AT14、AT23）

按 [ADR-0016](adr/0016-private-collectors.md) 和 [ADR-0139](adr/0139-peer-collector-grants.md) 实施，限已固定 `server_tailnet_ip` 的常驻 Linux 私网服务。
原有注册和上报的 v1 载荷不变。每个新增实例使用独立凭据与 Agent ID、Instance ID。
不能在其他来源、服务或网络上复用。未启用此授权库的临时监听器不注册追加路由。

| 请求 | 来源和结果 |
|---|---|
| `POST /api/v1/collectors/verify` | 新节点通过固定通道发随机挑战 `{"value":"…"}`，不带凭据。服务端核对自身和连接来源后返回 `proof`，客户端检查与预期目标及来源相符 |
| `POST /api/v1/collectors/request` | 新节点在核对目标后提交独立 Bearer 和 `{"value":"…"}`，值为新增实例的命名空间键。返回 `agent_id` 和 `state`，状态仅为 `pending` 或 `active` |
| `GET /api/v1/collectors` | 原读取端的独立凭据和 WhoIs。仅返回 `server_time` 和已批准的 `sources`，含 Agent、实例、节点、名称、注册标志及采样与有效期，可为空数组 |
| `GET /api/v1/collectors/{agent}/links`、`/topology`、`/links/{peer}/history` | 同一原读取端，选择一个生效来源。响应按 8.3 和 8.4 节，方向为该来源到可见目标。旧版无前缀请求仍只读首次配对实例，该授权移除后返回 404 |
| `GET /api/web/v1/collectors/{agent}/snapshot`、`/links/{peer}/history` | 8.2 节登录会话。快照含 `roster`，除已批准来源外还可见待审 `pending` 和公开接入参数 `target`。默认 `snapshot` 同样包含清单 |
| `POST /api/web/v1/collectors/{approve,deny,revoke}` | 仅限原读取节点的已登录管理员，检查 Origin、会话和 CSRF，正文仅含 `{"agent_id":"…"}`。撤销也接受首次配对的完整 Agent ID。按申请和当前状态原子执行，成功返回 204 |

申请和挑战的值均为 64 位小写十六进制。首次生成随机 32 字节写凭据，并以小写十六进制发送。
以凭据文本的 SHA-256 摘要为 HMAC 密钥，绑定验证过的节点和目标，具体派生见
[collector.go](../internal/ingest/collector.go)。服务仅在独立授权库存摘要。匿名核对是已固定
Tailnet 内的一致性检查，不能替代双方的 WhoIs、路由和方案 C 的证书验证。
追加 Linux 只写端的旧版 LocalAPI 缺少稳定 Tailnet ID 时必须由该检查补全验证。
任何一端提供的显式 ID 冲突均拒绝。授权库内所有来源的私网注册及上报还须包含连接所用的节点地址。

新增 POST 只接受最多 512 字节的未压缩 JSON，拒绝多余或重复字段。申请与挑战分别有每分钟
300 和 2400 次的服务预算。最多 50 个并行申请和 50 个生效来源。10 分钟到期或拒绝后
不得重开。撤销与授权写入的最后一次校验串行。请求冲突返回 409，限额 429，非活动来源
查询返回 404。不同 Agent 单独计算上传速率。浏览器会话和历史读限额仍按 8.2、8.3 节执行。

首次配对的 Lite 授权按原实例和摘要一次性登记，与其他写入者共用同一撤销和替换流程。
只有兼容旧客户端的机器名册还可能带 `primary: true`，仅标识旧版无前缀请求对应的实例，不授予管理或写入特权。
面板和全网拓扑按明确的 Agent ID 区分来源。面板默认视图优先有新鲜样本的来源，无生效来源时保留空名册和管理入口。
选择视角不改变权限。撤销最后一个写入者也不影响原读取端登录，重启不会重授。

快照的 `links[].reverse` 只在目标有生效采集器且该实例可见当前源时存在。对象使用 8.4 节的
出向字段，`target` 指回当前源。独立校验采样和路径时效，不能按名称合并、相加时长或对称补齐。
查询时只保留所选来源的完整邻接表及其余各来源指回该节点的记录。历史帧仍共享全库上限。
撤销后旧实例退出视图，不删除原始数据。Lite 与 Full 的共存见 8.7。Embedded 的直接授权和一次性引导见 8.8。

### 8.6 私网授权与受限 Tunnel（T17、T39、T40、T53、T54、T76、AT13、AT23、AT29）

适用 [ADR-0020](adr/0020-tunnel-origins.md)。私网 `POST /api/v1/telemetry/fallback`
仅在服务进程显式允许加载 Origin 配置时注册。要求已登记的写身份、匹配的 WhoIs 和
当前启用的上报域名。请求为不超过 512 字节、不压缩、仅有一个字段的 JSON。
普通 Lite 发送 `host`。按 [ADR-0037](adr/0037-embedded-protected-fallback.md)，
Embedded 仅可发送 `embedded_host`，且必须有独立授权和宿主保护。两种键不能混用。
Full 和有核心关联的 Lite 不允许经公网写入。
值为客户端指定的规范 DNS 名称，不接受 URL、端口、重定向或路径。拒绝 Cookie 与跨源请求。
每分钟最多处理 120 个签发请求。

成功时仅向该私网写端返回 `host`、`agent_id`、`namespace`（已绑定目标的键）及
`token`。该 256 位随机值为本次备用路径专用，仅保存在内存中。服务端保留摘要，
每个身份一份，最长 1 小时。关闭、切换或重启上报监听及重新签发均使旧值失效。
撤销采集器时，即使摘要仍匹配也不能再写入。不得把响应打印到日志、存入遥测或复用私网写令牌。

独立上报 Origin 只接受上述备用凭据的 `POST /api/v1/telemetry/batch`。
载荷和 ACK 沿用 8.1，压缩和解压上限及每来源速率与私网上报共享相同约束。
`LatestDiagnostic.transport_mode` 表示采样时绑定的私网方案，实际投递通路由发送器
记为单独的通道事件。重试不会修改采样时间、私网命名空间、内容摘要和幂等键。

独立 Web Origin 的 `session` 与登录成功响应含 `read_only: true`，只允许登录、退出、
会话查询、只读快照及单向历史。会话 Cookie 为 `__Host-observer_tunnel_web`，必须为
Secure、HttpOnly、SameSite=Strict、Path=/。无初始设置、授权、管理或机器接口。
公开快照不含加入目标和待审请求。部署前提与撤销流程见 [Tunnel 说明](TUNNEL.md)。

### 8.7 Full 私网扩展（T17–T26、T35、T40、T54、T66–T68、T77、T78）

[ADR-0021](adr/0021-linux-full-telemetry.md) 约束的 v1 扩展，须先升级 Server。
`POST /api/v1/collectors/full/verify` 与 `POST /api/v1/collectors/full/request` 使用 8.5 的请求结构，
模式分别参与目标证明、身份派生与授权。Full 的 Agent 和实例为 `fc-` 与 `fi-` 加 32 位小写十六进制，
Lite 的 `lc-`、`li-` 保持不变。管理接口按模式接受相应标识，Embedded 授权另见 8.8。
同一节点的两种模式可各批准一份，分开注册、撤销、排队与上报。授权以服务端记录为准。
原读取端权限不转移。8.6 的公网读接口排除 Full，备用投递不接受 Full 或带 `core_ref` 的 Lite。

- 固定上游的 `agent-full` 被动快照按系统限制版本。Linux 使用 `linux`、`full-1`，Windows 见 8.9。
  [独立 Android Full](adr/0083-android-full-parity.md) 按 T29 使用 `android`。仅接受以下两组搭配。
  旧版 `full-android-1` 对应固定 v1.106.4，新版 `full-android-2` 对应 Windows Full 同一固定 v1.106.6 修订。
  同一队列中升级前已封装的请求保持原写入版本，接收端逐批核验。客户端界面的 Observer 版本与这里的写入版本分别记录。
  采集游标绑定平台，切换系统不可沿用原游标。接收端按系统、写入版本和核心修订组合核验。旧服务端需先升级，禁止伪装为 Linux 或 Embedded 兼容上报。
  应用只连接已核实的 Tailnet IPv4 对端的 8080 端口。首次申请和后续投递均核对接收端身份，账号、本机、网络或目标改变时隔离凭据和队列。
  `node.core` 含运行标识 `source_id`、
  可选的 `event_gap` 和按当前可见对端稳定 ID 索引的 `peers`。每项含正整数 `generation`、`selected` 及
  `paths`。四个必需键为 `direct_ipv4`、`direct_ipv6`、`peer_relay`、`derp`。
  每条路径显式携带无符号 64 位 `tx_bytes`、`rx_bytes`、`tx_packets`、`rx_packets` 累计值。
  未见计数时省略该对端。选择路径和实际流量独立，不能按选路分摊流量。
- 上限 512 个可见对端，每批最多 100 次选路变化。使用 `path.selected`、`path.changed`、
  `path.degraded`、`path.recovered`，只含观测到的变化，原因未知。事件不可晚于本次捕获，
  相距小于 60 秒。批次键序号为末事件序号，事件连续递增，空心跳单占一个序号。
  同一会话重复投递复用回执，内容冲突和重叠区间返回 409。重试不移动观测窗口。
- Linux 追加 Lite 可选择 `--match-core`，仅携带 `node.core_ref`，无计数、无事件。
  来源可标记 `mode`，旧 Lite 缺省兼容。链接的 `core: true` 表示核心观测，模式区分 Full 与 Embedded。一个方向有多个来源时
  `selection.observations` 返回各自的 Agent、模式、路径和观测有效时间。运行标识相同且方向一致
  才允许 `comparable`，仅有效证据可产生 `preferred`、`outcome`。冲突保留双侧证据。
  不改变用户选择的历史来源。反向只采纳对端自身观测。公开投影不输出原始核心标识。
- 最近 7 天内的原始 Full 历史增加 `traffic`。`paths` 按上述四类顺序给出区间增量合计，
  字节和包数以十进制字符串编码。无完整区间返回空数组。`intervals`、`covered_ms`、
  `breaks`、`resets`、`event_gaps` 分别描述有效区间、覆盖毫秒、不连续次数、计数异常及事件缺口。
  `events` 按事件发生时间升序返回最近 100 项，`events_limited` 标明截断或采样受限。
  窗口边缘不按比例分配流量。计数器源、会话、启动或对端世代变化均重建基线。
  跨出原始保留期的聚合查询仅返回时长，不补造流量或切换记录。

### 8.8 Embedded 私网扩展（D07、T31–T40、T66、T73、T78、AT08–AT10）

按 [ADR-0023](adr/0023-embedded-private-writer.md)，先升级读取端和私网服务端。服务端本机
`embedded-issue` 生成独立的私有配置和待批记录。授权库仅保存派生上报凭据的摘要。
沿用 8.5 的逐条批准、拒绝、撤销，Agent、实例为 `ec-`、`ei-` 加 32 位小写十六进制。
公网只读 Web 排除 Embedded，备用上报独立按 8.6 授权。不得把私有文件、直接令牌、摘要或内部标识做成网页下载。

- `POST /api/v1/collectors/embedded/verify` 仅允许私网无凭据随机挑战，单一 `value` 字段。
  应答 `proof` 按当前服务端、WhoIs 来源节点与 Embedded 域计算，详见
  [身份派生](../internal/ingest/collector.go)。直接签发仅限本机。令牌校验及密钥分离
  见[直接绑定](../internal/ingest/embedded.go)。使用原出站核对稳定身份、IP 与挑战，凭据只经
  已核对连接发送给指定目标，A/C 不互相回退。
- [ADR-0036](adr/0036-embedded-enrollment.md) 的两条私网 POST 均先核对挑战、WhoIs 和目标，
  沿用 8.5 的单字段 `value`、大小与速率限制。`embedded-bootstrap` 签发的邀请绑定节点，十分钟内可用一次。
  `/api/v1/collectors/embedded/bootstrap` 使用引导证明作为 Bearer，`value` 为设备新生成的
  上报凭据 SHA-256 小写十六进制摘要。事务同时消费邀请并创建待批记录，拒绝重复兑换。
  `/api/v1/collectors/embedded/bootstrap-state` 用机器凭据作为 Bearer，
  `value` 为机器命名空间键、一个点和原邀请 ID（`eb-` 加 32 位小写十六进制）。
  成功只返回 `agent_id` 和 `state`。兑换响应为 `pending`，查询为 `missing`、`pending` 或 `active`。
  仅 `active` 可以上报。丢失回执时先查询，失去凭据时撤销旧申请后重新签发，禁止从公网申请或查询。
- 仅接收已授权的 `agent-embedded`、`embedded-1` 和固定 MetaCubeX revision。允许 Android、
  Linux 和 Windows 的被动采样及自适应诊断。核心计数与切换使用 8.7 的字段。另要求 `node.underlay`
  仅含与快照同一时刻的 `sampled_at`、累计 `total_dials` 及其子集 `failed_dials`。拒绝原始
  拨号记录、错时计数、其他模式的实例和超出声明的能力。拨号数与业务包、RTT、丢包率分开。
- 私网快照仅在新鲜窗口提供 `collector.underlay`。反向边的 `mode: agent-embedded`
  使同节点上不同来源独立过期。没有新鲜证据时不借用其他采集器的心跳。

#### 主动测量（D05、T65、T79、AT31）

依据 [ADR-0038](adr/0038-embedded-adaptive.md)，`probe.completed` 仅随声明主动 RTT 能力的
Adaptive Embedded 核心批次上送。目标须属于当前观测，不得指向采集器自身或 Observer Server。
沿用来源、会话、核心、观测时间和递增序号校验。事件来源 `probed`，不携带路径切换对象、地址、报错或自由文本。

- `reason_code` 限 `direct_to_derp`、`high_rtt` 和 `focus`。`attributes` 恰好五个字符串。
  `method` 固定为 `disco`，`attempt` 为 1 到 3（重点测量只能为 1），`hourly_session` 为 1 到 12，
  `path` 表示测量路径，`outcome` 限 `received`、`timeout`、`unavailable`、`canceled`。
- 仅收到回包时可报告正数且不超过 3000 的 `rtt_ms`。无结果时路径未知、延迟缺失。
  链路历史以 `probes` 返回选定来源和方向最多 256 条最近原始尝试，按时间升序，
  截断时 `probes_limited` 为真。历史中无延迟显示为空，超时不填 0。
  不据此生成业务选路、持续时间、流量、反向证据或聚合归档 RTT。

### 8.9 Windows Full（D03、T18、T25、T28、T36、T40、T54、T66、T78）

按 [ADR-0024](adr/0024-windows-full-local.md) 复用 8.7 的核验、申请、审批和上报接口。
仅在 Windows 的增强核心能提供本机只读帧时，以 `windows`、`agent-full`、`full-windows-1`
组合上报。错配系统、核心版本或能力时拒绝。Windows 和 Linux 沿用独立的运行世代与计数范围。
没有核心帧时不能用普通客户端状态补齐。原版 Lite、Embedded 及旧服务端不会自动转为该模式。
本机用户私有目录内的写入凭据使用 DPAPI 并绑定目录。桌面摘要不包含原始状态、节点清单和密钥。
CLI 与开发包边界见[桌面说明](../desktop/README.md)。

## 私网上报调度和质量指标

依据 PRD T11、T37、T40、T67、[ADR-0056](adr/0056-private-settings-and-client.md)。私网批次回执的可选整数
`report_seconds` 只对兼容 Lite 或 Full 的当前实时批次生效。只接受 10、15、30，初始 30。缺失、无效、补传、公网
或 Embedded 回执不会改变计时器，也不能更改探测、VPN、目标或凭据。批次封装版本不变。
兼容采集器只在当前实时私网批次附加可选 HTTP 头 `X-Observer-Sample-Seconds`。仅接受单一 10、15 或 30。
私网面板返回可选 `sample_seconds`，匹配已提交快照的写入者、实例、采样时间、诊断标识和服务端接收时间 T2。
重复回执不能修改之前的周期。该短期记录不属于批次、业务事件或凭据，也不向公网备用通道传送。
最新快照与路径的有效期为两次已确认采样周期，缺少确认时沿用 60 秒。失联阈值独立保持 90 秒。
有向原始查询限制为单日 9,216 帧或一周 64,512 帧，较短周期可能提前达到原有全局留存上限。

拓扑按来源和方向给出可选 `quality.traffic` 与 `quality.probes`。前者只使用同一核心最后一对连续有效快照，
以十进制字符串传输加密收发字节、包数。后者取最近一小时，详情在所选时段独立计算 `probe_stats`。
同一来源和方法最多取最近 256 条并标记 `limited`。按 `timed_out / sent × 100` 计算 `loss_percent`，
`sent = received + timed_out`。未发送、不可用、取消计入 `excluded`。分母为零时比例为 null，完全没有样本时不返回统计。
成功回显按实测路径使用最近秩法计算 P50/P95/P99 毫秒，Full ICMP 的路径始终为未知。不得用未配对的字节差替代业务丢包。
每组 `jitter_ms` 按观测时间计算相邻有效 RTT 的平均绝对差，少于两次回应为 `null`，相邻值相等可实测为零。旧响应可无此字段。

[ADR-0095](adr/0095-probe-window.md) 补充私网拓扑可选的 `quality.interval_probes`。在当前方向的
`(traffic.start, traffic.end]` 内取本批次完成的已上报探测，仅给出 `method`（Full 的 `icmp` 或 Embedded 的 `disco`）、
`first`、`last`（UTC 完成时间）、`received`、`timed_out`。后两项之和为正数，分别不超过一小时内同方向同方法的回应、超时计数。
须同时通过来源、会话、启动、连续序列、时钟和计数代际检查。窗口不完整、小时查询截断、没有合格记录或目标是接收端时不返回。
计数不参与流量扣减或选路归因。仅为读取时投影，不上传本机体检记录，不改变上报协议和旧客户端。

## Observer 版本与中继名称

按 [ADR-0080](adr/0080-observer-versions.md) 和 [ADR-0081](adr/0081-observed-relays.md) 扩展 D04、T11、T30、T37、T40、T67 对应的 v1 私网传输。

- 当前进程采集的私网批次可带单值头 `X-Observer-Client-Version`。服务端对有效版本在成功提交且未隔离后返回 `X-Observer-Server-Version`。仅允许 [版本白名单](../pkg/protocol/observer_version.go) 中最多 32 字节的短编号或版本标签。缺失、重复、非法均按未知。注册、公网备用和上一会话的补传不携带版本。版本不写入批次、不参与摘要或授权，原 `agent_version` 含义不变。
- 客户端只用当前目标、当前会话、及时且最新的已确认样本更新服务端版本。Windows 管道 `TOV1` 至 `TOV6` 与同序号 `TOF` 请求体相同，协商后才允许返回 `V` 加 32 字节零填充的版本。只有完整合法的帧可作回执。普通 `K` 不附版本。Linux 服务的 `StatusText` 只接受当前活动主进程最近 90 秒的有效版本记录。
- 私网管理员的 `roster.server_version` 和 `roster.sources[].client_version` 分别表示接收端和该采集器最新快照的版本。监控库 v5 只在最新快照写入可选的 `observer_client_version`。未获选的新旧会话、重复和隔离批次不能改写，授权撤销后不再展示。
- Full 本机只读请求附带 `X-Observer-Relays: 1`。私网写入端从当前有效批次的成功响应中收到这个能力头后，后续快照可带 `node.core.peers[peer].relay_name`，选路事件可带 `path.previous_relay` 和 `path.current_relay`。同机 Full 直接启用。私网只读命令查询方向和历史时显式请求同一能力，旧读端仍取原格式。
- 命令行的链路列表在已核实的当前中继后显示 `via` 和短名。历史查询按 UTC 时间单列带有中继名的选路事件，切换前后各取该时刻的名称。没有名称的事件仍计入总数。
- DERP 只取成功写入所在连接的节点短名，可加区域代码组成 `区域/节点`。设备中继只取已核实中继设备的短名。短名最多 63 个 ASCII 字母、数字或内部连字符，区域代码最多 16 个字符。禁止端点、完整域名、凭据与节点公钥。当前名称须与活跃且新鲜的同向 Full 观测一致。历史事件各自保留当时的名称，证据不全则省略。流量和心跳按类别聚合，不归给当前中继。

## 采集器上报详情

[ADR-0110](adr/0110-private-collector-health.md) 对应 T35、T40、T64、T66、T67、T77 和 T78。持续采集的私网批次在有效的当前版本头之外可带单值 `X-Observer-Queue-Health`。格式为 `1/<pending>/<discarded>/<sample_failures>`，共 7 至 34 字节。三个数均为十进制 uint32，零只写 `0`，不允许符号、前导零、附加分段或多个值。缺失、非法或无法表示时整组缺省，不影响合法批次的接收。注册、单次上报、前一进程批次的重放和公网备用不带此头。

- `pending` 取出队首时排在它之后的批次数，不包括本次发送。它是读取时的队列深度。
- `discarded` 统计本次进程对此目标已提交的过期、字节限额和页限额淘汰及单批超限。正常 ACK 和回滚不计。已在途的批次仍可能得到确认。
- `sample_failures` 累计未得到有效样本的实际采集尝试。错过周期、内部缓存清理、进程取消和上传重试不计入。三个值均不能用于推断网络丢包。

服务端将规范值随获选快照保存到现有 JSON 容器的可选字段 `observer_queue_v1`。不改批次、幂等摘要、凭据或数据库版本。重复、隔离、过期会话与乱序批次遵循原有快照选择，后续获选快照缺少信息时不沿用。私网管理员的 `roster.sources[].delivery` 随已有回执提供 `received_at`，可选 `cache`、`queue` 三项计数和只在为真时提供的 `clock_warning`、`event_gap`。采样时间仍用同一行的 `sampled_at`。时间警告不接受客户端自行声明。无样本时省略详情。不向拓扑、普通节点接口、查看账号和公网只读端投影此字段。

按 [ADR-0111](adr/0111-private-clock-receipts.md) 增加两组独立的可选证据。

- `delivery.delivery_delay_ms` 是服务端接收本快照的时间减去快照采样时间，以毫秒表示，可能为负。该值不校正历史，也不能代替业务 RTT。
- `delivery.clock` 只对同一快照提供。时间均为 UTC。`measured_at` 为上一轮 t3，`evaluated_at` 为读数计算时间，`until` 为 t3 后 90 秒的排他截止时间。`clock_offset_ms` 为服务端时间减采集端时间。`clock_uncertainty_ms` 为半个往返时间加 1 毫秒余量和 100 ppm 老化参考。显示时从计算时刻继续老化。偏差绝对值超过 30 秒或不确定度超过 5 秒时提示核对时钟并降低相关诊断置信度。无可信交换、重启或失效后省略数值，不能用缺省值当作零或回填事件。

## Full 被动连接质量

依据 [ADR-0075](adr/0075-passive-link-quality.md) 的 D04、T11、T37、T40、T77 和 AT06。两个方向独立观察，入站指对端发往本采集器。

1. 新版 Full 桌面和写入端在现有只读 `GET /localapi/v0/observer/full` 请求附加 `X-Observer-Passive: 1`。旧读者仍取得原响应。新版核心仅为可见且未过期的对端给出已结算的累计接收位置数、缺口数、有效心跳回应总数和近期 RTT。无业务内容、原始序号、会话密钥或端点地址。
2. 每个传输密钥周期从首个通过原有验证的包开始。缺口要等至少高出 64 个序号的包到达才结算。超大跳变、重建窗口或没有后续包时不推算。只对当前首选路径的已有 Disco 心跳计时，直连 IPv4、直连 IPv6 和设备中继分别统计。发现、MTU、手动 Ping、UDP 保活探查和 DERP 时延不计入。
3. 私网 Full 回执的 `passive_v1: true` 表示支持接收。只在当前会话最新、及时、未隔离、已核实的回执后启用。已排队的批次保持原内容和摘要。同机写入端由同一版本的接收端直接读取。Lite、Embedded 和公网备用不使用此扩展。
4. 上报字段为 `node.core.peers[peer].passive`。必填 `since_ns` 是上一帧的单调时钟偏移。必填 `positions` 是新结算的总位置数，`missing` 是其中的缺口数，均为 uint32。可选 `path` 与 `rtt_us` 成对出现，只含本区间同一路径末段最多 24 个新增回应，单个值为 1 至 10,000,000 微秒。`limited` 为真表示只保留了部分新回应。两类样本都缺失时省略对象。探测预算和主动事件独立。
5. 服务端再次核对相邻帧的会话、启动、核心来源、端点代次和计数连续性。起点必须精确匹配上一帧，采样间隔小于 60 秒。重放与补传按原帧去重。监控库 v5 的 `link_frames.passive` 只保存实际样本，最多 256 KiB，沿用原始帧保留期。旧记录和小时汇总不生成被动数据。
6. 私网拓扑的 `quality.passive` 使用最近的连续区间，详情的 `traffic.passive` 使用所选窗口内完整区间。`loss_percent` 为各区间缺口之和除以位置之和乘 100，分母为零时为 `null`。每种路径分别用最近秩法计算心跳 RTT 的 P50、P95 和 P99。抖动只对同段内相邻 RTT 的绝对差求均值，跨区间不连算，无相邻对时为 `null`。保活、长乱序及发送端丢弃都会影响估算，无法确定具体业务的丢包率。主动超时比例始终另列。
