# DERP.md — DERP 自动部署、条件发布与回滚规范

> 本文说明公开 DERP 的设计基线。已实现的内网预览见[私有中继部署与测试](zh-CN/PRIVATE-DERP.md)和 [ADR-0086](adr/0086-derp-product-boundary.md)。它只在已有 Tailnet 内转发，不修改策略或官方 DERP Map。客户端按对端的可选传输控制见[使用指南](zh-CN/PRIVATE-PATH.md)与 [ADR-0089](adr/0089-full-private-path.md)，Manager 不接受客户端选路请求。
> 权威依据：[PRD.md](../PRD.md)（第 9 节；`D08`、`D10`、`T46`、`T48–T52`、`T58`、`T70–T72`、`T79`、`T80`）

---

## 1. 安全域与审批隔离

1. **Server 与 Manager 隔离（`D10`, `T52`, `T70`）**：
   - `Observer Server` 仅拥有向 `Manager` 提交计划草案与读取脱敏任务状态的权限，不持有 Tailscale Policy OAuth 写凭据或 Runner 控制密钥。
   - `Manager` 高风险审批（部署、升级、变更 DERP Map、停止、下线）仅能通过以下两种可信方式完成：
     1. **Manager 独立 Tailnet HTTPS Web 审批页**（自有域名 + 公共 CA + 仅 Tailnet 监听 + 独立管理员密码/TOTP）；
     2. **Manager 主机本机 CLI 审批**：`observer-derp-manager approve <plan-id>`（默认方案 A 未配置 HTTPS 时的唯一审批方式）。
   - **禁止明文 HTTP Web 审批**，禁止通过 `Server` Cookie 或 `cloudflared` Tunnel 代理审批。

---

## 2. Runner 约束与同机成员验证（`9.3`, `9.5`, `9.6`）

- **部署前提**：用户自有 Linux VPS、有效域名（不支持纯 IP 部署，不放在 Cloudflare Tunnel/HTTP 代理后），首次手工引导安装 Runner 并加入 Tailnet。
- **白名单动作**：`preflight`、`install`、`configure`、`start`、`stop`、`healthcheck`、`upgrade`、`rollback`、`remove`；严禁自由 Shell 与任意路径/镜像操作。
- **端口与证书矩阵（`9.5.1`）**：
  - 默认 `DERP TCP 443` + `STUN UDP 3478`；支持用户自定义 DERP TLS TCP 与 STUN UDP 端口；
  - 非 443 自定义 TLS 端口强制采用经验证的 `-certmode=manual`（外部受控 Cloudflare DNS-01 ACME 模块或用户自有证书），严禁意外回落明文 HTTP。
  - DNS-01 凭据仅限目标 DNS Zone 最小权限、独立存储，不进入 Server 或日志。
- **同机 `tailscaled` 成员校验**：
  - 官方 `--verify-clients` 必须连接**同一台 DERP VPS 本机**且**同一 git revision** 构建的 `tailscaled` Unix Socket（非 Server 主机）。
  - Runner 优先复用经验证的同机兼容实例，否则使用独立状态目录、独立 Socket 与独立身份（建议使用用户提供的带 Tag Auth Key 如 `tag:derp-verifier`，并显式核对密钥到期与 ACL 可见性）。

---

## 3. 官方 DERP Map 条件发布与 Patch 导出（`T49`, `9.7`）

- **OAuth 最小权限**：优先使用独立 Tailscale OAuth Client（`policy_file` 及官方要求依赖 scope 如 `devices:core:read`、`devices:posture_attributes`，Phase 0 按锁定版本实测确认）。
- **HuJSON 保留与 ETag 条件更新**：
  1. 读取原始 HuJSON Policy 与 `ETag`；
  2. 仅修改受管 `derpMap` 区域（自定义 Region ID 默认从 `900–999` 分配未占用值；禁止改写 `omitDefaultRegions`、未受管 Region、其他 ACL/Grants 与注释）；
  3. 携带 `If-Match` 提交；遇 `HTTP 412` 或非受管区字节/语义校验异常立即中止写入并要求重建计划重新审批。
- **只读 Patch 导出**：缺写权限或采用 GitOps 的用户可一键导出 HuJSON Patch 片段，任务进入 `AwaitingManualPublish`，在人工合入并核验真实 Map 传播后才可确认完成。

---

## 4. 限时确认与自动回退状态机（`T72`, `T80`, `9.8.1`）

