# Tailnet Observer

> **当前阶段：Phase 0 准备与架构基线阶段**  
> 仓库目前仅包含需求基线、工程规范与最小代码骨架，尚未完成核心原型、编译产物或发布准入验证（见 [PRD.md](PRD.md) 与 [docs/ROADMAP.md](docs/ROADMAP.md)）。

Tailnet Observer 是一个面向公众发布的开源、自托管、Tailnet 原生网络可观测性、故障诊断及 DERP 基础设施管理平台。v1.0 首版正式支持官方 Tailscale（并预留 Headscale P1 扩展抽象），提供 **Agent Lite**、**Agent Full**（含 Windows 完整客户端）与 **Agent Embedded**（Mihomo / FlClash 内嵌）三种接入模式，以及可选独立部署的 **DERP Manager / Runner**。

---

## 核心文档索引

- 唯一权威需求基线：[PRD.md](PRD.md)（v1.3.1，稳定编号 `D01–D10`、`T1–T80`、`AT01–AT34`、`G01–G08`）
- AI 与贡献者开发红线：[AGENTS.md](AGENTS.md)
- 安全模型与漏洞响应：[SECURITY.md](SECURITY.md)
- 架构与模块边界：[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)
- 遥测协议与时间/仲裁规范：[docs/PROTOCOL.md](docs/PROTOCOL.md)
- DERP 部署与回滚规范：[docs/DERP.md](docs/DERP.md)
- 部署与 A/C 通信配置：[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)
- 上游补丁链与合规矩阵：[docs/UPSTREAM.md](docs/UPSTREAM.md)
- 测试与 Phase 0 准入：[docs/TESTING.md](docs/TESTING.md)
- 开发路线图与 Phase 0 计划：[docs/ROADMAP.md](docs/ROADMAP.md)
- 架构决策记录（ADR）：[docs/adr/README.md](docs/adr/README.md)

---

## 仓库目录结构

```text
.
├── PRD.md                    # 唯一权威产品需求规格说明书（v1.3.1）
├── AGENTS.md                 # AI 编码代理与贡献者强制开发约束
├── SECURITY.md               # 安全边界、威胁模型与漏洞披露 SLA
├── go.mod                    # Go 模块根（Phase 0 骨架，零外部依赖）
├── cmd/                      # 各组件可执行入口骨架
│   ├── observer-server/
│   ├── observer-agent-lite/
│   ├── observer-agent-full/
│   ├── observer-derp-manager/
│   ├── observer-derp-runner/
│   └── observer-cli/
├── pkg/                      # 公共 SDK 与版本化协议包
│   ├── protocol/
│   └── sdk/
├── internal/                 # 内部隔离业务域
│   ├── server/
│   ├── manager/
│   ├── runner/
│   ├── controlplane/
│   ├── diagnostics/
│   └── storage/
├── web/                      # 前端 Dashboard 占位（Vue 3 + TypeScript + Vite）
├── desktop/                  # Windows 完整客户端占位（Wails + 上游签名 Wintun）
├── upstream/                 # 四条独立上游补丁链与固定 commit 管理
├── deploy/                   # Docker Compose 示例与 systemd 部署说明
├── docs/                     # 工程规范与 ADR 目录
├── scripts/                  # 文档/CI 校验脚本
└── test/phase0/              # Phase 0 技术准入（G01–G08）原型与证据归档
```

---

## 本地开发环境要求

当前仓库基础骨架验证环境：

- **Go**：1.26+（当前验证基线 `go1.26.1`）
- **Node.js / pnpm**：Node 22+ / pnpm 11+（后续用于 `web/` 与 `desktop/` 前端构建）
- **Git**：2.40+
- **Docker / Android SDK / Wails**：按后续各 Phase 模块按需启用

常用本地自检命令：

```powershell
go vet ./...
go test ./...
powershell -ExecutionPolicy Bypass -File scripts/check-docs.ps1
```

---

## 许可证状态声明（TBD）

依据 [PRD.md](PRD.md)（`11.4` 节与 `A10`），本项目最终许可证（建议 `pkg/sdk` 采用 MIT、主仓库采用 MIT 或 Apache-2.0）以及上游衍生制品（Tailscale、Mihomo/FlClash GPL 上游、Windows Wintun 驱动）的具体分发义务，将在完成依赖与商标审查并由项目负责人确认后正式落盘 `LICENSE` 与 `NOTICE` 文件。在此之前，禁止在仓库中擅自添加或伪造许可证声明。
