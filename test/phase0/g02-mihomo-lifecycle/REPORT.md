# Phase 0 技术准入验证报告（G02：Mihomo `tailscale` 出站拨号与生命周期）

- **Gate ID**：`G02`
- **日期**：2026-12-10
- **状态**：`IN_PROGRESS`（源码调研已完成，待编写最小补丁与重载/多出站单元测试）
- **关联 PRD ID**：`D07`, `T32`, `T34`, `T35`, `T38`, `AT08`

---

## 1. 固定上游与环境

| 仓库 / 组件 | 来源 | 固定版本 / Commit |
|---|---|---|
| `mihomo` | `https://github.com/MetaCubeX/mihomo.git` | `v1.19.34` (`0455d0d28c4526937380505153e65a843d8612e8`) |
| `metacubex-tailscale` | `https://github.com/metacubex/tailscale.git` | `v0.0.0-20260821153257-ff0ecd818181` (`ff0ecd81818198276db45f60d6912b4ef518fac4`) |
| 调研方式 | 本地浅克隆源码静态核查（尚未运行补丁编译与实网测试） | Windows amd64 / Go 1.26.1 |

---

## 2. 源码核查发现

1. **YAML 配置解析（`adapter/parser.go` + `adapter/outbound/tailscale.go`）**：
   - `adapter/parser.go:12` 使用 `structure.NewDecoder(structure.Option{TagName: "proxy", WeaklyTypedInput: true, KeyReplacer: structure.DefaultKeyReplacer})`，未启用 `ErrorUnused`。
   - 在 `TailscaleOption`（`adapter/outbound/tailscale.go:54–67`）中补充 `Observer *ObserverOption \`proxy:"observer,omitempty"\`` 即可直接解析 `proxies[].observer` 配置块。
2. **惰性启动与 `tsnet` 实例复用（`adapter/outbound/tailscale.go:148–204`）**：
   - `NewTailscale` 仅创建 `outbound.server = &tsnet.Server{...}` 结构体但**不立即入网**；实际启动在首次 `DialContext` / `ListenPacketContext` / `ExchangeContext` 调用 `ensureStarted()` → `start()` 时发生。
   - **关键生命周期要求（`PRD 7.5`）**：Observer SDK 不得在 `NewTailscale` 时主动调用 `t.start()`（避免唤醒本来未启用的出站）；应在 `t.server.Start()` 成功且 `t.serverStarted = true` 之后，绑定该 `t.server` 实例启动 SDK（通过 `t.server.Netstack` / `Dial` 进行 Tailnet 上报，通过 `t.server.LocalClient()` 读取状态与节点映射）。
3. **配置重载与优雅关闭（`adapter/outbound/tailscale.go:467–479`）**：
   - `Close()` 会调用 `t.cancel()` 取消内部 `t.ctx` 并在 `t.serverStarted == true` 时关闭 `t.server`。SDK 必须派生自 `t.ctx`，在 `Close()` 中同步停止采集、探测与上报任务，确保重复重载不产生 Goroutine 泄漏或旧实例残留上报（`T38`）。
4. **Underlay 拨号证据来源**：
   - `tsnet.Server` 注入了 `SystemDialer`、`SystemPacketListener`（经 `outbound.dialer` 支持 `dialer-proxy`）及 `LookupHook`，可在外层封装只读观测回调记录实际底层拨号目标、代理名与错误，同时严禁改变 `DialContext`/`ListenPacket` 行为。

---

## 3. 下一步待实测事项

- [ ] 在 `upstream/mihomo` 编写 `TailscaleOption.Observer` 解析与生命周期挂载最小补丁；
- [ ] 验证多出站共享同 `StateDir`/同节点身份去重（`T35`/`AT08`）、配置连续重载 10 次无 Goroutine 泄漏，以及惰性未启动出站不被 Observer 提前唤醒。
