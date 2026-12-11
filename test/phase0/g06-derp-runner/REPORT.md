# Phase 0 技术准入验证报告（G06：DERP Runner 最小权限、同 Revision 校验与 `T80` 自动回退状态机）

> 模板依据：[TEMPLATE.md](../TEMPLATE.md)  
> 规范依据：[PRD.md](../../../PRD.md)（`D10`、`T40`、`T48–T52`、`T58`、`T70–T72`、`T80`、`AT16–AT18`、`AT20–AT21`、`AT32`、`G06`）与 [DERP.md](../../../docs/DERP.md)（第 1–5 节）

- **Gate ID**：`G06`
- **日期**：2026-12-10（2026-12-11 增补 Debian 13 公网 `derper` 部署与 TLS/STUN 可达性实测）
- **状态**：`IN_PROGRESS`（本地状态机、崩溃重启恢复、9 动作白名单、端口/证书矩阵、同 revision 校验及 `T40` 脱敏单元测试已通过 `-race` 验证，且真实公网主机 `derper` 自定义 TCP/UDP `28454` + Let's Encrypt 外部可达性已完成实测并在测试后立即停机；剩余阻塞为 Runner 自身 `--verify-clients` 成员校验、DNS-01 ACME 客户端与 `T80` 真机联调，属 Phase 4 实现内容）
- **关联 PRD ID**：`D10`, `T40`, `T48`, `T49`, `T50`, `T51`, `T52`, `T58`, `T70`, `T71`, `T72`, `T80`, `AT16`, `AT17`, `AT18`, `AT20`, `AT21`, `AT32`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `tailscale`（`derper` + 同机验证 `tailscaled`） | `https://github.com/tailscale/tailscale.git` | `v1.106.4` (`495fc46e0376ace00c2c941cafd9d43a7be01e73`) | 已于 [ADR-0001](../../../docs/adr/0001-pin-upstream-commits.md) 锁定；3.1/3.2 采用纯标准库原型，3.3 在真实主机运行官方 `derper` 实测（测完已停机） |
| Phase 0 原型实现 | 本地受控目录（仅 Go 标准库） | [state_machine.go](state_machine.go)、[runner_policy.go](runner_policy.go)、[derp_runner_test.go](derp_runner_test.go) | 零外部依赖，未修改 `go.mod` / `go.sum`；已对齐允许 TCP DERP 与 UDP STUN 共享同端口号及 `-http-port=-1`/`-stun` 渲染 |
| 测试硬件 / OS / 工具链 | Linux `x86_64` 沙箱 / Go `1.26.1 linux/amd64` + Debian 13 实测节点 | 3.1/3.2 离线确定性测试；3.3 真实 Debian 13 公网节点（无 `-verify-clients` 临时探活，测完已关闭） | Runner 自身 `-verify-clients`、ACME DNS-01 签发与 `T80` 端到端联调归属 Phase 4 待测项 |

### 状态机与隔离拓扑概览

```mermaid
flowchart TD
    D["Draft -> Validated -> AwaitingApproval"] -->|"Manager HTTPS / CLI 审批"| AP["Approved -> Deploying -> Verifying"]
    D -->|"Server 越权 / HTTP 或 Tunnel 通道 / 摘要篡改"| REJ["拒绝: ErrUnauthorizedApprover / ErrInsecureApprovalChannel / ErrPlanDigestMismatch"]
    AP -->|"本机关键健康失败"| RB["RollingBack -> RolledBack"]
    AP -->|"首次部署 Map 未发布"| AB["安全中止 Failed: 不伪造旧版本"]
    AP -->|"自动条件发布"| PUB["Publishing -> Monitoring -> AwaitingCommit"]
    AP -->|"仅导出 Patch"| MAN["AwaitingManualPublish"]
    MAN -->|"未合入超时"| CAN["Cancelled: 不触碰现有服务"]
    MAN -->|"管理员核对至少 2 节点传播"| PUB
    PUB -->|"T80 确认超时且本机仍健康"| RB
    PUB -->|"Map 回滚遇 412 或控制面失联"| RBP["RollbackPending: 保持本机服务并记录补偿步骤"]
    PUB -->|"Manager HMAC-SHA256 提交确认"| COM["Committed -> Completed"]
```

---

## 2. 验证步骤与复现命令

全部单元测试与竞态检查均在仓库根目录离线执行，使用可注入时钟（`fakeClock`）与临时目录（`t.TempDir()`），无真实凭据、无长 `time.Sleep`、无明文回退：

```text
gofmt -l test/phase0/g06-derp-runner/
go vet ./test/phase0/g06-derp-runner/...
go test -race -cover -v -count=1 ./test/phase0/g06-derp-runner/...
```

