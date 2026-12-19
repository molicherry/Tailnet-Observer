# test/phase0/ — Phase 0 技术准入（G01–G08）验证工作区

本目录用于归档 Phase 0 各个技术准入项（`G01–G08`，见 [PRD.md](../../PRD.md) 13.1 节与 [docs/ROADMAP.md](../../docs/ROADMAP.md)）的可复现原型、测试日志、基准数据与实机报告。

每个子目录在宣布对应 Gate 退出前，必须基于 [TEMPLATE.md](TEMPLATE.md) 提交完整的 `REPORT.md` 与脱敏实测证据：

- `g01-core-hooks/` — 官方核心与 MetaCubeX 分支路径与逐对端流量计数钩子原型
- `g02-mihomo-lifecycle/` — Mihomo 代理拨号、UDP 与重载生命周期验证
- `g03-android-flclash/` — Android 真机以普通应用权限验证零 UI 订阅直配、上报防回环与省电测试报告
- `g04-windows-full/` — Windows x64 服务、官方签名 `wintun.dll`、RDP 与卸载验证
- `g05-controlplane/` — 官方 Tailscale 登录、A/C 模式、OAuth scope 与 HuJSON/ETag 条件更新实测
- `g06-derp-runner/` — Runner 最小权限、同 revision `tailscaled`、DNS-01 与 `T80` 回退状态机验证
- `g07-isolation/` — Manager 独立审批、Tunnel Origin 隔离、时钟估计与缓存故障注入
- `g08-benchmarks/` — 资源、吞吐、电量与数据库压测基线数据（冻结 ADR 依据）

八个 gate 的当前结论、剩余阻塞按资源分类、以及 Phase 0 的退出判定，统一见 [`docs/PHASE0-EXIT-REVIEW.md`](../../docs/PHASE0-EXIT-REVIEW.md)。新增或更新任一 gate 报告后，应同步刷新该评审的第 2 节状态表。

在本机准备 G03 或 G04 前，可先运行[构建条件清点](LOCAL-CHECK.md)。该脚本不连接设备，不改变准入结论。

[2026-12-12 本机复验](LOCAL-2026-12-12.md)记录 Lite 真实快照、G01 双上游复验、Android 设备条件、Windows 服务宿主与本机 WhoIs 比对。

[2026-12-12 方案 A 实网复验](SCHEME-A-2026-12-12.md)记录同机两个独立节点的注册、快照上报、权限隔离、重放、重连和清理。

[2026-12-12 方案 A 跨主机实测](SCHEME-A-CROSS-HOST-2026-12-12.md)记录 Windows x64 Lite 向 Linux amd64 临时 tsnet 节点上报快照、重开监听与 SQLite 后读回和重放，以及临时节点与数据库清理结果。

[2026-12-13 方案 C 离线测试与双栈预检](SCHEME-C-LOCAL-2026-12-13.md)区分内存 TLS 测试和真实 Tailnet 路由复核。公共 CA 跨主机实测待执行。
