# Phase 0 技术准入验证报告（G02：Mihomo `tailscale` 出站拨号与生命周期）

- **Gate ID**：`G02`
- **日期**：2026-12-10
- **执行人**：Phase 0 Track 1（Core Hooks / Mihomo Lifecycle / FlClash Diff）
- **状态**：`IN_PROGRESS`（`proxies[].observer` 解析、互斥凭据校验与脱敏、惰性启动保护、10 次连续重载零 Goroutine 泄漏、多出站同 `StateDir` 身份去重、只读 Underlay 证据记录、`go vet`、`no_tailscale` 裁剪编译与干净补丁应用测试均已通过；待补真实 Tailnet 账号入网、`tsnet` 实际拨号与真实对端通信集成验证）
- **关联 PRD ID**：`D07`, `T32`, `T34`, `T35`, `T38`, `T40`, `AT08`, `G02`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `mihomo` | `https://github.com/MetaCubeX/mihomo.git` | `v1.19.34` (`0455d0d28c4526937380505153e65a843d8612e8`) | `go.mod` 声明 `go 1.20`；补丁 [`0001-tailscale-observer-lifecycle.patch`](../../../upstream/mihomo/0001-tailscale-observer-lifecycle.patch)（`4 files changed, 1607 insertions(+), 31 deletions(-)`，零 `go.mod`/`go.sum` 修改） |
| `metacubex-tailscale` | `https://github.com/metacubex/tailscale.git` | `ff0ecd81818198276db45f60d6912b4ef518fac4` | 挂载 G01 补丁 [`0001-magicsock-observer-hooks.patch`](../../../upstream/metacubex-tailscale/0001-magicsock-observer-hooks.patch) 提供 `MagicSock` 计数与订阅接口 |
| 测试硬件 / OS / 工具链 | Linux `linux/amd64`，Intel Xeon @ 2.30GHz（2 vCPU） | `go version go1.24.3 linux/amd64` | 仅测试时临时在隔离目录使用 `replace` 指向本地 `metacubex-tailscale`，导出补丁严格限定 `adapter/` |

### 1.1 补丁结构与生命周期契约

1. `adapter/outbound/tailscale.go`（最小修改）：
   - `Tailscale` 结构体新增 `observer *tailscaleObserverRuntime`；`TailscaleOption` 新增 `Observer *TailscaleObserverOption \`proxy:"observer,omitempty"\``。
   - `NewTailscale` 构造前执行 `option.Observer.Validate()`，随后仅以 `newTailscaleObserverRuntime(option)` 初始化为**休眠态**（绝对不调用 `t.start()`），并将 `tsnet.Server` 的 `SystemDialer`、`SystemPacketListener` 与 `LookupHook` 包裹只读观测记录器。
   - `(*Tailscale).start()` 仅在 `t.server.Start()` 返回成功后（`t.serverStarted = true`）调用 `t.observer.startServer(t.ctx, t.server)`；`startServer` 仅启动受 `wg` 追踪的异步 `bootstrapAndRun` Goroutine，避免 `LocalClient().StatusWithoutPeers` 阻塞 `startOnce.Do` 与网络数据面（`D04`/`T26`/`T45`）。
   - `(*Tailscale).Close()` 调用 `t.observer.stop()` 同步取消子上下文、关闭事件订阅并阻塞等待收集与异步启动 Goroutine 退出。
