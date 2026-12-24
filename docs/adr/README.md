# 架构决策记录（ADR）索引

本目录存放 Tailnet Observer 的正式架构决策记录（Architecture Decision Records）。

## 使用原则

- 任何涉及 `PRD.md` 中工程待定项的冻结（如上游固定 commit、量化性能阈值、协议 schema 细节、数据库选型调整）或边界调整，均须新增一份编号递增的 ADR（如 `0001-pin-upstream-commits.md`）。
- 每份 ADR 必须明确引用所关联的 PRD 稳定编号（`D01–D10`、`T1–T81`、`G01–G08`、`A01–A14`），并记录背景、备选方案、最终决策与安全/兼容影响。
- ADR 不得擅自推翻 [AGENTS.md](../../AGENTS.md) 与 [PRD.md](../../PRD.md) 中的用户已确认红线；若确实需要变更产品边界，必须先由项目负责人批准并修订 `PRD.md`。

## 目录

- [0000-template.md](0000-template.md) — ADR 标准模板
- [0001-pin-upstream-commits.md](0001-pin-upstream-commits.md) — 锁定 Phase 0 上游源码版本与 G01–G03 最小补丁方案
- [0002-tailscale-inbound-forwarding.md](0002-tailscale-inbound-forwarding.md) — Embedded Tailscale 入站端口转发（`T81` / 方案 A）纳入 v1.0 基线与安全护栏
- [0003-phase1-protocol-sdk-freeze.md](0003-phase1-protocol-sdk-freeze.md) — Phase 1 `pkg/protocol` 与 `pkg/sdk` 接口冻结及 Phase 0 基础件收敛
- [0004-phase2-local-ingest.md](0004-phase2-local-ingest.md) — Phase 2 首轮 Lite 快照入库与验证边界
- [0005-private-runtime-boundaries.md](0005-private-runtime-boundaries.md) — 私有 Server 运行边界与 Windows Full 服务原型
- [0006-ephemeral-scheme-a-check.md](0006-ephemeral-scheme-a-check.md) — 临时节点与现有 Windows Lite 的方案 A 单机实测
- [0007-cross-host-scheme-a.md](0007-cross-host-scheme-a.md) — Linux 临时节点与 Windows Lite 的跨主机测试
- [0008-supervised-field-check.md](0008-supervised-field-check.md) — 跨主机测试自动配对与收尾
- [0009-scheme-c-field-check.md](0009-scheme-c-field-check.md) — 跨主机方案 C 的证书与配对
- [0010-persistent-lite.md](0010-persistent-lite.md) — 单节点常驻服务与 Lite 被动快照
- [0011-attended-service-pairing.md](0011-attended-service-pairing.md) — 常驻节点首次配对自动化
- [0012-private-dashboard.md](0012-private-dashboard.md) — 私有 Web 会话与单侧快照视图
- [0013-lite-link-history.md](0013-lite-link-history.md) — 常驻 Lite 单向链路历史、时间口径与 Server 数据升级
- [0014-lite-node-presence.md](0014-lite-node-presence.md) — Lite 的机器名称、在线状态与节点密钥到期信息
- [0015-lite-link-views.md](0015-lite-link-views.md) — Lite 有向链路矩阵、拓扑与私有读取接口
- [0016-private-collectors.md](0016-private-collectors.md) — 多台 Lite 独立接入、撤销和双向观测
- [0017-lite-diagnostics.md](0017-lite-diagnostics.md) — Lite 基础诊断、来源选择和只读自检
- [0018-history-rollups.md](0018-history-rollups.md) — 单向历史的时间窗口、迟到重算和分层汇总
- [0019-transient-field-identity.md](0019-transient-field-identity.md) — 方案 C 跨主机测试的临时非共享身份
- [0020-tunnel-origins.md](0020-tunnel-origins.md) — 独立 Tunnel 入口与私网授权的短期上报凭据
- [0021-linux-full-telemetry.md](0021-linux-full-telemetry.md) — Linux Full 核心只读采集、独立授权和方向流量
- [0022-linux-full-migration.md](0022-linux-full-migration.md) — Linux 原版客户端的隔离重登、限时确认与自动回退
- [0023-embedded-private-writer.md](0023-embedded-private-writer.md) — 嵌入式采集器的私网上报与授权
- [0024-windows-full-local.md](0024-windows-full-local.md) — Windows Full 的原生核心、私网采集与发行检查
- [0025-outbox-file-limit.md](0025-outbox-file-limit.md) — 采集器离线队列的 SQLite 文件上限与缺口
- [0026-inbound-reload-validation.md](0026-inbound-reload-validation.md) — 单端重载后首次 TCP 连接的验证与未决问题
- [0027-windows-local-control.md](0027-windows-local-control.md) — Windows Full 本机服务归属、连接操作与授权边界
- [0028-desktop-observed-paths.md](0028-desktop-observed-paths.md) — Windows 本机活跃链路的观测范围与缺失值
- [0029-windows-desktop-monitor.md](0029-windows-desktop-monitor.md) — Windows Desktop 私网监控开关与独立采集进程
- [0030-windows-migration-preflight.md](0030-windows-migration-preflight.md) — Windows 原版迁移的只读预检与恢复边界
- [0031-windows-frontend-inventory.md](0031-windows-frontend-inventory.md) — Windows 开发包内嵌前端组件和第三方公告复核
- [0032-windows-installer-inventory.md](0032-windows-installer-inventory.md) — Windows 安装器内嵌文件清单及与发行摘要的关系
- [0033-windows-build-status.md](0033-windows-build-status.md) — Windows Full 开发版标识、服务启动方式与本机升级状态
- [0034-windows-payload-check.md](0034-windows-payload-check.md) — Windows Full 签名发行目录与解包文件核对
- [0035-inbound-profile-handoff.md](0035-inbound-profile-handoff.md) — 完整配置重载时交接同一入站节点、监听与采集任务
- [0036-embedded-enrollment.md](0036-embedded-enrollment.md) — Embedded 一次性引导、机器凭据和审批恢复
- [0037-embedded-protected-fallback.md](0037-embedded-protected-fallback.md) — Embedded 备用上报与宿主保护
- [0038-embedded-adaptive.md](0038-embedded-adaptive.md) — Embedded 有界自适应诊断
- [0039-windows-migration-trial.md](0039-windows-migration-trial.md) — Windows Full 独立状态、限时试用与本机恢复
- [0040-embedded-sample-clock.md](0040-embedded-sample-clock.md) — Embedded 事件采样时刻与原始历史边界
- [0041-embedded-android-app-directory.md](0041-embedded-android-app-directory.md) — Android 主用户的应用私有目录与系统别名
- [0042-android-device-eligibility.md](0042-android-device-eligibility.md) — Android 真机验收与应用权限
- [0043-ephemeral-outbound-reload.md](0043-ephemeral-outbound-reload.md) — 临时出站在订阅重载时的归属与退出注销
- [0044-dashboard-inventory.md](0044-dashboard-inventory.md) — 内嵌看板的依赖与构建文件核对
- [0045-android-package-inventory.md](0045-android-package-inventory.md) — Android 开发包的组件与文件核对
- [0046-windows-server-full.md](0046-windows-server-full.md) — Windows Full 的 Server 2022/2025 桌面体验版兼容与独立验收
- [0047-windows-migration-signing.md](0047-windows-migration-signing.md) — Windows 私有迁移包的独立签名与恢复
- [0048-windows-preserve-identity.md](0048-windows-preserve-identity.md) — Windows Full 在同机保留原节点身份
- [0049-windows-full-1066-setup.md](0049-windows-full-1066-setup.md) — Windows Full 独立升级 1.106.6，统一安装与恢复入口
- [0050-private-network-topology.md](0050-private-network-topology.md) — 私网全网拓扑与有向观测
- [0051-windows-setup-steps.md](0051-windows-setup-steps.md) — Windows Full 的分步安装选择
- [0052-windows-prepared-retry.md](0052-windows-prepared-retry.md) — Windows Full 区分已准备组件与迁移事务
- [0053-windows-setup-diagnostics.md](0053-windows-setup-diagnostics.md) — Windows Full 单文件安装与内置诊断日志
- [0054-windows-stock-revision.md](0054-windows-stock-revision.md) — Windows 原版构建核对与空闲恢复组件更新
- [0055-windows-full-enrollment.md](0055-windows-full-enrollment.md) — Windows Full 安装向导与桌面的采集器注册
- [0056-private-settings-and-client.md](0056-private-settings-and-client.md) — 私网设置、质量统计与 Full 统一入口
- [0057-linux-observer-client.md](0057-linux-observer-client.md) — Linux Full 统一客户端与同机保留配置
- [0058-overview-and-local-ui.md](0058-overview-and-local-ui.md) — 全网概览与 Windows 本机交互
- [0059-windows-client-extensions.md](0059-windows-client-extensions.md) — Windows 本机文件、账号和会话的评估（部分由 ADR-0061 采纳）
- [0060-windows-setup-launch.md](0060-windows-setup-launch.md) — Windows 单文件安装器启动诊断
- [0061-windows-connections-and-sharing.md](0061-windows-connections-and-sharing.md) — Windows 本机链路、测量与文件及账号操作
- [0062-ci-release-acceptance.md](0062-ci-release-acceptance.md) — 只读 CI 验收和分开的 Beta、正式版预检
- [0063-container-platforms.md](0063-container-platforms.md) — 分组下载与 Linux 多架构容器
- [0064-windows-desktop-pages.md](0064-windows-desktop-pages.md) — Windows 本机分页、设备状态与帮助
- [0065-windows-independent-install.md](0065-windows-independent-install.md) — Windows Full 独立安装、桌面交接与维护
- [0066-windows-monitor-startup.md](0066-windows-monitor-startup.md) — Windows 桌面按用户和接收端记住被动采集选择
- [0067-inline-device-directory.md](0067-inline-device-directory.md) — Windows 主窗口内的网络设备清单
- [0068-paired-focus-and-quality.md](0068-paired-focus-and-quality.md) — Windows 两个重点对端与方向性测量趋势
- [0069-private-event-evidence.md](0069-private-event-evidence.md) — 私网事件与本机路径记录
- [0070-host-server.md](0070-host-server.md) — Linux 接收端优先复用宿主机并保留独立模式
- [0071-server-full-install.md](0071-server-full-install.md) — 原生 Linux 默认合装 Server 和 Full，私网面板受限加装
- [0072-local-collection-and-rebind.md](0072-local-collection-and-rebind.md) — 同机采集、用途统计、重新绑定与 GHCR
- [0073-project-license.md](0073-project-license.md) — 主项目与 SDK 统一采用 MIT 许可证
- [0074-windows-link-health.md](0074-windows-link-health.md) — Windows 本机连接状态记录与探测结果关联
- [0075-passive-link-quality.md](0075-passive-link-quality.md) — Full 入站序号缺口估算和已有心跳时延
- [0076-windows-full-core-refresh.md](0076-windows-full-core-refresh.md) — 已保留身份的 Windows Full 核心更新