```mermaid
flowchart TD
    A["历史分析 / 授权 Survey"] --> B["Runner 注册与预检"]
    B --> C["生成计划及 HuJSON 差异"]
    C --> D{"Manager 独立 HTTPS Web 或 CLI 审批"}
    D -->|"拒绝"| X["保持原状"]
    D -->|"通过"| E["部署候选 / 启动限时确认窗口"]
    E --> F{"关键健康与多点可达验证"}
    F -->|"失败"| Y["立即本机恢复 / 安全待处理"]
    F -->|"通过"| G["原 HuJSON + ETag 校验"]
    G --> H{"自动写入已授权?"}
    H -->|"是"| I["If-Match 条件发布"]
    H -->|"否"| P["导出 Patch: AwaitingManualPublish"]
    P --> Q["管理员手工合入后核对"]
    I -->|"412 冲突"| J["中止并要求重审批"]
    I -->|"成功"| V["传播与端到端中继验证"]
    Q --> V
    V -->|"失败"| R["条件补偿回滚 / RollbackPending"]
    V -->|"通过"| K["Manager 签发绑定摘要的提交确认"]
    K --> L["Committed / 持续监控与月度配额告警"]
```

- **核心回退规则**：
  - 对已有服务的升级/配置切换，Runner 切换前持久化上一可用版本、配置与确认截止时间（默认 5 分钟，重启恢复计时）。
  - 关键本机检查失败时**立即回滚**，不等待超时；
  - 截止时间到仍未收到 `Manager` 签发的有效提交确认（绑定任务 ID、版本、摘要与 nonce）时，**即使本机自检正常也默认自动回滚至上一版本/配置**，防止管理链路或远端连通性不可逆受损；
  - 首次部署尚未发布 Map 时中止不伪造旧版本；Map 已发布但控制面不可达时标记 `RollbackPending`，保持本机可用服务并输出人工补偿步骤。

---

## 5. 部署状态机转移与确认/Runner 契约（`PRD 9.3`, `9.4`, `T80`）

### 5.1 任务核心状态转移矩阵（17 状态）

| 当前状态 | 触发事件 / 条件 | 下一状态 | 说明 |
|---|---|---|---|
| `Draft` | 参数与目标预检通过 | `Validated` | 校验端口、域名、Region ID（`900–999`） |
| `Validated` | 提交审批请求 | `AwaitingApproval` | 绑定计划摘要、版本与有效期 |
| `AwaitingApproval` | Manager 独立审批通过 / 拒绝或取消 | `Approved` / `Cancelled` | Server 机器身份不可审批 |
| `Approved` | 派发 Runner 开始执行 | `Deploying` | 升级前持久化旧版本、配置与恢复动作 |
| `Deploying` | 启动本机限时确认计时与自检 | `Verifying` | 关键失败直接进入 `RollingBack` |
| `Verifying` | 自动发布模式 / 仅导出 Patch 模式 | `Publishing` / `AwaitingManualPublish` | 遇 HTTP 412 中止写入并重新审批 |
| `Publishing` | 条件发布成功，等待多点验证 | `Monitoring` | 检查至少两个获准节点看到新 Map |
| `AwaitingManualPublish` | 管理员确认人工合入并核对传播 | `Monitoring` | 未合入超时则中止候选，不误触发旧服务回滚 |
| `Monitoring` | 外部与端到端验证通过 | `AwaitingCommit` | 准备签发绑定摘要的提交确认 |
| `AwaitingCommit` | 收到有效提交确认 / 超时未确认 | `Committed` / `RollingBack` | 超时即使本机健康也回退未提交升级 |
| `Committed` | 解除回退计时并转入常规巡检 | `Completed` | 记录审计与基线 |
| `Deploying` / `Verifying` / `Publishing` | 补偿回退成功 / 需人工干预 / 不可恢复失败 | `RolledBack` / `RollbackPending` / `Failed` | 控制面失联不破坏已运行的本机服务 |

### 5.2 `T80` 提交确认载荷与 Runner 白名单动作边界

- **提交确认字段（由 Manager 签发，幂等防重放）**：`job_id`、`plan_digest`、`resource_id`、`target_version`、`nonce`、`issued_at`、`expires_at`（严禁由 `Server` 签发或用普通心跳替代）。
- **Runner 白名单动作边界**：

| 动作 | 作用范围与约束 |
|---|---|
| `preflight` | 只读检查 OS/架构、端口冲突、域名解析、证书模式、同机 `tailscaled` revision |
| `install` / `upgrade` | 仅安装/切换固定版本与校验和匹配的 `derper` 及托管验证实例；`upgrade` 前强制持久化恢复点 |
| `configure` | 仅写入受管资源独立配置目录与受控外部 ACME 证书文件，严禁修改宿主机全局网络/反代 |
| `start` / `stop` / `healthcheck` | 仅操作受管 `derper` 与托管验证用 `tailscaled` 服务并上报进程/TLS/STUN/Verify 状态 |
| `rollback` | 仅恢复已持久化的上一可用版本与配置；由关键检查失败立即触发或确认超时触发 |
| `remove` | 仅清理本项目受管资源（若已发布 Map，须先完成 Map 下线与传播等待） |

