# AGENTS.md — AI 编码代理与开发约束规范

本文件依据 [PRD.md](PRD.md) 第 14 节及第 15.3 节制定，所有人类贡献者与 AI 编码代理在本仓库中开展设计、编码、测试与文档修改时必须严格遵守。

---

## 1. 唯一权威基线原则

1. 仓库根目录的 [PRD.md](PRD.md)（v1.4）是**唯一权威产品需求基线**。任何历史草稿或外部笔记不作为开发依据。
2. 工程设计文档（`docs/`）必须引用 `PRD.md` 中的稳定编号（`D01–D10`、`T1–T81`、`AT01–AT35`、`G01–G08`、`A01–A14`），不得自行变更产品边界或优先级。
3. 如发现实现障碍或需求冲突，必须提交项目负责人并通过 [docs/adr/](docs/adr/README.md) 记录 ADR 决策；禁止静默降级或绕过验收条款。
4. 禁止把「规划目标」写成「已实现功能」，禁止伪造测试数据或通过放宽/跳过断言来满足验收标准。

---

## 2. 不可逾越的产品与安全红线（PRD 第 15.3 节）

| 约束域 | 绝对禁止行为 | 对应需求 |
|---|---|---|
| **FlClash UI 与订阅直配** | 不得新增、修改或删除 FlClash 的任何 Flutter UI（无设置页、无按钮、无扫码入口）；不得擅自恢复已取消的「订阅来源隔离」或强制新增独立本地 Override | `D07`, `T33`, `T44`, `T73` |
| **Tailscale 入站转发边界** | 仅允许经显式 `inbounds` 复用原出站 `tsnet.Server` 进行有界 TCP 回环转发；严禁新建第二个 `tsnet` 实例、放开非回环（LAN/公网/CGNAT/FakeIP）或域名目标、启用 `allow-lan`/`ListenFunnel`、经代理组/TUN 拨号回环，或将转发可用性耦合至 `observer.enabled` | `D07`, `T44`, `T81`, `AT35` |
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

## 3. 代码与包依赖边界（自动化守卫）

以下边界由 [test/arch/boundary_test.go](test/arch/boundary_test.go) 自动解析 Go AST 强制校验，并在 `go test ./...` 与 CI 中持续执行；任何违反均直接导致构建失败：

1. **`pkg/protocol` 纯净层**：严禁导入 `internal/*` 或 `pkg/sdk`。
2. **`pkg/sdk` 边界**：
   - 严禁导入任何 `internal/*` 包。
   - 仅通过只读/非阻塞 Adapter 采集事件与状态，**严禁**包含控制 VPN 路由、DNS、TUN 启停或自动修复网络的代码。
   - 对接 Mihomo Embedded 时，遥测拨号必须复用对应出站自身的 `tsnet` Dialer（或经绑定的显式 `server_tailnet_ip` 专用拨号器），不得回退至任意代理组或普通系统网络（除非满足 `8.1.1` 公网备用条件）。
3. **`internal/server`、`internal/manager`、`internal/runner` 与 `internal/diagnostics` 隔离**：
   - `internal/server` **严禁**直接导入 `internal/manager` 或 `internal/runner`；两者仅能通过 `pkg/protocol` 定义的受限接口通信。
   - `internal/manager` **严禁**导入 `internal/server`。
   - `internal/runner` **严禁**导入 `internal/server` 或 `internal/manager`。
   - `internal/diagnostics` **严禁**导入 `internal/manager` 或 `internal/runner`。
   - `Server` 与 `Manager` 各自维护独立存储层配置与凭据空间，禁止共享数据库或写入密钥。
4. **生产代码 TLS 校验守卫**：
   - 除 `*_test.go` 外，所有 `cmd/`、`pkg/`、`internal/` 源码中严禁出现 `InsecureSkipVerify`。
5. **上游补丁独立维护**：
   - 对官方 Tailscale、MetaCubeX Tailscale、Mihomo、FlClash 的修改必须保留在 `upstream/` 对应独立目录与固定 commit 补丁链中，严禁混合修改或直接替换 Mihomo 原有网络核心分支。

---

## 4. 日常编码与工程纪律

### 4.1 Go 工程规范
- **非阻塞与锁纪律**：观测钩子（`pkg/sdk` 及上游 Adapter）必须使用有界队列和非阻塞发送，严禁在持有核心网络锁期间执行文件、数据库或网络 I/O。
- **上下文传播**：所有 I/O、网络请求、主动探测与后台任务必须接受并正确响应 `context.Context` 取消与超时控制。
- **错误处理与日志脱敏**：严禁静默吞掉错误（`_ = err`）；返回错误应附带上下文信息（`fmt.Errorf("...: %w", err)`）；日志输出前必须经过敏感字段白名单脱敏（`T40`）。
- **并发与竞态检查**：涉及并发队列、状态机或共享映射的代码必须编写并发单元测试并通过 `go test -race ./...`（CI 在 Linux 环境下强制执行 `-race`）。
- **依赖克制**：严禁未经 ADR 批准引入 ORM、消息队列（Redis/Kafka）、外部时序数据库或与主许可冲突的第三方依赖（`PRD 4.4`, `11.4`）。
- **测试数据脱敏**：严禁在代码、测试固件或示例日志中提交真实 Token、Tailscale Auth Key、私钥、真实用户域名/IP 或未脱敏抓包。

### 4.2 前端（`web/`）与桌面端（`desktop/`）规范
- **方案 A 非安全上下文兼容**：前端在 `http://<Tailnet-IP>:8080` 下无法使用 `navigator.clipboard`、Service Worker 与 WebAuthn。所有安装配置、YAML、HuJSON Patch 与脚本导出**必须**同时提供文件下载与可选择文本框手动复制降级，严禁仅依赖 `document.execCommand('copy')` 或复制失败时虚报成功。
- **权限边界**：`web/` 前端严禁硬编码、持久化或代理转发 DERP Manager 高风险审批凭据。

---

## 5. 变更、发布与协同规范

- **分支与 PR 流程**：遵循 [CONTRIBUTING.md](CONTRIBUTING.md)（中文见 [docs/zh-CN/CONTRIBUTING.md](docs/zh-CN/CONTRIBUTING.md)）与 [.golangci.yml](.golangci.yml)。
- **文档与双语同步**：遵循 [docs/DOCS.md](docs/DOCS.md)；变更接口或行为须同步更新对应 `docs/` 文档，变更公开关键文档须同步双语版本。
- **版本与测试规范**：版本、协议兼容与制品发布遵循 [docs/VERSIONING.md](docs/VERSIONING.md)；测试标签隔离、Mock/脱敏与覆盖率要求遵循 [docs/TESTING.md](docs/TESTING.md)。
- **架构决策**：凡涉及接口冻结、资源预算调整（`12.1`）、上游依赖选型或跨边界变更，先在 `docs/adr/` 新增 ADR 并引用对应 PRD ID。
- **Commit 规范**：采用 Conventional Commits 前缀：`feat:`、`fix:`、`docs:`、`test:`、`refactor:`、`chore:`。
- **提交前强制验证**：每次提交前必须本地运行并确认全部通过（禁止跳过检查或伪造输出）：

```powershell
gofmt -l .
go vet ./...
go test ./...
powershell -ExecutionPolicy Bypass -File scripts/check-docs.ps1
```
