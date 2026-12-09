# AGENTS.md — AI 编码代理与开发约束规范

本文件依据 [PRD.md](PRD.md) 第 14 节及第 15.3 节制定，所有人类贡献者与 AI 编码代理在本仓库中开展设计、编码、测试与文档修改时必须严格遵守。

---

## 1. 唯一权威基线原则

1. 仓库根目录的 [PRD.md](PRD.md)（v1.3.1）是**唯一权威产品需求基线**。任何历史草稿或外部笔记不作为开发依据。
2. 工程设计文档（`docs/`）必须引用 `PRD.md` 中的稳定编号（`D01–D10`、`T1–T80`、`AT01–AT34`、`G01–G08`、`A01–A14`），不得自行变更产品边界或优先级。
3. 如发现实现障碍或需求冲突，必须提交项目负责人并通过 [docs/adr/](docs/adr/README.md) 记录 ADR 决策；禁止静默降级或绕过验收条款。
4. 禁止把「规划目标」写成「已实现功能」，禁止伪造测试数据或通过放宽/跳过断言来满足验收标准。

---

## 2. 不可逾越的产品与安全红线（PRD 第 15.3 节）

| 约束域 | 绝对禁止行为 | 对应需求 |
|---|---|---|
| **FlClash UI 与订阅直配** | 不得新增、修改或删除 FlClash 的任何 Flutter UI（无设置页、无按钮、无扫码入口）；不得擅自恢复已取消的「订阅来源隔离」或强制新增独立本地 Override | `D07`, `T33`, `T44`, `T73` |
| **证书与 MagicDNS** | 不得恢复对 Tailscale 官方 HTTPS Certificates 或 MagicDNS 的强制依赖；不得新增 Observer 私有 CA 管理或要求修改 Android 系统 CA | `D06`, `T54`, `T75` |
| **默认 HTTP 与 TLS 策略** | 禁止在未经验证的非 Tailnet 通路使用方案 A（HTTP）；禁止将方案 C（HTTPS）或公网入口自动降级为 HTTP（`InsecureSkipVerify` 绝对禁止） | `D06`, `T54`, `8.1.2` |
| **公网暴露与 Origin 隔离** | 不得擅自开启未授权公网回退；严禁将 `DERP Manager`、`DERP Runner` 或初始化/注册接口暴露到公网或接入 Tunnel `observer-origin` 网络 | `D06`, `D10`, `T53`, `T76` |
| **控制平面权限隔离** | 不得赋予 `Observer Server` 控制平面写权限或跳过 `Manager` 独立授权；`Manager` 高风险 Web 审批仅限独立 Tailnet HTTPS，无证书时仅本机 CLI，禁止明文 HTTP Web 审批 | `D10`, `T52`, `T70`, `8.1.2` |
| **DERP 写入与回滚** | 禁止无条件覆盖官方 Tailscale Policy（必须保留 HuJSON 注释并使用 ETag/`If-Match`，412 冲突必须中止重审批）；不得跳过 `T80` 确认超时自动回退 | `T49`, `T72`, `T80` |
| **网络数据面非侵入** | 观测钩子不得阻塞网络数据面或持有核心锁等待外部 I/O；不得修改 VPN 分流、DNS、TUN、协议或 NAT 穿透决策逻辑 | `D04`, `D07`, `T26`, `T45` |
| **数据诚实度** | 禁止凭配置或单侧/第三节点猜测未观测路径与未知时长；严禁在无数据时填充 0 ms 或 100% 直连；不得混淆「采集器失联」与「VPN 离线」 | `T11`, `T37`, `T67` |
| **凭据与隐私边界** | 不得将 Tailscale Auth Key、Agent Token、订阅 URL/凭据、私钥或业务内容写入遥测事件、通用监控队列、日志或诊断导出；换目标时严禁自动复用旧凭据或历史队列 | `T40`, `T73`, `8.3` |
| **范围与合规** | 不得擅自取消 Windows Full 或 Headscale（P1）既定范围；不得绕过上游开源许可证义务或要求用户关闭 Windows 安全防护 | `D02`, `D03`, `T55`, `T56` |

---

## 3. 代码与包依赖边界

1. **`internal/server` 与 `internal/manager` / `internal/runner` 隔离**：
   - `internal/server` **严禁**直接导入 `internal/manager` 或 `internal/runner`；两者仅能通过 `pkg/protocol` 定义的受限接口（计划提交与状态只读查询）通信。
   - `Server` 与 `Manager` 各自维护独立存储层配置与凭据空间，禁止共享数据库或写入密钥。
2. **`pkg/sdk` 边界**：
   - `pkg/sdk` 仅通过只读/非阻塞 Adapter 采集事件与状态，**严禁**包含控制 VPN 路由、DNS、TUN 启停或自动修复网络的代码。
   - 对接 Mihomo Embedded 时，遥测拨号必须复用对应出站自身的 `tsnet` Dialer（或经绑定的显式 `server_tailnet_ip` 专用拨号器），不得回退至任意代理组或普通系统网络（除非满足 `8.1.1` 公网备用条件）。
3. **上游补丁独立维护**：
   - 对官方 Tailscale、MetaCubeX Tailscale、Mihomo、FlClash 的修改必须保留在 `upstream/` 对应独立目录与固定 commit 补丁链中，严禁混合修改或直接替换 Mihomo 原有网络核心分支。

---

## 4. 变更与提交流程

- **架构决策**：凡涉及接口冻结、资源预算调整（`12.1`）、上游依赖选型或跨边界变更，先在 `docs/adr/` 新增 ADR 并引用对应 PRD ID。
- **文档与代码同步校验**：提交前必须确保 `go vet ./...`、`go test ./...` 与 `scripts/check-docs.ps1` 全部通过。
