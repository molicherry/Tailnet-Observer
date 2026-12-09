# TESTING.md — 测试策略、性能基准与发布准入规范

> 状态：Phase 0 测试体系规划  
> 权威依据：[PRD.md](../PRD.md)（第 12、13 节；`G01–G08`、`AT01–AT34`）

---

## 1. 测试分层与真实性红线

- **核心原则**：严禁使用 UI 模拟数据替代系统级真实集成测试；所有 `AT01–AT34` 验收必须保留环境、版本、输入、步骤、实际输出与失败证据。
- **测试分层**：
  1. **单元测试**：协议编解码、4 时间戳时钟估计（`T77`）、多采集器仲裁与同源计数器去重（`T78`）、HuJSON 局部保留与 ETag 冲突检测、状态机转换（`T80`）、敏感字段白名单（`T40`）。
  2. **故障注入测试**：队列满载溢出、磁盘缓慢/满载、Server/Manager 失联、Tunnel Origin 越权请求、伪造代理头、TLS 降级拦截、HTTP 412 并发编辑冲突、`T80` 确认超时与进程重启恢复。
  3. **多端联调与真机实测**：Linux/Docker/Windows x64 完整客户端、未 root Android 实机增强版 FlClash APK、真实官方 Tailscale 控制平面与 VPS `derper` + 同机 `tailscaled` 验证。

---

## 2. Phase 0 技术准入追踪（`G01–G08`）

| Gate | 验证聚焦 | 归档路径 |
|---|---|---|
| `G01` | 官方核心与 MetaCubeX 分支实测选路归因与逐对端逐路径计数 | `test/phase0/g01-core-hooks/` |
| `G02` | Mihomo 代理拨号、UDP、多出站、懒启动与重载生命周期 | `test/phase0/g02-mihomo-lifecycle/` |
| `G03` | 未 root Android 实机无 UI 订阅直配、tsnet 上报、防回环、省电、A/C 验证 | `test/phase0/g03-android-flclash/` |
| `G04` | Windows x64 服务、官方签名 `wintun.dll`、RDP、无人值守、卸载与签名清单 | `test/phase0/g04-windows-full/` |
| `G05` | 官方 Tailscale 控制平面登录、A/C（关闭官方 HTTPS/MagicDNS）、OAuth scope、HuJSON/ETag | `test/phase0/g05-controlplane/` |
| `G06` | Runner 最小权限、同 revision `tailscaled`、DNS-01/自定义端口、`T80` 自动回退 | `test/phase0/g06-derp-runner/` |
| `G07` | Manager 独立 HTTPS/CLI 审批、Origin 隔离、路由验证、时钟/缓存故障注入 | `test/phase0/g07-isolation/` |
| `G08` | 三种接入模式内存/CPU/吞吐/电量/磁盘基准测量并冻结正式定量指标 | `test/phase0/g08-benchmarks/` |

---

## 3. 性能基线测量规范（`PRD 12.1`）

在 50 个逻辑节点、≥ 10 个并发活跃客户端、每活跃客户端 ≤ 10 条活跃链路基准下，采用**同版本开启 vs 关闭 SDK 对照组**实测：
- Agent Lite 常驻内存（目标 ≤ 30 MiB）；
- Full/Embedded SDK 额外内存（目标 ≤ 15 MiB）与稳态额外 CPU（目标 ≤ 单核 1%）；
- Server 常驻内存（目标 ≤ 150 MiB）；
- 网络吞吐损失（目标 ≤ 3%）与队列满/HTTP 超时不阻塞数据面；
- Android 真实设备前后台电量对比与省电自适应验证。

所有 Phase 0 冻结后的量化门槛变更必须通过 ADR 审批，禁止静默放宽或删除测试。