2. `adapter/outbound/tailscale_observer.go`（新增，构建标签 `//go:build with_gvisor && !no_tailscale`）：
   - `TailscaleObserverOption`：完整解析 `enabled`、`server`、`server-node-id`、`server-tailnet-ip`、`token`、`bootstrap-token`、`token-ref`、`mode`、`transport`、`public-backup-url`、`public-fallback-enabled`、`public-fallback-url`、`mobile-battery-adaptive`（依托 `structure.DefaultKeyReplacer` 同步兼容 snake_case 与 kebab-case）。
   - `Validate()` 与 `T40` 脱敏：`Token` / `BootstrapToken` / `TokenRef` 互斥校验；`ServerTailnetIP` 严格校验合法 IP 并拒绝 FakeIP（`198.18.0.0/15`）及非 Tailnet 地址（须属于 `100.64.0.0/10` 或 `fd7a:115c:a1e0::/48`），同时校验与方案 A（`http://`）IP 一致性；`Enabled == true` 时强校验 `Server` 非空、无内嵌 `userinfo`、无查询凭据参数；`PublicBackupURL` / `PublicFallbackURL` 强制 `https` 且互斥冲突校验；`RedactedSummary()` / `String()` / `RedactedTailscaleOptionSummary()` 对 Token、BootstrapToken、AuthKey 与 URL 查询字符串严格脱敏。
   - `ObserverIdentityKey(canonicalStateDir, nodeKey)` + `globalObserverIdentities`：规范化 `StateDir`（`Abs` + `EvalSymlinks`）与 `NodeKey` 生成稳定去重键；通过 `observerIdentityEntry`（`owner` + `waiters`）保障同身份多出站仅首个主实例激活采集，从属实例进入 `deduplicated = true`，主 `owner` 调用 `Close()` 释放后通过 `promoteToPrimary()` 自动接管提升下一活跃等待实例（`T35`/`T38`/`AT08`）。
   - `tailscaleUnderlayEvidence`：64 条定长环形缓冲只读包装器，非阻塞记录底层 `dial` / `listen_packet` / `lookup` 的目标、`dialer-proxy`、耗时与错误摘要，并在截断至 120 字符前先由 `sanitizeEvidenceError()` 对 `tskey-`、`obs_*`、`Bearer`、URL `userinfo`/查询凭据、`token=`/`secret=`/`password=` 及 PEM 私钥执行脱敏替换（`T40`），原样透传返回值，不修改任何拨号、DNS 或路由行为。
3. `adapter/tailscale_observer_test.go` 与 `adapter/outbound/tailscale_observer_test.go`（新增）：避免 `adapter` 与 `adapter/outbound` 循环引用，分别验证完整 `adapter.ParseProxy` YAML 链路及出站内部校验、惰性、重载、去重、Underlay 包装语义。

---

## 2. 验证步骤与复现命令

```bash
# 在浅克隆的 mihomo v1.19.34 (0455d0d2) 中（临时 replace 指向含 G01 补丁的 metacubex-tailscale）
git -C /tmp/phase0-verify-mh apply --check /path/to/repo/upstream/mihomo/0001-tailscale-observer-lifecycle.patch

# 1. 竞态检查 + ParseProxy 端到端解析 + 校验脱敏 + 惰性 + 重载泄漏 + 身份去重 + Underlay 观测
go test -tags with_gvisor -race -v ./adapter ./adapter/outbound -run TestTailscaleObserver

# 2. 静态检查与 no_tailscale 裁剪构建兼容性验证
gofmt -l adapter/
go vet -tags with_gvisor ./adapter ./adapter/outbound
go build -tags "with_gvisor,no_tailscale" ./adapter ./adapter/outbound
```

---

## 3. 实测数据与原始证据

### 3.1 `adapter` 与 `adapter/outbound` 实测输出（`-tags with_gvisor -race`）