---

## 3. 实测数据与原始证据

### 3.1 本地验证结果汇总（2026-12-10 实测）

- **`gofmt -l test/phase0/g06-derp-runner/`**：无未格式化文件（退出码 `0`）。
- **`go vet ./test/phase0/g06-derp-runner/...`**：零告警通过（退出码 `0`）。
- **`go test -race -cover -v -count=1 ./test/phase0/g06-derp-runner/...`**：`PASS`，耗时 `3.185s`，语句覆盖率 **`84.5%`**。

| 测试用例 | 覆盖范围与验收项 | 实测结果 |
|---|---|---|
| `TestAll17StatesReachableAndValid` | 验证 [DERP.md](../../../docs/DERP.md) §5.1 全部 17 个状态可达且状态枚举完备 | `PASS` (0.32s) |
| `TestApprovalActorChannelTamperAndReplay` | `AT16`/`D10`/`T52`：拒绝 `ApproverServer`、拒绝 `ChannelTailnetHTTP`/`ChannelPublicTunnel`、拒绝角色-通道错配、过期/篡改摘要、审批重放；审批后修改计划触发 `ErrPlanDigestMismatch` | `PASS` (0.22s, 10 subtests) |
| `TestCommitConfirmationValidation` | `T80`/`AT21`：拒绝心跳替代、拒绝 `ApproverServer` 签发、拒绝伪造 HMAC-SHA256 签名、拒绝目标/摘要不匹配与过期确认、拒绝重放（含重启后）、超时后晚到确认触发回滚、提交后健康告警不误回滚 | `PASS` (0.15s) |
| `TestCriticalLocalHealthFailureImmediateRollback` | `T72`/`T80`：升级期关键本机检查失败（10s 内）不等待 5 分钟窗口，立即进入 `RollingBack` → `RolledBack` 恢复旧版本与旧配置摘要 | `PASS` (0.05s) |
| `TestT80DeadMansSwitchTimeoutDespiteGreenHealth` | `AT21`/`T80`：`Monitoring` 与 `AwaitingCommit` 阶段即使本机健康检查为绿色，到达 `ConfirmDeadline` 仍自动回滚 | `PASS` (0.13s, 2 subtests) |
| `TestCrashRestartDiskRecovery` | `AT21`/`AT32`：原子持久化 `RecoveryPoint`（临时文件 + `Sync` + `os.Rename`）；模拟 Runner 崩溃停机跨越截止时间后 `RecoverFromDisk` 立即执行回退；未超期重启保持原截止时间不顺延 | `PASS` (0.14s, 2 subtests) |
| `TestFirstDeployAbortNoFakePreviousVersion` | `AT32`：首次部署禁止传入或伪造 `PreviousVersion`；Map 未发布前失败/超时安全中止为 `Failed` 且不进入 `RollingBack`；Map 已发布且回滚成功时仅清理候选 | `PASS` (0.09s) |
| `TestAwaitingManualPublishTimeoutAndFlow` | `AT20`/`AT32`：导出 Patch 进入 `AwaitingManualPublish` 不启动旧服务回滚倒计时；人工合入超时仅中止候选为 `Cancelled`（不触碰现有服务）；合入确认要求至少 2 个获准节点；HTTP `412` 冲突中止并要求重审批 | `PASS` (0.16s, 2 subtests) |
| `TestMapPublishedRollbackPendingOnFailure` | `AT21`/`AT32`：Map 已发布但控制面不可达或返回 `412` 时转入 `RollbackPending`，保持本机运行中继不盲目停止，并生成结构化 `ManualCompensationSteps` | `PASS` (0.12s, 2 subtests) |
| `TestRunnerActionWhitelistAndInjectionBlocks` | `AT17`：严格校验 9 动作白名单（`preflight`、`install`、`configure`、`start`、`stop`、`healthcheck`、`upgrade`、`rollback`、`remove`）；拦截自由 Shell、元字符（`;`、`|`、`&`、反引号、`$()`）、`..` 路径穿越、越界目录、未固定镜像、宿主机 Docker Socket 挂载及非受管宿主机服务 | `PASS` (0.01s, 31 subtests) |
| `TestDERPDeploymentSpecMatrixAndSameRevision` | `PRD 9.5.1`/`AT18`：校验 `900–999` Region ID、有效域名（拒绝纯 IPv4/IPv6 与 Cloudflare Tunnel/HTTP 反代）、端口范围与防冲突、非 `443` 端口强制 `-certmode=manual`、`CertModeLetsEncrypt` 下非空 `cert_dir` 的 Shell 元字符与受管根目录约束校验、同 git revision `tailscaled` 校验、本机 Unix Socket 路径及禁用 `--verify-clients` 拦截 | `PASS` (0.01s, 27 subtests) |
| `TestZeroSecretLeakageInSummaryErrorsAndDisk` | `T40`/`AT24`：验证合成 DNS-01 API Token、Tag Auth Key 与 PEM 私钥在命令参数、摘要、持久化磁盘 JSON 与 `PlanDigest` 中零明文泄漏 | `PASS` (0.02s) |
| `TestConcurrentStateMachineRaceSafety` | 并发 `State()` / `RecoveryPoint()` / `RenderSanitizedSummary()` / `Tick()` 在 `-race` 下零数据竞争 | `PASS` (0.60s) |
| `TestEdgeCasesAndRecoveryPaths` | 补充覆盖首次部署 Map 已发布后的崩溃恢复清理、预审批修改、自定义 `ManagedRoot` 与边界错误 | `PASS` (0.13s, 3 subtests) |

