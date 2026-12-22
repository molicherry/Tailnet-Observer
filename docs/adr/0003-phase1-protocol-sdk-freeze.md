# ADR-0003: Phase 1 `pkg/protocol` 与 `pkg/sdk` 接口冻结及 Phase 0 基础件收敛

- **状态**：Accepted
- **日期**：2026-12-11
- **关联 PRD ID**：`D04, D06, D07, D10, T11, T26, T31, T33, T37, T40, T44, T45, T54, T67, T73, T75, T77, T78, T79, T81, AT13, AT24, AT31, AT35, G01, G02, G03, G05, G06, G07`

## 1. 背景与问题

Phase 0 已于 `G01–G08` 原型验证后有条件退出（`CONDITIONAL_EXIT`，见 [PHASE0-EXIT-REVIEW.md](../PHASE0-EXIT-REVIEW.md)）。进入 Phase 1 时，仓库面临三类必须一次性收敛的工程问题：

1. **Phase 0 重复基础件分散在测试包中**：`T40` 敏感凭据脱敏逻辑在 `test/phase0/g05-controlplane`、`g06-derp-runner` 与 `g07-isolation` 中存在三份实现；`Clock`/`FakeClock` 与 `T77` 时钟估算在 `g06` 与 `g07` 重复定义；`IsTailnetIP`/`IsFakeIP` 位于 `g07` 测试包内，无法被后续 `internal/*` 或 `pkg/sdk` 直接复用。
2. **协议契约与解耦配置需在代码层冻结**：`docs/PROTOCOL.md` 定义了 `schema_version = 1`、`T77` 四时间戳时钟修正、`T78` 双侧仲裁优先序与单调计数器去重键、15 类观测事件、凭据互斥与目标命名空间隔离，以及 `T81` 提出的 `observer` 与 `proxies[].inbounds` 解耦要求，需要在零外部重依赖的 `pkg/protocol` 中落地为不可变契约与校验逻辑。
3. **SDK 数据面解耦与资源预算需固化**：Phase 0 `G01` 验证了不调用不稳定的 `(*tsnet.Server).Sys()` 亦可观测 MagicSock 路径切换（见 [ADR-0001](0001-pin-upstream-commits.md)）；`pkg/sdk` 必须冻结显式观测/拨号注入接口、严格持锁零 I/O 的内存与磁盘双层有界队列、以及禁止降级的方案 A/C 遥测拨号器。

## 2. 备选方案

### 方案 1：继续将公共基础件留在 `test/phase0/*` 或引入第三方序列化/队列依赖
- 优点：Phase 1 短期改动量略少。
- 缺点 / 风险：违背包边界规范（`pkg/*` 不应依赖 `test/*`），继续制造重复脱敏规则和时钟漂移逻辑；引入外部依赖增加许可证与二进制体积风险（`PRD 11.4`）。

### 方案 2：以纯 Go 标准库收敛至 `pkg/protocol` 与 `pkg/sdk`，并冻结配额与注入边界
- 优点：零新增第三方运行时依赖（`go.mod` 保持极简）；`test/phase0/{g05,g06,g07}` 通过委托/类型别名保持全部既有行为与回归测试；`test/arch/boundary_test.go` 可直接在 AST 层面强制隔离 `pkg/protocol`、`pkg/sdk`、`internal/*` 与 `InsecureSkipVerify` / `*.Sys()`。
- 缺点 / 风险：Phase 1 需一次性完成结构校验、反压策略、磁盘 spool 损坏容错与边界守卫测试。

## 3. 决策与理由

采纳 **方案 2**，在 `pkg/protocol` 与 `pkg/sdk` 中冻结以下设计决策：

1. **纯 Go 1.26 标准库实现**：Phase 1 `pkg/protocol` 与 `pkg/sdk` 仅使用 Go 标准库（`net/netip`、`net/http`、`crypto/tls`、`compress/gzip`、`encoding/json`、`regexp`、`sync`、`time`、`os` 等），不修改 `go.mod`。
2. **Phase 0 共享基础件收敛到 `pkg/protocol`**：
   - `pkg/protocol/redact.go`：统一幂等 `RedactSecrets`（含自定义 extra secrets 优先长度排序 + PEM 私钥、`tskey-*`、`obs_*` Token、Bearer、CF API Token、URL Userinfo、URL Query 凭据、JSON/Text KV 敏感键，以及 `[REDACTED]` 占位符保护确保严格幂等）、`RedactError`（保留 `errors.Is` sentinel 语义且禁止 `Unwrap()` 泄漏原始字符串）与 `SecretString`。
   - `pkg/protocol/clock.go`：统一 `Clock`、`MonotonicClock`、`RealClock`、`SessionClock`、`FakeClock`、`MonotonicOffsetFrom` 与 `T77` 双向时钟交换估计器（`ClockEstimator`、`ComputeExchange`、`EventTimeEvaluation`、`SessionDuration`）。
   - `pkg/protocol/netaddr.go`：统一 `IsTailnetIP`（`100.64.0.0/10` + `fd7a:115c:a1e0::/48`）、`IsFakeIP`（`198.18.0.0/15`）、`IsLiteralLoopbackIP`、`ValidateServerTailnetIP`、`ParseStrictPort` 与 `ParseLiteralLoopbackHostPort`（服务 `T81` 回环入站边界）。
   - `test/phase0/{g05,g06,g07}` 改由 `pkg/protocol` 提供底层实现，保留既有导出类型/签名与金标准测试兼容性。
