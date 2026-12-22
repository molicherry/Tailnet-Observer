# ADR-0001: 锁定 Phase 0 上游源码版本与 G01–G03 最小补丁方案

- **状态**：Accepted（Phase 0 源码基线已锁定；实机与编译验证待完成）
- **日期**：2026-12-10
- **关联 PRD ID**：`D02`, `D07`, `T23`, `T24`, `T27`, `T32`, `T33`, `T38`, `T41`, `T73`, `G01`, `G02`, `G03`

## 1. 背景与问题

启动 Phase 0（`G01–G03`）前，必须先确定四条上游源码线的可复现稳定版本/commit，并在真实源码上验证：
1. 官方 `tailscale` 与 `mihomo` 所依赖的 `metacubex/tailscale` 能否以最小非阻塞补丁导出「逐对端 × 逐路径」流量计数与选路事件（`G01`）；
2. `mihomo` 的 `tailscale` 出站如何解析配置、惰性启动 `tsnet.Server` 并在重载时安全关闭（`G02`）；
3. `FlClash` 是否会在订阅导入/合并阶段丢弃 `proxies[].observer` 自定义字段，从而决定能否在不改动 Flutter UI 的前提下完成 `G03`。

## 2. 锁定的上游版本清单（2026-12-10 实测验证）

| 补丁轨 | 上游仓库 | 锁定标签 / 版本 | 完整 Commit SHA |
|---|---|---|---|
| `upstream/tailscale` | `https://github.com/tailscale/tailscale.git` | `v1.106.4` | `495fc46e0376ace00c2c941cafd9d43a7be01e73` |
| `upstream/metacubex-tailscale` | `https://github.com/metacubex/tailscale.git` | `v0.0.0-20260821153257-ff0ecd818181`（来自 `mihomo v1.19.34` `go.mod`） | `ff0ecd81818198276db45f60d6912b4ef518fac4` |
| `upstream/mihomo` | `https://github.com/MetaCubeX/mihomo.git` | `v1.19.34` | `0455d0d28c4526937380505153e65a843d8612e8` |
| `upstream/flclash` | `https://github.com/chen08209/FlClash.git` | `v0.9.5`（其 `core/Clash.Meta` 子模块指向 `fea29264f541cba170bb8b7dda84697aa1dbcc3b`） | `deba70d80d2af509171f9c6465de9d14719f0399` |

> 注：Windows 预编译 `wintun.dll` 版本与校验和将在 `G04`（Windows 实机环境）验证时补充锁定；`FlClash` 内嵌的 `core/Clash.Meta` 与 `mihomo v1.19.34` 差异及 Go 工具链版本（`mihomo/go.mod` 为 `go 1.20`、`FlClash/core/go.mod` 为 `go 1.27.0`、本仓库 `go 1.26`）将在原型编译阶段核对对齐。

## 3. 决策与源码核查结论

1. **`G01`（核心观测补丁路径）**：
   - 官方 `v1.106.4` 与 `metacubex ff0ecd81` 的 `wgengine/magicsock` 结构高度一致，且均内置了无锁 `connCounter` 与分路径全局计数器。
   - 确认 4 处无锁数据面归因点：出站 Direct/PeerRelay 在 `endpoint.go` `(*endpoint).send`（`de.mu.Unlock()` 之后）；出站 DERP 在 `endpoint.go` `(*endpoint).send`；入站 Direct/PeerRelay 在 `magicsock.go` `(*Conn).receiveIP`（**不依赖 `buildfeatures.HasNetLog`**）；入站 DERP 在 `derp.go` `(*Conn).recv`。
   - 选路变更在 `endpoint.go` `setBestAddrLocked` / `clearBestAddrLocked` 复制状态后通过有界非阻塞通道发出，不在持 `de.mu` 期间执行任何外部 I/O。
2. **`G02`（Mihomo `Tailscale` 出站接入）**：
   - `adapter/parser.go` 使用 `structure.NewDecoder`（未启用 `ErrorUnused`），在 `adapter/outbound/tailscale.go` 的 `TailscaleOption` 增加 `Observer *ObserverOption` 字段即可直接接收 `proxies[].observer`。
   - `t.server` 在 `NewTailscale` 构造但在 `ensureStarted` → `start()` 中惰性启动；Observer SDK 必须在 `t.server.Start()` 成功后再绑定启动，并在 `Close()` 中随 `t.cancel()` 完整退出，确保不提前唤醒未使用的出站，也不在配置重载后泄漏 goroutine。
3. **`G03`（FlClash 零 UI 订阅直配可行性）**：
   - 核查 `lib/models/profile.dart`（`update` / `saveFile`）与 `core/config.go` / `core/profile_base.go`（`mergeProfileBase`）：订阅 YAML 经 `UnmarshalRawConfig` 校验后直接原样存储，合并配置时以原始 `*yaml.Node` AST 保留 `proxies` 全部嵌套字段并传给 Mihomo `ParseRawConfig` → `adapter.ParseProxy`。
   - **结论**：无需修改 FlClash Flutter UI 或 Dart 模型，订阅中的 `proxies[].observer` 可直达 Go 内核；Android 底层防回环借助 `core/protect.go`（`socketProtector`）衔接公网备用拨号。

## 4. 影响与合规核查

- **受影响文档**：同步更新 [docs/UPSTREAM.md](../UPSTREAM.md) 与 [test/phase0/](../../test/phase0/README.md) 对应 `REPORT.md`。
- **安全与隐私边界**：禁止把观测钩子耦合进路由/NAT 决策；`FlClash` 原 Flutter UI 保持零改动（`D07`）。
- **未完成验证**：以上为源码级实证；尚待实际编译补丁、`go test`、Linux/Android/Windows 实机测试验证后才可标记 `G01–G03` 为 `PASS`。
