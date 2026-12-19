# TESTING.md — 测试策略、性能基准与发布准入规范

## Phase 3A Linux Full 定向回归

依 [ADR-0021](adr/0021-linux-full-telemetry.md) 和 [验证方案](PHASE3A-FULL.md)，分别执行根模块、
独立 Go 模块、上游补丁、Web 与浏览器测试。在根目录运行 `go run -mod=readonly ./scripts/build-linux-full -race`，
再运行 `go test -mod=readonly -count=1 -tags=integration ./scripts/build-linux-full` 核实实际 ZIP。
使用[慢链路分包传输](PHASE3A-FULL.md#慢链路分包传输)时，构建命令增加 `-transfer-dir NAME`，
集成测试命令末尾增加 `-args -full-transfer-dir NAME`。它会验证同一目录中整包的内容、每卷的
长度和原始字节区间、摘要清单及多余文件。省略参数只检查默认整包。
在 `integrations/tsnetserver` 下运行
`go test -race -mod=readonly -tags=ts_omit_logtail -run '^TestCollectorJoinAndPinnedReadback$' .`，
用内存网络和临时 SQLite 检查首次授权、过期基线、业务与监控分账、重传和撤销后读取。
[本地记录](../test/phase3a/LOCAL-2026-12-14.md)和[隔离 Docker 记录](../test/phase3a/DOCKER-2026-12-14.md)
分别描述合成数据与实机证据。AT01–AT06、AT12、AT14、AT24、AT30
须按对应范围保留实机、对照、迁移和故障记录，继续使用下文第 3 节性能门槛。

### 原版客户端迁移与回退

按 [ADR-0022](adr/0022-linux-full-migration.md) 和 [迁移指南](../deploy/full/MIGRATION.md) 区分三层证据。

1. `go test -race -count=1 ./cmd/observer-migrate` 使用合成身份和模拟的 systemd 管理器检查
   备份先后、错误拒绝、试用时限、崩溃重入、原启动状态、人工撤回和回退失败处理。
2. [Linux Full CI](../.github/workflows/ci.yml) 使用 `integration,migrationlab` 构建独立测试文件。
   仅在断网、无能力、根文件系统只读的临时 Linux amd64 容器运行，使用独立的 root 私有
   `/lab` 内存盘。核对文件锁、私有模式、原子写入、Unix 对端、故障后从持久记录恢复。
   该环境不连接宿主服务管理器，不使用网络身份或 TUN。详见[离线演练记录](../test/phase3a/MIGRATION-2026-12-15.md)。
3. AT12 实机验收另需在明确获准的可恢复主机验证实际登录、重启、超时、原服务与业务恢复。
   不在普通 CI 中切换真实客户端，不上传身份、授权链接、原始服务输出和备份。

## Phase 2 定向回归

T17、T40、T53、T76、AT13、AT23 的本机回归执行
`go test -race ./pkg/sdk ./internal/lite ./internal/server`。其中
`TestDeliverySwitchAndPrivateRecovery` 使用模拟私网故障和回环 TLS，验证排队、限流退避、
幂等批次及私网恢复。隔离 Linux 容器另见 [Tunnel 实测步骤](../test/phase2/TUNNEL-2026-12-14.md)。
只有在明确授权后才运行公网检查。常规 CI 不申请节点、签发证书或发布路由。

按 T11、T37、T40、T54、T75、T77、T78、AT05、AT06、AT27、AT30，
执行 `go test -race ./internal/diagnostics ./internal/history ./internal/storage ./internal/server ./internal/lite ./cmd/observer-cli`，
再在 `integrations/tsnetserver` 中执行 `go test -race -tags=ts_omit_logtail ./...`。
重点检查方向与凭据隔离、跨小时裁剪、迟到修订、汇总清理、失联与过期、计数器重叠和切换、新旧库升级。
浏览器测试按 [Web 说明](../web/README.md) 验证首次建号、暂停刷新、基础诊断、7 天与自选窗口。
[实网 C](SCHEME-C-FIELD-TEST.md) 须单独核对动态身份、证书、入网和清理。
模拟数据与真实网络结果分开记录。

> 状态：Phase 0 测试体系规划  
> 权威依据：[PRD.md](../PRD.md)（第 12、13 节；`G01–G08`、`AT01–AT35`）

---

## 1. 测试分层与真实性红线

- **核心原则**：严禁使用 UI 模拟数据替代系统级真实集成测试；所有 `AT01–AT35` 验收必须保留环境、版本、输入、步骤、实际输出与失败证据。
- **测试分层**：
  1. **单元测试**：协议编解码、4 时间戳时钟估计（`T77`）、多采集器仲裁与同源计数器去重（`T78`）、HuJSON 局部保留与 ETag 冲突检测、状态机转换（`T80`）、敏感字段白名单（`T40`）、Tailscale 回环入站边界（`T81`）。
  2. **故障注入测试**：队列满载溢出、磁盘缓慢/满载、Server/Manager 失联、Tunnel Origin 越权请求、伪造代理头、TLS 降级拦截、HTTP 412 并发编辑冲突、`T80` 确认超时与进程重启恢复。
  3. **多端联调与真机实测**：Linux/Docker/Windows x64 完整客户端、未 root Android 实机增强版 FlClash APK、真实官方 Tailscale 控制平面与 VPS `derper` + 同机 `tailscaled` 验证。

---

## 2. Phase 0 技术准入追踪（`G01–G08`）

| Gate | 验证聚焦 | 归档路径 |
|---|---|---|
| `G01` | 官方核心与 MetaCubeX 分支实测选路归因与逐对端逐路径计数 | `test/phase0/g01-core-hooks/` |
| `G02` | Mihomo 代理拨号、UDP、多出站、懒启动、重载生命周期与 `T81` 回环入站转发 | `test/phase0/g02-mihomo-lifecycle/` |
| `G03` | 未 root Android 实机无 UI 订阅直配、tsnet 上报、防回环、`T81` 反向访问、省电、A/C 验证 | `test/phase0/g03-android-flclash/` |
| `G04` | Windows x64 服务、官方签名 `wintun.dll`、RDP、无人值守、卸载与签名清单 | `test/phase0/g04-windows-full/` |
| `G05` | 官方 Tailscale 控制平面登录、A/C（关闭官方 HTTPS/MagicDNS）、OAuth scope、HuJSON/ETag | `test/phase0/g05-controlplane/` |
| `G06` | Runner 最小权限、同 revision `tailscaled`、DNS-01/自定义端口、`T80` 自动回退 | `test/phase0/g06-derp-runner/` |
| `G07` | Manager 独立 HTTPS/CLI 审批、Origin 隔离、路由验证、时钟/缓存故障注入 | `test/phase0/g07-isolation/` |
| `G08` | 三种接入模式内存/CPU/吞吐/电量/磁盘基准测量并冻结正式定量指标 | `test/phase0/g08-benchmarks/` |

---

## 3. 性能基线测量规范（`PRD 12.1`）

在 50 个逻辑节点、≥ 10 个并发活跃客户端、每活跃客户端 ≤ 10 条活跃链路基准下，采用**同版本开启 vs 关闭 SDK 对照组**实测：
- Agent Lite 常驻内存（目标 ≤ 30 MiB）；
- Full/Embedded SDK 额外内存（目标 ≤ 15 MiB）与稳态额外 CPU（目标 ≤ 单核 1%）；
- Server 常驻内存（目标 ≤ 150 MiB）；
- 网络吞吐损失（目标 ≤ 3%）与队列满/HTTP 超时不阻塞数据面；
- Android 真实设备前后台电量对比与省电自适应验证。

所有 Phase 0 冻结后的量化门槛变更必须通过 ADR 审批，禁止静默放宽或删除测试。

---

## 4. `AT01–AT35` 系统验收追踪矩阵

| 验收 ID | 级别 | 核心验证层级 | 归属测试域 / 目录 | 关键失败判定证据 |
|---|---|---|---|---|
| `AT01` | P0 | 集成 / 真机实测 | `test/phase0/g05-controlplane/`、`internal/controlplane` | 关闭官方 HTTPS/MagicDNS 时 A 正常、C 公共 CA 正常、三端互通失败即不通过 |
| `AT02` | P0 | 集成 / 网络对照 | `test/phase0/g01-core-hooks/`、`pkg/sdk` | 路径类型与独立抓包/状态不一致或无证据填充 |
| `AT03` | P0 | 单元 / 集成 | `internal/diagnostics`、`pkg/sdk` | 初次协商与直连退化混淆、Mixed 重复计数 |
| `AT04` | P0 | 单元 / 集成 | `internal/diagnostics` | 未知/失联外推为直连或未剔除 Ephemeral 节点 |
| `AT05` | P0 | 单元 / 集成 | `internal/diagnostics` | 凭第三节点编造路径、陈旧 Full 覆盖新鲜 Lite |
| `AT06` | P0 | 单元 / 故障注入 | `pkg/protocol`、`internal/diagnostics` | 合并探测协议、超时当 RTT、离线误判为时钟偏差 |
| `AT07` | P0 | 集成 / 真机实测 | `internal/diagnostics`、`pkg/sdk` | MTU 黑洞或 MagicDNS/FakeIP 冲突未展示真实证据 |
| `AT08` | P0 | 集成 | `upstream/mihomo`、`pkg/sdk` | 多出站共享 `tsnet` 生成重复逻辑节点 |
| `AT09` | P0 | 真机 E2E（未 root Android） | `test/phase0/g03-android-flclash/` | 改动 FlClash UI、任务泄漏、TUN 递归回环 |
| `AT10` | P0 | 集成 / 安全测试 | `pkg/sdk`、`internal/server` | 换目标自动转发旧凭据/历史队列、未授权公网备用、日志泄漏凭据 |
| `AT11` | P0 | 真机 E2E（Win10/11 x64） | `test/phase0/g04-windows-full/`、`desktop/` | 服务/驱动/`wintun.dll` 失败、要求关闭防护、清单验签失败 |
| `AT12` | P0 | 集成 / 实机 | `cmd/observer-migrate`、`cmd/observer-agent-full`、`desktop/` | 迁移失败未恢复旧服务或强行合并不同节点历史 |
| `AT13` | P0 | 故障注入 | `pkg/sdk`、`internal/server` | 未授权回退公网、认证失败触发回退、队列未有界补传 |
| `AT14` | P0 | 单元 / 故障注入 | `pkg/sdk`、`internal/storage` | 乱序/重启导致重复计数、死锁或无记录缺口 |
| `AT15` | P0 | 集成 / 部署测试 | `deploy/`、`internal/server`、`internal/manager` | Server/Manager 共享凭据库、Manager 接入 Tunnel |
| `AT16` | P0 | 安全渗透 / 单元 | `internal/manager`、`test/arch` | Server 伪造批准、审批重放或计划变更后旧授权生效 |
| `AT17` | P0 | 安全单元 / 集成 | `internal/runner` | Runner 接受任意 Shell/路径/容器操作 |
| `AT18` | P0 | 集成 / VPS 实测 | `test/phase0/g06-derp-runner/`、`internal/runner` | 端口/Map 不一致、非 443 未用 `-certmode=manual`、成员校验失效 |
| `AT19` | P1 | 集成（P1 验收） | `internal/controlplane`（Headscale） | Headscale 验证端不可达时出现 fail-open 匿名中继 |
| `AT20` | P0 | 集成 / API 实测 | `internal/manager`、`internal/controlplane` | 丢失 HuJSON 注释、未用 ETag/`If-Match`、412 未中止 |
| `AT21` | P0 | 故障注入 | `internal/runner`、`internal/manager` | 确认超时未回退、覆盖外部变更或无 `RollbackPending` |
| `AT22` | P0 | 集成 / 单元 | `internal/diagnostics`、`internal/manager` | 未被使用标为已验证、月度流量告警缺失 |
| `AT23` | P0 | 安全单元 / 集成 | `pkg/sdk`、`internal/server` | 允许伪造 CGNAT、TLS 降级 A/HTTP、公网注册未拒绝 |
| `AT24` | P0 | 单元 / 安全扫描 | `pkg/sdk`、`internal/server` | 私钥/Auth Key/Token/业务内容进入遥测或导出 |
| `AT25` | P0 | 性能基准对照 | `test/phase0/g08-benchmarks/` | 超过 `12.1` 冻结阈值或队列满阻塞数据面 |
| `AT26` | P0 | 故障注入 | `internal/storage` | 直接拷贝 WAL、长读/分批删除锁死或磁盘满崩溃 |
| `AT27` | P0 | 端到端 / 前端 | `cmd/observer-cli`、`web/` | A 依赖官方 HTTPS/MagicDNS、HTTP 下复制无降级 |
| `AT28` | P0 | CI / 发布审计 | `.github/workflows/`、`docs/UPSTREAM.md` | 缺失 SHA-256/签名清单/SBOM/GPL 对应源码 |
| `AT29` | P0 | 安全集成 | `internal/server`（Tunnel Origin） | 公网身份访问注册/策略/诊断/Manager |
| `AT30` | P0 | 单元 / 并发压测 | `internal/diagnostics`、`pkg/protocol` | 同源计数器重复累加或冲突未标记 |
| `AT31` | P0 | 单元 / 集成 | `pkg/sdk`、`internal/server` | Passive 发探测、Survey 无预算上限或未取消 |
| `AT32` | P0 | 状态机 / 故障注入 | `internal/runner`、`internal/manager` | 首次无旧版伪造回退、人工 Patch 误触发回滚 |
| `AT33` | P0 | 真机 E2E（未 root Android） | `test/phase0/g03-android-flclash/` | 原 UI 改动、订阅直配失效、未隔离目标凭据 |
| `AT34` | P0 / P1 | 安全审计 / 集成 | `internal/manager`、`internal/server` | 复用审批会话、明文审批、P1 Webhook SSRF 未拦截 |
| `AT35` | P0 | 单元 / 真机 E2E（Mihomo/FlClash） | `upstream/mihomo/`、`test/phase0/g02-mihomo-lifecycle/`、`test/phase0/g03-android-flclash/` | 新建第二节点、放行非回环/域名/`allow-lan`/Funnel、TUN 递归回环、关闭 `observer` 中断转发、重载句柄泄漏 |

---

## 5. 测试编写、构建标签与覆盖率细则

### 5.1 Go 构建标签隔离

| 运行模式 | 构建标签 | 触发方式 | 适用测试类型 |
|---|---|---|---|
| **默认本地 / CI 测试** | 无标签 | `go test -race ./...` | 纯单元测试、Go AST 边界守卫（`test/arch`）、基于 `httptest` / 内存队列 / 临时目录的快速确定性测试 |
| **集成测试** | `//go:build integration` | `go test -tags=integration -race ./...` | Docker Compose 拓扑、受控本地 `tailscaled`、SQLite 并发压测与真实控制平面沙盒联调 |
| **真机端到端测试** | `//go:build e2e` | `go test -tags=e2e ./...` | 未 root Android 实机 FlClash APK、Windows x64 实机驱动/服务安装、VPS 真实 DERP 部署演练 |

> **红线**：不带标签的 `go test ./...` 严禁依赖外网、Tailscale 真实账号、Docker Daemon 或人工交互，必须离线秒级完成。

### 5.2 测试编写工程规范

1. **表驱动与独立上下文**：状态机、协议校验、诊断规则（`R01–R15`）与边界条件优先采用表驱动测试（`t.Run(...)`）；所有并发与异步队列测试必须通过 `go test -race`。
2. **零外部副作用与假时钟**：
   - 文件与 SQLite 测试统一使用 `t.TempDir()` 与独立内存/临时库文件；
   - `T77`（时钟偏移/迟到聚合）与 `T80`（DERP 5 分钟确认超时自动回退）必须通过可注入时钟接口测试，严禁在单元测试中使用长 `time.Sleep`。
3. **核心红线必测项**：
   - 凡涉及遥测、队列、日志、导出的包，必须包含构造含 `tskey-` / `token` / 私钥 / 业务载荷的测试输入并断言输出中零明文泄漏（`T40`）；
   - 凡涉及客户端切换目标或 TLS 校验的包，必须验证「换目标不复用旧凭据/队列」与「错误证书拒绝且不降级 HTTP」。
4. **测试数据脱敏**：测试固件、黄金输出与示例日志严禁出现真实用户的 Auth Key、Agent Token、私钥、生产域名或真实公网 IP（使用 RFC 5737 / `.example.com` / 占位符）。

私网面板测试见 [Web 指南](../web/README.md)。默认 Go 测试覆盖鉴权、原子建号、请求限额、
时效与数据隔离。另行构建前端并使用 `integration,observer_web` 标签，在独立的非安全上下文
测试完整浏览器流程。仅在测试进程中模拟 WhoIs。真实 tsnet 和方案 C 公共 CA 验收另行记录。

节点名称和状态按 [ADR-0014](adr/0014-lite-node-presence.md) 验证。复测时同时核对
本机和对端，按稳定 ID 对照 `tailscale status` 的机器名及 JSON 中的在线和密钥字段。
需要区分在线且空闲、离线且密钥已过期、字段缺失和快照过期。只保留汇总。
见[方案 A 节点名称与状态验证记录](../test/phase2/NODE-PRESENCE-2026-12-14.md)。

T15 按 [ADR-0015](adr/0015-lite-link-views.md) 检查单采集端到多个对端的有向关系。
监控与业务方向分开计数，只有单侧快照时反向保持未观测。切换视图、筛选和翻页不得批量读取历史或触发探测。
实网与合成数据的验证范围见[方案 A 有向链路视图验证记录](../test/phase2/LINK-VIEWS-2026-12-14.md)。

按 [ADR-0016](adr/0016-private-collectors.md) 检查 T1、T2、T35、T54、T67、T78 和 AT05 子集。
根模块使用 `go test -race ./...` 覆盖不同节点同名、独立实例、并发申请、过期、重复提交、
授权撤销与入库的顺序、反向缺失与独立过期。`integrations/tsnetserver` 中运行
`go test -race -tags=ts_omit_logtail -mod=readonly ./...`，验证匿名目标核对失败时不会发送凭据，
确认批准、只写上报与原读取端按来源读回。前端测试见[面板说明](../web/README.md)。
用 `go test -race -count=3 -run '^TestFullLiteRosterAndRotation$' ./internal/server`
检查 50 个同名合成来源的独立写入和视角、受限可见性及满额时的实例轮换。
实网用[接入步骤](PRIVATE-RUNTIME.md#多采集器接入)核对原读取端、第二台 Lite 和撤销结果，
参见[方案 A 多采集器接入验证记录](../test/phase2/MULTI-COLLECTORS-2026-12-14.md)。
多台 Lite 的通过记录不证明 Full、Embedded 同核心冲突仲裁、流量计数器去重或全量 AT05 通过。

### 5.3 模块覆盖率最低基线（自 Phase 1 生效）

| 包路径 | 最低语句覆盖率建议 | 说明 |
|---|---|---|
| `pkg/protocol`、`internal/diagnostics` | **≥ 80%** | 协议编解码、幂等键、时钟估计与诊断规则核心逻辑 |
| `internal/manager`、`internal/runner` | **≥ 80%** | 审批校验、HuJSON/ETag 冲突、`T80` 回退状态机与白名单边界 |
| `pkg/sdk`、`internal/server`、`internal/storage` | **≥ 70%** | 非阻塞队列、拨号隔离、Tunnel Origin 路由过滤、SQLite WAL 热备与分批清理 |

> 覆盖率指标用于发现未覆盖分支，严禁通过无断言占位测试或跳过/放宽断言来刷高覆盖率（`AGENTS.md` 第 1 节）。