3. **冻结 `pkg/protocol` v1 契约、配额与解耦配置**：
   - 协议版本协商：`CurrentSchemaVersion = 1`，允许窗口 `[1, 1]`（严格对齐 [VERSIONING.md](../VERSIONING.md)），跨版本或损坏负载返回 `ErrUnsupportedSchemaVersion` / `ErrInvalidBatchPayload`。
   - 解码与批量硬配额（`PRD 12.1`）：单批最多 `MaxBatchEvents = 512` 条、单节点诊断发现上限 `MaxDiagnosticFindings = 64`、未压缩 JSON 解码上限 `MaxUncompressedBatchBytes = 4 MiB`（通过 `io.LimitReader` 防止 zip-bomb 内存放大）、传输批建议体上限 `MaxEncodedBatchBytes = 1 MiB`。
   - 采集与缓存默认配额：内存有界队列默认 `DefaultMemoryQueueEvents = 1024`，磁盘持久化队列上限 `DefaultDiskSpoolBytes = 64 MiB`、`DefaultDiskSpoolRetention = 24h`（按严重度分级丢弃与 `GapRecord` 间隙上报）。
   - `observer` 与 `proxies[].inbounds` 解耦（`D07, T44, T73, T81, AT35`）：`EmbeddedTailscaleConfig` 将 `Observer` 与 `Inbounds` 定义为完全正交的独立字段，并显式强制规则校验：**禁止**将入站开启状态与 `observer.enabled` 绑定，禁止放开非回环/域名目标与未授权入站端口。
4. **冻结 `pkg/sdk` 正式注入接口与隔离客户端**：
   - **只读非阻塞采集与显式注入**：通过 `MagicSockObserver`、`MagicSockConnInjector`、`SystemDialFunc` 与 `UnderlayDialBinding` 接收上游事件及 Underlay 拨号绑定；严格禁止在 `pkg/sdk` 生产代码中调用 `(*tsnet.Server).Sys()`。
   - **持锁零 I/O 的内存 + 磁盘队列**：`BoundedQueue.Enqueue` 仅在持有队列互斥锁时修改内存环与间隙记录，解锁后通过非阻塞 1 槽信号通道唤醒后台 flusher 落盘（或由显式 Flush 接口触发），并按 `target_namespace` 校验磁盘 spool 文件，损坏行/外源命名空间行隔离丢弃且记录告警间隙。
   - **方案 A/C 严格 TLS 遥测拨号器**：`NewVerifiedHTTPClient` 严格禁止 `InsecureSkipVerify` 与 HTTPS→HTTP 重定向降级；支持 `ServerTailnetIP` 显式直连拨号同时保留原始 HTTPS 域名 `ServerName`/`Host`；显式拒绝 FakeIP `198.18.0.0/15` 目标；`FallbackController` 控制有限次数公网备用回退并在 Tailnet 恢复后立即切回。
   - **目标切换凭据/队列彻底隔离**：`TargetIsolatedClient.SwitchTarget` 按 `sha256(control_url | tailnet_id | server_base_url | channel)` 分区，旧队列 `Seal()`、清零/丢弃旧凭据与连接池并递增 `epoch`，任何迟到 Ack/事件无法跨目标串流。

## 4. 影响与合规核查

- **受影响模块**：`pkg/protocol`、`pkg/sdk`、`test/phase0/{g05,g06,g07}`、`test/arch/boundary_test.go`、`docs/PROTOCOL.md`、`docs/ARCHITECTURE.md`、`docs/ROADMAP.md`。
- **安全与隐私边界影响**：强化 `T40`/`AT24` 幂等脱敏与错误防泄漏、`T81`/`AT35` 入站回环静态规则、以及 AST 层对 `pkg/sdk` 禁止调用 `*.Sys()` 与全局禁止生产代码 `InsecureSkipVerify` 的硬守卫。
- **上游许可与兼容影响**：零新增外部依赖，完全保持 MIT / Apache-2.0 / BSD-3-Clause 兼容边界，且不修改 `upstream/` 既有补丁链。
- **对应验收测试更新**：收敛并覆盖 `T40, T77, T78, T79, T81, AT13, AT24, AT31, AT35` 对应单元测试与 AST 边界测试；`G02`/`G05` 端到端实测仍待 Phase 2 `observer-server` / `observer-agent-lite` 与外部设备联调解锁。