### 3.2 脱敏输出摘要示例（合成测试数据）

```text
job_id=job-redaction resource_id=derp-900 state=Validated is_upgrade=true
target_version=v1.106.4-495fc46e previous_version=v1.106.3-11223344
region_id=900 hostname=derp-tyo.example.com derp_port=8443 stun_port=3478
cert_mode=manual cert_dir=/var/lib/tailnet-observer-derp/certs/region-900 acme_provider=cloudflare-dns-01
derper_revision=495fc46e0376ace00c2c941cafd9d43a7be01e73 local_tailscaled_revision=495fc46e0376ace00c2c941cafd9d43a7be01e73
tailscaled_socket=/var/lib/tailnet-observer-derp/verifier/tailscaled.sock verify_clients=true
derper_args=-hostname=derp-tyo.example.com -a=:8443 -stun-port=3478 -certmode=manual -certdir=/var/lib/tailnet-observer-derp/certs/region-900 -verify-clients
dns01_api_token=[REDACTED] verifier_tag_auth_key=[REDACTED] private_key_pem=[REDACTED]
```

---

### 3.3 真实 DERP 节点部署实测（2026-12-11）

3.1 / 3.2 全部基于本地状态机与合成数据。本节在真实公网主机上部署 `derper`，验证「节点可被公网客户端连上」这一 `G06` 的核心前提。

**环境**（真实地址按 `docs/TESTING.md` 第 5.2 节第 4 条脱敏为占位符）：

| 项 | 取值 |
|---|---|
| 主机 | Debian 13 (`trixie`) / `linux/amd64`，NAT 后（内网地址 + 公网弹性映射） |
| 公网入口 | `DERP_HOST`（弹性 IP，入站经 NAT 映射可达） |
| 域名 | `derp.example.com`，灰云 A 记录，不经过任何七层代理 |
| 证书 | Let's Encrypt，由现网 Traefik 的 ACME `dns-challenge` resolver 签发（非自签、非 CF Origin） |
| 端口 | TCP `28454`（DERP 数据面）+ UDP `28454`（STUN） |

**前置条件实测**（部署前必须逐个确认，缺一即不可用）：

1. **公网入站可达性**。同批候选主机中，一台的 NAT 映射**仅支持出站**——本机监听后外部 `TCP connect` 直接失败，且与未开放端口表现完全一致，无法用于 DERP。另一台 `TCP` 与 `UDP` 均能从外部收到回包，方可选为宿主。此结论只能靠外部探测得出，靠 `ip addr` 或安全组配置无法判断。
2. **STUN 需要 UDP**。仅放行 TCP 时 DERP 数据面可连，但 NAT 穿透探测全部失败，客户端会绕开该中继。
3. **证书必须由公共 CA 签发**。现网 Traefik 的默认兜底证书是 Cloudflare Origin Certificate，它只被 Cloudflare 代理链路信任，灰云直连的 `tailscaled` 不认，**不能用于 DERP**；必须取得 Let's Encrypt 等公共 CA 的证书。

**部署命令**（证书由 Traefik 的 ACME resolver 签发后提取，`derper` 以 manual 模式加载）：

```bash
/root/go/bin/derper \
  -a :28454 -http-port -1 -stun -stun-port 28454 \
  -hostname derp.example.com \
  -certmode manual -certdir /root/infra/derp/certs \
  -c /root/infra/derp/derper.conf
```

**实测结果**：

```text
# 监听
udp   *:28454  derper
tcp   *:28454  derper

# 启动日志
STUN server listening on [::]:28454
No mesh key configured
derper: serving on :28454 with TLS

# 外部 TLS 握手（从异地主机发起）
TLS OK  subject=derp.example.com  issuer=Let's Encrypt YR2  notAfter=2027-03-11
```

