# Phase 2 Server + Lite 交付核对

2026-12-14，依据 [PRD 第 14 节](../PRD.md) 的 D06、T17、T40、T53、T54、T75、T76，
以及 AT01、AT05、AT13、AT23、G05、G07 的相关部分。

**阶段仍在进行。** 现有网络已通过方案 A 私网实测，尚缺两项官方功能都关闭时的专门实网记录。
本次按项目负责人决定保留该项，未调整现网 DNS、官方证书开关、ACL 或现有客户端所属网络。

## 退出条件与证据

| 第 14 节检查项 | 结论 | 已验证范围 |
|---|---|---|
| 方案 A 无官方 HTTPS Certificates 和 MagicDNS | 待补实网 | [同机](../test/phase0/SCHEME-A-2026-12-12.md)与[跨主机](../test/phase0/SCHEME-A-CROSS-HOST-2026-12-12.md)均验证固定 Tailnet IP、对端身份、注册、ACK、重放及重连。本次使用的真实网络启用了 MagicDNS |
| 自有域名方案 C | 通过本轮实测 | [Windows 至 Linux 双栈记录](../test/phase2/SCHEME-C-2026-12-14.md)覆盖公共 CA 证书、Host、SNI、指定 Tailnet IPv4/IPv6、节点身份、读写与重连。证书由临时 HTTP-01 路由验证，续期另行处理 |
| Server-only 可用 | 通过本轮实测 | [首次配对与重启](../test/phase2/PRIVATE-RUNTIME-2026-12-13.md)、[私网 Web](../test/phase2/PRIVATE-WEB-2026-12-14.md)、[备份与 v3 升级](../test/phase2/PRIVATE-UPGRADE-2026-12-14.md)验证独立服务，无需 Manager 或 Runner |
| 按独立授权验收 Tunnel | 通过本轮授权范围 | [四组开关及 HTTPS 实测](../test/phase2/TUNNEL-2026-12-14.md)覆盖只读 Web、备用授权、压缩上报、幂等确认和回撤。数据为合成样本，网络故障信号由测试程序注入。未把真实监控库接入公网 |

常驻私网在 `5c6116c` 验证。新增入口使用隔离测试程序，源码与程序摘要见上表中的 Tunnel 记录。
新版 Lite 另以只读方式对原私网服务核验状态、基础诊断、采集器、链路、周窗口和自选时段。
[多采集器](../test/phase2/MULTI-COLLECTORS-2026-12-14.md)、
[节点名称与状态](../test/phase2/NODE-PRESENCE-2026-12-14.md)、
[方向矩阵](../test/phase2/LINK-VIEWS-2026-12-14.md)和
[单向历史](../test/phase2/LINK-HISTORY-2026-12-14.md)均有独立记录。

## 方案 A 余项复验

1. 准备一张与现网分开管理的官方测试 Tailnet。由该网络管理员核实 DNS 页面上 MagicDNS 和
   HTTPS Certificates 均未启用，记录日期与开关状态。单个客户端忽略 DNS、改用 IP 或未安装证书
   都无法证明整个测试网络满足条件。不为此次复验切换现网账户或关闭现网功能。
2. 在登录这张网络的专用测试客户端上按[方案 A 跨主机流程](SCHEME-A-FIELD-TEST.md)
   执行，临时 Server 也要加入同一测试网。无需配置私有 CA 或 DNS 名称。
3. 核对两个不同的节点身份、同一 Tailnet、对端 WhoIs、固定 IP 通路、注册与上报确认、
   只读权限、重放去重和重新打开后的首次接收时间。确认临时节点注销、数据清理、退出码为 0
   以及程序最终的 `PASS`。单独记录未完成或失败步骤。
4. 在 `test/phase2/` 添加脱敏证据并回填本表。只记录开关、平台、版本、步骤、结论和限制，
   不附登录地址、配对帧、真实域名、IP、凭据、截图或原始状态。

## 验证边界

本表只判定 Phase 2 的退出条件。未验证生产连接器直连、实际全网中断和 Android 防回环，
不能据此关闭全部 AT13、AT23 或 G07。首次自动常驻配对、整机重启、证书续期与长期运行还需
专项记录。Full、Embedded、Manager、Runner 和公开发布按[路线图](ROADMAP.md)另行跟踪。