```text
=== RUN   TestTailscaleObserver_ParseProxyEndToEnd
--- PASS: TestTailscaleObserver_ParseProxyEndToEnd (0.12s)
PASS
ok  	github.com/metacubex/mihomo/adapter	1.175s
=== RUN   TestTailscaleObserver_DecodeAndValidationRedaction
    --- PASS: TestTailscaleObserver_DecodeAndValidationRedaction/conflicting-token-and-bootstrap (0.00s)
    --- PASS: TestTailscaleObserver_DecodeAndValidationRedaction/conflicting-bootstrap-and-tokenref (0.00s)
    --- PASS: TestTailscaleObserver_DecodeAndValidationRedaction/empty-server-when-enabled (0.00s)
    --- PASS: TestTailscaleObserver_DecodeAndValidationRedaction/invalid-server-tailnet-ip (0.00s)
    --- PASS: TestTailscaleObserver_DecodeAndValidationRedaction/fakeip-server-tailnet-ip-rejected (0.00s)
    --- PASS: TestTailscaleObserver_DecodeAndValidationRedaction/public-server-tailnet-ip-rejected (0.00s)
    --- PASS: TestTailscaleObserver_DecodeAndValidationRedaction/scheme-a-ip-conflict (0.00s)
    --- PASS: TestTailscaleObserver_DecodeAndValidationRedaction/public-backup-rejects-http (0.00s)
    --- PASS: TestTailscaleObserver_DecodeAndValidationRedaction/server-url-query-secret-rejected (0.00s)
--- PASS: TestTailscaleObserver_DecodeAndValidationRedaction (0.11s)
=== RUN   TestTailscaleObserver_LazyStartGuarantee
--- PASS: TestTailscaleObserver_LazyStartGuarantee (0.00s)
=== RUN   TestTailscaleObserver_ReloadLifecycleZeroGoroutineLeak
--- PASS: TestTailscaleObserver_ReloadLifecycleZeroGoroutineLeak (0.01s)
=== RUN   TestTailscaleObserver_SharedStateDirIdentityDeduplication
--- PASS: TestTailscaleObserver_SharedStateDirIdentityDeduplication (0.00s)
=== RUN   TestTailscaleObserver_StartServerNonBlockingDataPath
--- PASS: TestTailscaleObserver_StartServerNonBlockingDataPath (0.00s)
=== RUN   TestTailscaleObserver_UnderlayEvidenceReadOnlyNonBlocking
--- PASS: TestTailscaleObserver_UnderlayEvidenceReadOnlyNonBlocking (0.00s)
PASS
ok  	github.com/metacubex/mihomo/adapter/outbound	1.178s
```

### 3.2 静态检查、裁剪构建与安全基线检查

- `gofmt -l adapter/`：无未格式化文件。
- `go vet -tags with_gvisor ./adapter ./adapter/outbound`：退出码 `0`。
- `go build -tags "with_gvisor,no_tailscale" ./adapter ./adapter/outbound`：退出码 `0`（确认关闭 Tailscale 特性编译标签时不破坏 `tailscale_stub.go`）。
- 独立克隆 `0455d0d2` `git apply --check`：退出码 `0`。
- 全仓库补丁扫描 `rg -n "InsecureSkipVerify" upstream/`：无匹配。

---

## 4. 准入结论与遗留风险

- **结论**：`IN_PROGRESS`（已通过解析、生命周期、并发竞态与裁剪编译验证；尚缺真实 control plane 注册入网实测，暂不得标为 `PASS`）
- **已验证项**：`adapter.ParseProxy` YAML 透传、互斥凭据与 FakeIP/非 Tailnet 地址拒止、配置及 Underlay `ErrSummary` 秘钥正则脱敏、`NewTailscale` 惰性不唤醒、异步非阻塞 `startServer`/`bootstrapAndRun` 启动、10 轮热重载 `runtime.NumGoroutine()` 归回基线（0 泄漏）、同 `StateDir`/节点去重与主所有者 `Close()` 故障切换接管（`promoteToPrimary`）及只读 Underlay 证据包装。
- **未验证项与剩余风险**：
  1. **真实 `tsnet.Server.Start()` 与 Tailscale 控制面入网实测未执行**：当前离线沙箱无 Tailscale/Headscale 真实账号及协调服务器，`startWithBinding` 使用本地测试桩 `stubMagicSock`，尚未触发真实 `tsnet` 登录、`LocalClient().StatusWithoutPeers()` 与真实 `tsnet` Dialer 上报（`AT08`）。
  2. **完整 `Observer Server` 上报端到端联调未执行**：`tailscaleObserverRuntime` 当前仅覆盖本地采集订阅与快照循环，具体 HTTP/HTTPS/TLS/gRPC 上报通道需在接入 `pkg/sdk` 后与 `Observer Server` 联合实测。
- **后续处理 / 关联 ADR**：[`docs/adr/0001-pin-upstream-commits.md`](../../../docs/adr/0001-pin-upstream-commits.md)、[`docs/PROTOCOL.md`](../../../docs/PROTOCOL.md)、[`docs/ARCHITECTURE.md`](../../../docs/ARCHITECTURE.md)
