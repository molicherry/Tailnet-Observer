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
