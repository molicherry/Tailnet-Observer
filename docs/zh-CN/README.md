[English](../../README.md) | [简体中文](README.md)

# Tailnet Observer（简体中文简介）

全新的 Linux x86_64 systemd 主机使用[私有安装包](../SYSTEMD.md)时默认一起安装 Server 和 Full。通过 Full 登录一次 Tailscale，Server 以宿主模式配对后复用同一节点和地址。已有运行中的系统客户端会保留。已装 Server 的管理员可在主机上授权一次，再从私网面板的 **设置 → 本机 Observer Full → 在本机安装 Full** 加装。启动 VPN 和切换已有接收端需单独操作。

原生 Linux 新装[接收端](../SERVER-MODES.md)优先复用已验证的宿主 Tailscale。需要独立节点时用 `server-init DIR --mode standalone`。升级保留当前身份。另一种模式配对后，可用 `server-mode DIR switch host` 或 `server-mode DIR switch standalone` 申请切换并重启接收端。两种模式各自保留账号、采集授权和历史。

宿主模式下，管理员可打开 **设置 → 接收端本机采集**。原版系统客户端选 Lite，增强核心可选 Full。网络概览按[流量用途](../PRIVATE-RUNTIME.md#用途统计)分别展示业务、监控专用与混合链路。[更换接收端](../SERVER-MODES.md#4-保持原客户端目录并更换接收端)时先验证新授权，保留原队列以便切回。

[私网网络概览](../PRIVATE-RUNTIME.md#网络概览与设置)汇总所有已授权采集器的观测，每个可见节点和活跃方向各计一次。可从「单机概览」选择来源继续查看历史和诊断。进入全网拓扑后点节点筛选相关链路并弹出连接卡片，点「查看详情」再跳转。管理员可管理只读用户和兼容的上报周期。刷新、语言和主题按浏览器设置。探测丢包率统计有效请求中的超时，没有样本时不作推断。

每个平台新装和迁移后使用同一套 Observer 客户端。参见 [Windows 桌面](../../desktop/README.md#新装与迁移后的客户端)与 [Linux 桌面和命令行](../../deploy/full/README.md#打开客户端)。在 Windows 上，从托盘打开可搜索的设备列表和本机 VPN 设置。托盘可用时，关闭窗口会继续采集。退出桌面客户端会停止本轮采集，保留 VPN 服务。新设备需登录官方账号，兼容的本机迁移经明确核验后可保留原身份和设置。本轮改动仍需独立发布验证。

> **Phase 3 开发版。** [Embedded](../PHASE3B-EMBEDDED.md) 支持私网申请、限额探测和独立的探测历史。
>
> 可在单文件安装向导或 Tailnet Observer Desktop 中[配置 Windows Full 监控](../../desktop/README.md#在向导或客户端配置监控)。已有 Full 经核实后可直接补齐桌面客户端，无需重新迁移。填写私网接收端地址，请管理员核对申请 ID、节点 ID 并批准，客户端会自动开始采集。在[全网拓扑](../PRIVATE-RUNTIME.md#全网拓扑)中点击节点，可查看各采集器对它的观测并分别打开历史。
>
> Windows Full 开发版已升级到 Tailscale 1.106.6。按所用版本独立验签并核对文件摘要。[21h 验证记录](../../test/phase3c/ENROLLMENT-2026-12-22.md#安装包)只适用于该版本。再用[只读预检](../../deploy/full/WINDOWS-MIGRATION.md#图形安装与恢复)核对设备。升级采集器前先更新接收端。x64 安装入口会识别已有客户端，保留原版程序，支持限时试用和恢复。一台 [Server 2025 实机](../../test/phase3c/SETUP-2026-12-21.md#server-2025-正式确认)从原版 1.104.7 迁移后保留了原节点和地址。已有迁移沿用经核验的原配恢复组件。首批 1.106.6 曾误拒自身快照并回退。
>
> [Windows Full](../../desktop/README.md) 可识别 Windows 10/11 和 Windows Server 2022/2025 x64 桌面体验版。排除 Server Core 和域控制器。已有 Tailscale 安装时会阻止全新安装。一台 Server 2025 独立服务器已分别完成[重新登录](../../test/phase3c/SERVER-2026-12-20.md#真实切换与显式回退)和[同机保留身份](../../test/phase3c/PRESERVE-SERVER-2026-12-20.md)试用，均已恢复原版。后一次试用保留了节点 ID 与双栈地址，回退后首次 RDP 端口检查双栈超时，后续五轮均成功。各平台仍待完整验收。
>
> [Linux amd64 Full 开发包](../PHASE3A-FULL.md)包含带补丁的系统级 VPN、配套命令行、可单独停用的采集器和适用于标准 systemd 主机的[本机迁移工具](../../deploy/full/MIGRATION.md)。同版 1.106.4 标准文件存储可试用同机保留身份，重新登录为独立选择。核验失败或确认超时将触发回退。私网面板可查看选路、切换和按方向分类的加密字节数与包数。[本地验证](../../test/phase3a/LOCAL-2026-12-14.md)使用合成遥测并核对了打包内容。[隔离 Docker 实测](../../test/phase3a/DOCKER-2026-12-14.md)已验证私网上报、业务与监控链路独立历史、IPv4 直连和 DERP 流量计数。部分探测超时。IPv6 直连、Peer Relay、独立 Linux 主机、迁移回滚与性能仍待实测。
>
> [常驻试用包](../PRIVATE-RUNTIME.md)支持一个 Windows Lite 采集端与 [Linux systemd 服务](../SYSTEMD.md)配对。默认方案 A 仅通过已验证的 Tailnet 通道使用 HTTP。可选方案 C 使用自有域名和公共 CA 证书启用 HTTPS。[手动配对与服务重启](../../test/phase2/PRIVATE-RUNTIME-2026-12-13.md)已通过实测。方案 A 还支持使用 Talus Connect 0.5.0 完成首次配对。[临时方案 C 节点](../../test/phase2/SCHEME-C-2026-12-14.md)已使用 Talus Connect 0.6.0 通过 IPv4 和 IPv6 实测。常驻节点首次自动配对和长稳验证待完成。
>
> Linux 试用包内嵌[私网监控面板](../../web/README.md)。在配对的读取节点登录后，可按 Tailscale 机器名、稳定 ID 或 IP 搜索，筛选在线和离线节点，分别查看密钥过期标记与链路活动。请先升级 Server，再升级 Lite 以获取[这些信息](../adr/0014-lite-node-presence.md)。
> 在「采集器」页为现有服务[接入其他 Windows 或 Linux Lite](../PRIVATE-RUNTIME.md#多采集器接入)，逐台批准上报权限。原读取端可以切换采集视角，在[方向矩阵](../adr/0016-private-collectors.md)对照两个方向并查看各自的历史。缺少反向证据时显示未观测。Windows 命令 `lite-collectors` 查看采集情况，`lite-links` 读取一个来源，追加 `--list` 会显示名称和 ID。
>
> [诊断与历史](../PRIVATE-RUNTIME.md#基础诊断和自检)支持核对密钥过期、反复转中继及 24 小时、7 天和自定义单向记录。[升级 Server](../SYSTEMD.md#更新停止和恢复)会保留已有观测，将监控库升级至 v4、采集授权库升级至 v3。请先备份完整服务状态。用 `go run ./cmd/observer-cli doctor` 自检本机状态。私网链路见[方案 A 跨主机实测](../../test/phase0/SCHEME-A-CROSS-HOST-2026-12-12.md)。公共证书要求见[方案 C 验证](../SCHEME-C-FIELD-TEST.md)。
>
> [公网只读 Web 和备用上报](../TUNNEL.md)分别授权，默认关闭。Linux Server 需要独立的隔离监听器。Windows 和 Linux Lite 及受支持的 Embedded 宿主通过公网 HTTPS 上报前还需获得独立的短期授权。Embedded 还须由宿主保护 DNS 和 HTTPS 连接。[公网 HTTPS 实测](../../test/phase2/TUNNEL-2026-12-14.md)使用合成数据，模拟私网连接失败。[v3 升级](../../test/phase2/PRIVATE-UPGRADE-2026-12-14.md)后的常驻服务仍只对私网开放。
>
> [Phase 2 验收清单](../PHASE2-EXIT-REVIEW.md)还缺一项实测。方案 A 需在同时关闭 MagicDNS 和 HTTPS Certificates 的 Tailnet 上验证。
>
> 参见 [Phase 0 有条件准出评审](../PHASE0-EXIT-REVIEW.md)、[Phase 1 协议与 SDK](../adr/0003-phase1-protocol-sdk-freeze.md) 及[路线图](../ROADMAP.md)。

Tailnet Observer 是一个面向公众发布的开源、自托管、Tailnet 原生网络可观测性、故障诊断及 DERP 基础设施管理平台。`v1.0` 首版正式支持**官方 Tailscale**（并预留 `ControlPlaneProvider` 抽象以在 `P1` 兼容 Headscale），提供 **Agent Lite**、**Agent Full**（含 Windows 完整客户端）与 **Agent Embedded**（Mihomo / FlClash 内嵌）三种接入模式，以及可选独立部署的 **DERP Manager / Runner**。

---

## 计划发布的制品

一个标签对应**一个版本**。按用途选产品，再选平台。新建 Beta 标签会自动预检，正式标签需要在 `main` 手动预检。两者都只生成计划。详见[发版指南](../RELEASING.md)和[发布页模板](../../.github/release-template.md)。

| 我要做什么 | 选择产品 | 如何选包 |
|---|---|---|
| 让 Windows 设备入网，查看每个对端的收发字节和包数 | [Windows Full](../../desktop/README.md) | x64 EXE 支持全新安装和迁移 |
| 在 Linux 使用增强 VPN 核心 | Linux Full | 根据随包提供的兼容矩阵选择 Linux amd64 或 arm64 |
| 在手机上沿用 FlClash 界面 | FlClash Observer | Android arm64-v8a APK |
| 部署全网监控面板 | Observer Server | 选一台 Linux 主机作为接收端，已内置 Web 界面 |

**Docker** · [默认 Compose 组合](../../deploy/docker/README.md)让 Server 和 Full 共用一个隔离节点。仍可单独部署 Server、Lite 或独立的 Full 采集器。通过主干 CI 的当前提交可手动运行 [GHCR 工作流](../../.github/workflows/ghcr.yml)，交付四个覆盖 Linux amd64 和 arm64 的开发镜像索引。常规 CI 与版本预检保持只读。生产使用前请核对[部署要求](../DEPLOYMENT.md)和签名清单。

<details>
<summary>保留现有 VPN、使用其他工具或验证下载文件</summary>

- **Lite** 在 Linux、Docker 或 Windows 上只读采集已有 Tailscale 的状态。独立 Windows **MSI** 仅适合全新安装 Full。
- **Mihomo** 复用原有出站 `tsnet`。**CLI** 提供查询、诊断和自检。
- **DERP Manager** 和 **Runner** 用于规划中的独立授权中继管理。Runner 仅适用于受管中继主机。
- 根据对应版本的签名清单、摘要、许可证声明、软件物料清单和对应源码核对交付内容。

</details>

---

## 核心文档索引

| 文档 | 说明 |
|---|---|
| [PRD.md](../../PRD.md) | **唯一权威产品需求规格说明书**（`v1.4`；编号 `D01–D10`、`T1–T81`、`AT01–AT35`、`G01–G08`、`A01–A14`） |
| [AGENTS.md](../../AGENTS.md) | AI 编码代理与贡献者强制开发红线 |
| [CONTRIBUTING.md](CONTRIBUTING.md)（[English](../../CONTRIBUTING.md)） | 分支模型、Commit 规范、PR 审查与文档同步清单 |
| [SECURITY.md](SECURITY.md)（[English](../../SECURITY.md)） | 安全信任边界、A/C 与 Origin 隔离、订阅信任边界及 24h/7d SLA |
| [CHANGELOG.md](CHANGELOG.md)（[English](../../CHANGELOG.md)） | 版本与基线变更日志 |
| [docs/VERSIONING.md](../VERSIONING.md) | SemVer、多组件/协议/数据库兼容矩阵、签名发布清单与回滚规范 |
| [docs/RELEASING.md](../RELEASING.md) | Beta 与正式渠道、文件数量、附注标签模板和变更日志示例 |
| [docs/DOCS.md](../DOCS.md) | 双语文档维护规范、需求编号引用与断链校验 |
| [docs/ARCHITECTURE.md](../ARCHITECTURE.md) | 系统拓扑、Go 包边界、A/C 拨号设计、存储与会话矩阵 |
| [docs/PROTOCOL.md](../PROTOCOL.md) | 遥测 Envelope（`schema_version`）、`T77` 时钟估计、`T78` 仲裁去重 |
| [docs/DERP.md](../DERP.md) | Manager/Runner 隔离、HuJSON/ETag 发布、`T80` 超时自动回退 |
| [docs/DEPLOYMENT.md](../DEPLOYMENT.md) | 部署组合、方案 A/C 配置与 FlClash 私有订阅直配流程 |
| [docs/UPSTREAM.md](../UPSTREAM.md) | 四条独立上游补丁链与开源许可合规矩阵 |
| [docs/TESTING.md](../TESTING.md) | `G01–G08`、`AT01–AT35` 验收追踪、测试编写与覆盖率规范 |
| [docs/ROADMAP.md](../ROADMAP.md) | Phase 0–6 路线图与 Phase 0 优先执行计划 |
| [docs/adr/README.md](../adr/README.md) | 架构决策记录（ADR）索引 |

---

## 仓库目录结构

```text
.
├── PRD.md                    # 唯一权威产品需求规格说明书（v1.4）
├── AGENTS.md                 # AI 编码代理与贡献者强制开发约束
├── CONTRIBUTING.md           # 贡献指南与 PR 规范（英文主入口）
├── SECURITY.md               # 安全边界与漏洞响应 SLA（英文主入口）
├── CHANGELOG.md              # 变更日志（英文主入口）
├── .golangci.yml             # golangci-lint v2 代码检查配置
├── go.mod                    # 根 Go 模块，包含 SQLite 存储依赖
├── integrations/tsnetserver/ # 私有 Server 与常驻 Windows Lite 独立模块
├── cmd/                      # 可执行入口骨架（server、lite、full、manager、runner、cli）
├── pkg/                      # 公共协议与非阻塞 Observer SDK
├── internal/                 # 严格隔离的内部业务域
├── web/                      # 内嵌私网监控面板（Vue 3、TypeScript、Vite、ECharts）
├── desktop/                  # Windows Full 桌面客户端（Wails 和 Vue）
├── upstream/                 # 四条独立上游补丁链与固定 commit 管理
├── deploy/                   # Docker Compose 示例与 systemd 部署说明
├── docs/                     # 工程规范、ADR 与中文关键文档（docs/zh-CN/）
├── scripts/                  # 文档与 CI 校验脚本
└── test/                     # 自动化包边界守卫（arch/）与 Phase 0 实证目录（phase0/）
```

---

## 本地开发环境与自检

- 根模块需要 Go `1.26.1+`，常驻试用包使用 Go `1.27.4`。
- **Web** 使用 Node.js 24 和 npm 构建，详见[面板指南](../../web/README.md)。
- **Git**：2.40+

每次提交前请运行：

```powershell
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
powershell -ExecutionPolicy Bypass -File scripts/check-docs.ps1
```

---

## 许可证状态声明（TBD）

依据 [PRD.md](../../PRD.md)（`11.4` 节与 `A10`），本项目最终许可证（建议 `pkg/sdk` 采用 MIT、主仓库采用 MIT 或 Apache-2.0）以及上游衍生制品（Tailscale、Mihomo/FlClash GPL 上游、Windows `wintun.dll`）的具体分发义务，将在完成依赖与商标审查并由项目负责人确认后正式落盘 `LICENSE` 与 `NOTICE` 文件。在此之前，禁止在仓库中擅自添加或伪造许可证声明。