**由此确认**：`derper` 可在真实公网主机上以自定义端口 + 公共 CA 证书对外提供 DERP 服务，且 STUN 与 DERP 数据面同时可达。

**一条值得复用的工程结论**：证书可以完全复用现网反向代理的 ACME resolver（Cloudflare DNS-01），无需为 `derper` 单独配置 ACME 客户端；但**域名必须与该 resolver 所属的 DNS 账号一致**——不同 Cloudflare 账号的 zone 使用不同的 NS 对，跨账号时 resolver 的凭据没有目标 zone 的写权限，DNS-01 挑战根本发不出去。

> **安全处置确认（2026-12-11）**：上述部署命令未传 `-verify-clients`（`No mesh key configured`），仅作为验证公网端口可达性与公共 CA 证书的**临时探活运行**；测试采集完成后**已立即关闭公网主机上的 `derper` 进程**，未留存开放中继。生产或 Phase 4 任何持久节点均须按 `T48`/`T50`/`AT18` 强制挂载 `-verify-clients`。

**本节未覆盖**：Runner 九动作的自动化编排、同 revision `tailscaled` 的 `-verify-clients` 成员校验、`T80` 确认超时自动回退、以及由 Runner 自身完成的 DNS-01 签发（本次复用现网 Traefik）。以上均属 Phase 4 实现内容，本节只证明节点侧可行。同时已依据本节实测对齐 [runner_policy.go](runner_policy.go)：允许 TCP DERP 与 UDP STUN 共享同端口号（如 `28454`），并在 `RenderDerperArgs` 补充 `-stun` 及自定义端口时的 `-http-port=-1`。

## 4. 准入结论与遗留风险

- **状态 / 结论**：`IN_PROGRESS`（离线单元与故障注入全部 `PASS`，且**真实公网 DERP 节点已部署并验证外部可达，测试后已关停**；剩余阻塞为 Runner 自身编排与 `--verify-clients` 成员校验，均属 Phase 4 实现内容）
- **已完成验证边界**：
  - [state_machine.go](state_machine.go) 完整实现并验证 17 状态迁移、`Manager` 独立 HTTPS/CLI 审批隔离、计划摘要锁定、HMAC-SHA256 提交确认防重放、`T80` 限时自动回退、原子落盘恢复点与崩溃重启补偿、`RollbackPending` 人工补偿清单。
  - [runner_policy.go](runner_policy.go) 完整实现并验证 9 动作白名单、命令/路径/容器/服务越权拦截、`PRD 9.5.1` 端口与 `-certmode=manual` 矩阵（对齐允许 TCP DERP / UDP STUN 同端口号及 `-http-port=-1`/`-stun` 渲染）、同 git revision `tailscaled` Unix Socket 校验及 `T40` 凭据脱敏。
  - **真实公网部署**：`derper` 在 Debian 13 主机上以 `-certmode=manual` + 自定义 TCP/UDP `28454` 启动，证书为 Let's Encrypt（复用现网 Traefik 的 ACME DNS-01 resolver 签发），从异地主机发起 TLS 握手验证通过；STUN 与 DERP 数据面同时可达（见 3.3，临时无 `-verify-clients` 探活实例测后已关停）。
  - **可复用性**：DNS-01 证书签发链路已证明可直接复用现网反向代理的 ACME resolver，无需为 `derper` 单独配置 ACME 客户端；前提是域名与 resolver 所属 DNS 账号一致。
- **遗留待实测阻塞项**：
  1. 在目标主机上实测 `derper --verify-clients` 连接同机同 revision `tailscaled` Unix Socket 的真实准入（合法 Tag 节点放行、非成员拒绝、验证端失联 fail-closed 行为，覆盖 `AT18`）；
  2. 由 **Runner 自身实现**完成 DNS-01 签发（本期证书链路借道 Traefik，Runner 内的 ACME 客户端与原子热加载/续期告警仍未实测，`T48`、`T50`）；
  3. Runner 九动作端到端编排与 `T80` 超时回退的真机验证；
  4. 多节点 DERP Map 更新后的客户端传播效果验证（`AT20`、`AT21` 中依赖控制平面写入与传播的部分；其中 ETag/`If-Match`/`412`/HuJSON 保留已由 `G05` 3.3 独立验证）。
- **后续处理 / 关联文档**：待 Phase 4 落地时在本目录补充 `//go:build e2e` 实测日志与 `internal/manager`、`internal/runner` 正式包；不作为本阶段已完成实机 E2E 的替代证明。
