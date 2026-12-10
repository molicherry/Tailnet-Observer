# Phase 0 技术准入验证报告（G06：DERP Runner 最小权限、同 Revision 校验与 `T80` 自动回退状态机）

> 模板依据：[TEMPLATE.md](../TEMPLATE.md)  
> 规范依据：[PRD.md](../../../PRD.md)（`D10`、`T40`、`T48–T52`、`T58`、`T70–T72`、`T80`、`AT16–AT18`、`AT20–AT21`、`AT32`、`G06`）与 [DERP.md](../../../docs/DERP.md)（第 1–5 节）

- **Gate ID**：`G06`
- **日期**：2026-12-10
- **状态**：`IN_PROGRESS`（本地状态机、崩溃重启恢复、9 动作白名单、端口/证书矩阵、同 revision 校验及 `T40` 脱敏单元测试已通过 `-race` 验证；真实 Linux VPS `derper --verify-clients` 与实时 Cloudflare DNS-01 端到端验证待真实 VPS 环境执行）
- **关联 PRD ID**：`D10`, `T40`, `T48`, `T49`, `T50`, `T51`, `T52`, `T58`, `T70`, `T71`, `T72`, `T80`, `AT16`, `AT17`, `AT18`, `AT20`, `AT21`, `AT32`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `tailscale`（`derper` + 同机验证 `tailscaled`） | `https://github.com/tailscale/tailscale.git` | `v1.106.4` (`495fc46e0376ace00c2c941cafd9d43a7be01e73`) | 已于 [ADR-0001](../../../docs/adr/0001-pin-upstream-commits.md) 锁定；本阶段离线验证采用纯标准库原型 |
| Phase 0 原型实现 | 本地受控目录（仅 Go 标准库） | [state_machine.go](state_machine.go)、[runner_policy.go](runner_policy.go)、[derp_runner_test.go](derp_runner_test.go) | 零外部依赖，未修改 `go.mod` / `go.sum` |
| 测试硬件 / OS / 工具链 | Linux `x86_64` 沙箱 / Go `1.26.1 linux/amd64` | 离线确定性测试（可注入 `Clock` + `t.TempDir()`） | 真实 Linux VPS 公网域名 + Cloudflare DNS-01 实测待环境就绪后补充 |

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

## 4. 准入结论与遗留风险

- **状态 / 结论**：`IN_PROGRESS`（离线单元与故障注入全部 `PASS`，待真实 VPS 端到端验证完成后方可在 Phase 0 评估 `PASS`）
- **已完成验证边界**：
  - [state_machine.go](state_machine.go) 完整实现并验证 17 状态迁移、`Manager` 独立 HTTPS/CLI 审批隔离、计划摘要锁定、HMAC-SHA256 提交确认防重放、`T80` 限时自动回退、原子落盘恢复点与崩溃重启补偿、`RollbackPending` 人工补偿清单。
  - [runner_policy.go](runner_policy.go) 完整实现并验证 9 动作白名单、命令/路径/容器/服务越权拦截、`PRD 9.5.1` 端口与 `-certmode=manual` 矩阵、同 git revision `tailscaled` Unix Socket 校验及 `T40` 凭据脱敏。
- **遗留待实测阻塞项（Pending VPS Environment）**：
  1. 在真实 Linux VPS（固定 `tailscale v1.106.4` 二进制/容器）上实测 `derper --verify-clients` 连接同机同 revision `tailscaled` Unix Socket 的真实准入（合法 Tag 节点放行、非成员拒绝、验证端失联 fail-closed 行为，覆盖 `AT18`）；
  2. 在独立测试域名与最小权限 Cloudflare DNS Zone Token 下实测自定义端口（如 TCP `8443`）的外部 DNS-01 ACME 签发、原子证书热加载/重启与续期告警（`T48`, `T50`）；
  3. 结合 `G05` 控制平面沙盒联动验证官方 Policy HuJSON 保留注释、ETag/`If-Match` 与 `412` 冲突中止及多节点转发传播验证（`AT20`, `AT21`）。
- **后续处理 / 关联文档**：待 VPS 环境就绪后在本目录补充 `//go:build e2e` 实测日志与 `internal/manager`、`internal/runner` 正式包落地；不作为本阶段已完成实机 E2E 的替代证明。
