# Phase 0 技术准入验证报告（G02：Mihomo `tailscale` 出站拨号与生命周期）

- **Gate ID**：`G02`
- **日期**：2026-12-10（2026-12-11 增补真实入网、`T81` 入站补丁及非 Android 侧 `AT35` 反向入站实测）
- **执行人**：Phase 0 Track 1（Core Hooks / Mihomo Lifecycle / FlClash Diff）
- **状态**：`IN_PROGRESS`（`proxies[].observer` 解析、互斥凭据校验与脱敏、惰性启动保护、10 次连续重载零 Goroutine 泄漏、多出站同 `StateDir` 身份去重、只读 Underlay 证据记录、`proxies[].inbounds`（`T81` / 方案 A）叠加补丁 [`0002-tailscale-inbound-forwarding.patch`](../../../upstream/mihomo/0002-tailscale-inbound-forwarding.patch) 的环回校验/并发与空闲超时控制/优雅关闭零泄漏/与 `observer.enabled: false` 解耦及 `ParseProxy` 端到端测试、`go vet`、`no_tailscale` 裁剪编译、干净叠加补丁应用测试、**真实 Tailnet 控制平面入网与对端出站拨号（3.3）**，以及**真实 Tailnet 反向入站 `AT35` 非 Android 侧实测（3.6）**均已通过；仍待 `Observer Server` 上报联调及 Android 真机实测 `AT09`/`AT10`/`AT33`/`AT35`）
- **关联 PRD ID**：`D07`, `D09`, `T32`, `T34`, `T35`, `T38`, `T39`, `T40`, `T73`, `T81`, `AT08`, `AT35`, `G02`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `mihomo` | `https://github.com/MetaCubeX/mihomo.git` | `v1.19.34` (`0455d0d28c4526937380505153e65a843d8612e8`) | `go.mod` 声明 `go 1.20`；基础补丁 [`0001-tailscale-observer-lifecycle.patch`](../../../upstream/mihomo/0001-tailscale-observer-lifecycle.patch)（`4 files changed, 1607 insertions(+), 31 deletions(-)`）+ 叠加补丁 [`0002-tailscale-inbound-forwarding.patch`](../../../upstream/mihomo/0002-tailscale-inbound-forwarding.patch)（`4 files changed, 1311 insertions(+)`），均零 `go.mod`/`go.sum` 修改 |
| `metacubex-tailscale` | `https://github.com/metacubex/tailscale.git` | `ff0ecd81818198276db45f60d6912b4ef518fac4` | 挂载 G01 补丁 [`0001-magicsock-observer-hooks.patch`](../../../upstream/metacubex-tailscale/0001-magicsock-observer-hooks.patch) 提供 `MagicSock` 计数与订阅接口 |
| 测试硬件 / OS / 工具链 | Linux `linux/amd64`，Intel Xeon @ 2.30GHz（2 vCPU）；真实联调为 Debian 12 / AMD EPYC 7K83 | 单测 `go1.24.3`；真实联调 `go1.27.5` | 仅测试时临时使用 `replace` 指向本地 `metacubex-tailscale`，导出补丁严格限定 `adapter/`；真实联调已接入真实 Tailnet 控制平面（见 3.3） |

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

### 1.2 叠加补丁 `0002`：`proxies[].inbounds` 入站端口转发（`T81` / 方案 A / `ADR-0002`）

1. **`adapter/outbound/tailscale.go` 扩展点（+12 行）**：
   - `Tailscale` 新增 `inbounds *tailscaleInboundRuntime`；`TailscaleOption` 新增 `Inbounds []TailscaleInboundOption \`proxy:"inbounds,omitempty"\``。
   - `NewTailscale` 构造期先调用 `validateTailscaleInbounds(option.Inbounds)`；当 `inbounds` 为空时返回 `nil` 并 **100% 保持 `T32` 惰性语义**；仅当 `inbounds` 非空时调用 `outbound.inbounds.startAsync(outbound.ctx, outbound.ensureStarted, outbound.server)` 异步唤醒同一 `tsnet.Server` 并在其上执行 `Listen("tcp", ":<port>")`（不阻塞 `ParseProxy`）。
   - `(*Tailscale).Close()` 在等待 `startOnce.Do` 后依次调用 `t.inbounds.stop()`、`t.observer.stop()` 与 `t.server.Close()`，同步取消上下文、关闭全部 `net.Listener` 与活跃转发连接并 `wg.Wait()` 归零。
2. **`adapter/outbound/tailscale_inbound.go` 安全护栏与转发契约（`//go:build with_gvisor && !no_tailscale`）**：
   - **强制字面回环目标**：仅允许 `network: tcp`（默认）与 `listen: ":<port>"`（`1..65535`，单出站上限 16 条，监听 port 不可重复）；`target` 必须为字面量 `127.0.0.0/8` 或 `[::1]:<port>`，拒绝所有域名/主机名（含 `localhost`）、LAN 私网 IP、CGNAT（`100.64.0.0/10`）、FakeIP（`198.18.0.0/15`）及未指定地址。
   - **禁止公网与局域网暴露扩展**：配置 `funnel: true` 或 `allow-lan: true` 时构造阶段立即报错拒绝；代码严禁调用 `ListenFunnel`。
   - **直连回环绕过代理与 TUN**：使用独立 `&net.Dialer{Timeout: 5 * time.Second}` 拨号本地目标，不经过 Mihomo 路由、`dialer-proxy` 或 TUN。
   - **有界资源与监控解耦**：`max-connections` 默认 `64`（上限 `512`），`idle-timeout` 默认 `300s`（上限 `3600s`）；超上限即时拒绝建连；启停逻辑完全独立于 `observer.enabled`，无任何 TLS 跳过或敏感凭据日志输出。

---

## 2. 验证步骤与复现命令

```bash
# 在干净的 mihomo v1.19.34 (0455d0d2) 中依次检查 0001 + 0002 叠加应用
git -C /tmp/phase0-verify-mh apply --check /path/to/repo/upstream/mihomo/0001-tailscale-observer-lifecycle.patch
git -C /tmp/phase0-verify-mh apply /path/to/repo/upstream/mihomo/0001-tailscale-observer-lifecycle.patch
git -C /tmp/phase0-verify-mh apply --check /path/to/repo/upstream/mihomo/0002-tailscale-inbound-forwarding.patch

# 1. 竞态检查 + ParseProxy 端到端解析 + Observer 与 Inbound 全量校验/惰性/并发/空闲/解耦/零泄漏测试
GOTOOLCHAIN=auto go test -tags with_gvisor -race -v -count=1 ./adapter ./adapter/outbound -run "TestTailscaleObserver|TestTailscaleInbound"

# 2. 静态检查、no_tailscale 裁剪构建兼容性与 TLS 安全基线验证
gofmt -l adapter/
GOTOOLCHAIN=auto go vet -tags with_gvisor ./adapter ./adapter/outbound
GOTOOLCHAIN=auto go build -tags "with_gvisor,no_tailscale" ./adapter ./adapter/outbound
rg -n "InsecureSkipVerify" /path/to/repo/upstream/mihomo/0002-tailscale-inbound-forwarding.patch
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

### 3.3 真实 Tailnet 入网实测（2026-12-11）

3.1 的全部结论都建立在 `startWithBinding` 的本地桩 `stubMagicSock` 上。本节把桩换成真实控制平面。

**环境与接入**：Debian 12 / `linux/amd64` / `go1.27.5`；`mihomo v1.19.34` 已应用 G02 补丁并 `replace` 至挂载 G01 补丁的 `metacubex-tailscale`；节点以 `tsnet` 用户态方式加入真实 Tailnet（单 Tailnet，符合 `D09`）。节点地址按 `docs/TESTING.md` 第 5.2 节第 4 条以 `100.64.0.0/10` 占位。

**驱动方式**：不直接调用 `tsnet`，而是走 `adapter.ParseProxy` 的完整配置解析链路，让 `proxies[].observer` 嵌套字段与 `auth-key` 一起进入被测代码：

```go
cfg := map[string]any{
    "name": "ts-g02", "type": "tailscale",
    "hostname": "mihomo-g02", "auth-key": os.Getenv("TS_AUTHKEY"),
    "state-dir": "/tmp/phase0-g02-state", // 需将 /tmp 加入 SAFE_PATHS，或改用相对路径 / HomeDir 子目录
    "ephemeral": true, "udp": true,
    "observer": map[string]any{
        "enabled": true, "server": "http://100.64.0.1:8080",
        "token": "obs_<redacted>",
    },
}
p, _ := adapter.ParseProxy(cfg)
conn, err := p.DialContext(ctx, &C.Metadata{NetWork: C.TCP, Host: "100.64.0.1", DstPort: 22})
```

**实测输出**：

```text
RESULT parse=OK name=ts-g02 type=Tailscale
RESULT dial target=100.64.0.1:22 OK elapsed=2.102s
RESULT dial target=100.64.0.2:22 OK elapsed=5.153s
RESULT dial target=100.64.0.3:22 OK elapsed=31ms
RESULT close=OK
```

首次 `DialContext` 触发 `ensureStarted` → `server.Start()`，2.102 秒完成控制平面握手并建立到真实对端的连接；后续调用复用已建立的 `netStack`，第三个目标降至 31 ms。`Close()` 正常返回。

**`observer` 字段确被解析的负向对照**（若字段被静默忽略，以下两例都不会报错）：

```text
CASE conflicting-token REJECTED: observer: token, bootstrap_token, and token_ref are mutually exclusive
CASE fakeip-tailnet-ip REJECTED: observer: server_tailnet_ip must not be a FakeIP address
CASE valid            ACCEPTED name=ts-neg
```

错误信息中的 `observer:` 前缀证明 `proxies[].observer` 经 `adapter.ParseProxy` 抵达了 `TailscaleObserverOption.Validate()`。FakeIP 拒止这一条同时为 `T39`（以及 `D06`/`T54`/`AT23`）与 `G03` 的 `server_tailnet_ip` 约束提供了运行时证据。

**联调中发现的工程约束**：

1. **`state-dir` 受 `constant/path.IsSafePath` 约束**：路径必须是 **Mihomo 配置目录 `C.Path.HomeDir()`**（Linux 默认为 `$HOME/.config/mihomo` 或 `$XDG_CONFIG_HOME/mihomo`，也可由 `-d` 指定，而非系统用户 `$HOME` 根目录）的子路径，或位于 `SAFE_PATHS` 环境变量（`filepath.SplitList` 分隔）；传入相对路径时会自动解析至 `HomeDir()` 内。直接传入未加入 `SAFE_PATHS` 的 `/tmp/...` 绝对路径会被拒绝并返回 `path is not subpath of home directory or SAFE_PATHS`。这是安全特性而非缺陷，部署文档需明确说明。
2. **首次拨号包含入网开销**：`ensureStarted` 的耗时（本机 2.1 s）会计入第一次 `DialContext`，不应被误判为拨号性能劣化。

**原始证据**：本地运行日志留存于验证机，未入库（含真实节点地址）。

### 3.4 `0002` 叠加补丁 `proxies[].inbounds`（`T81` / 方案 A）实测证据（2026-12-11）

**补丁 Diffstat**：`adapter/outbound/tailscale.go`（`+12`）、`adapter/outbound/tailscale_inbound.go`（`+541`）、`adapter/outbound/tailscale_inbound_test.go`（`+632`）、`adapter/tailscale_observer_test.go`（`+126`），合计 `4 files changed, 1311 insertions(+)`。

```text
=== RUN   TestTailscaleObserver_ParseProxyEndToEnd
--- PASS: TestTailscaleObserver_ParseProxyEndToEnd (0.14s)
=== RUN   TestTailscaleInbound_ParseProxyEndToEnd
    --- PASS: TestTailscaleInbound_ParseProxyEndToEnd/valid_loopback_with_observer_disabled (0.00s)
    --- PASS: TestTailscaleInbound_ParseProxyEndToEnd/reject_funnel (0.00s)
    --- PASS: TestTailscaleInbound_ParseProxyEndToEnd/reject_lan_target (0.00s)
    --- PASS: TestTailscaleInbound_ParseProxyEndToEnd/reject_allow_lan (0.00s)
    --- PASS: TestTailscaleInbound_ParseProxyEndToEnd/reject_hostname_localhost (0.00s)
    --- PASS: TestTailscaleInbound_ParseProxyEndToEnd/reject_cgnat_target (0.00s)
    --- PASS: TestTailscaleInbound_ParseProxyEndToEnd/reject_fakeip_target (0.00s)
--- PASS: TestTailscaleInbound_ParseProxyEndToEnd (0.01s)
PASS
ok  	github.com/metacubex/mihomo/adapter	1.200s
=== RUN   TestTailscaleInbound_ValidationMatrix
    --- PASS: TestTailscaleInbound_ValidationMatrix/valid/empty_rules (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/valid/ipv4_and_ipv6_loopback_literals (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/funnel_forbidden (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/allow_lan_forbidden (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/udp_unsupported_v1 (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/listen_with_loopback_host (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/listen_with_tailnet_host (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/listen_port_zero (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/listen_port_too_large (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/hostname_localhost_rejected (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/hostname_domain_rejected (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/lan_192_168_rejected (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/lan_10_rejected (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/lan_172_16_rejected (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/cgnat_tailnet_rejected (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/fakeip_rejected (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/unspecified_v4_rejected (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/unspecified_v6_rejected (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/duplicate_listen_port (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/max_connections_out_of_range (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/idle_timeout_out_of_range (0.00s)
    --- PASS: TestTailscaleInbound_ValidationMatrix/invalid/too_many_rules (0.00s)
--- PASS: TestTailscaleInbound_ValidationMatrix (0.01s)
=== RUN   TestTailscaleInbound_LazyStartPreservedWhenEmpty
--- PASS: TestTailscaleInbound_LazyStartPreservedWhenEmpty (0.16s)
=== RUN   TestTailscaleInbound_ForwardingConcurrencyCapAndZeroLeak
--- PASS: TestTailscaleInbound_ForwardingConcurrencyCapAndZeroLeak (0.20s)
=== RUN   TestTailscaleInbound_DecoupledFromObserverDisabled
--- PASS: TestTailscaleInbound_DecoupledFromObserverDisabled (0.06s)
=== RUN   TestTailscaleObserver_DecodeAndValidationRedaction
--- PASS: TestTailscaleObserver_DecodeAndValidationRedaction (0.00s)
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
ok  	github.com/metacubex/mihomo/adapter/outbound	1.514s
```

- 干净克隆 `mihomo @ 0455d0d2` 上 `0001` → `0002` 依次 `git apply --check` / `git apply` 均退出 `0`（`MIHOMO_STACKED_APPLY_OK`）。
- `go vet -tags with_gvisor ./adapter ./adapter/outbound`、`go build -tags "with_gvisor,no_tailscale" ./adapter ./adapter/outbound` 退出 `0`；`rg -n "InsecureSkipVerify"` 零匹配。

### 3.5 独立复现与安全护栏静态核查（2026-12-11）

3.4 为补丁作者一侧的记录。本节由独立环境对同一 `0002` 补丁重新应用，并逐条核对其实现是否与 [`ADR-0002`](../../../docs/adr/0002-tailscale-inbound-forwarding.md) 第 3 节的安全护栏一致。

**独立复现**（在已应用 `0001` 的 `mihomo @ 0455d0d2` 工作树上叠加，Debian 12 / `go1.27.5`）：

- `git apply --check` 与 `git apply` 均退出 `0`，`0002` 补丁共触及 `2 modified + 2 new`（修改 `adapter/outbound/tailscale.go`、`adapter/tailscale_observer_test.go`；新增 `adapter/outbound/tailscale_inbound.go`、`adapter/outbound/tailscale_inbound_test.go`；叠加在已应用 `0001` 的工作树上）。
- `go test -tags with_gvisor -race -run TestTailscaleInbound ./adapter ./adapter/outbound`：`ok 1.148s` / `ok 1.417s`，5 个测试全部 `PASS`。
- 与既有 `TestTailscale*` 合并运行：`ok 1.170s` / `ok 1.479s`，`0001` 的 observer 行为无回归。
- `go vet -tags with_gvisor` 与 `gofmt -l adapter/` 均无输出。

**安全护栏静态核查**：

| `ADR-0002` §3 护栏 | 核查方式 | 结果 |
|---|---|---|
| 严禁调用 `ListenFunnel` | 全补丁检索 | `0` 次出现 |
| `funnel: true` 必须拒绝 | `validateSingleTailscaleInbound` | 返回 `Tailscale Funnel public exposure is forbidden` |
| `allow-lan: true` 必须拒绝 | 同上 | 返回 `non-loopback LAN forwarding is forbidden` |
| 目标仅限字面回环 | `targetAddr.Unmap()` + `!IsLoopback()` | 域名 / LAN / CGNAT / FakeIP / 未指定地址全部拒止，20 个拒绝矩阵用例覆盖（其中 9 个专项覆盖非环回与域名拒止；另有 2 个合法用例，合计 22 项） |
| 独立直连回环拨号，严禁经代理或 TUN | 拨号实现 | `&net.Dialer{Timeout: tailscaleInboundDialTimeout}` 直接拨回环，无 proxy dialer 参与 |
| 有界并发与超时 | 连接准入 | `make(chan struct{}, spec.maxConnections)` 信号量；`rejectedConns` 计数拒绝 |
| 上限常量与 ADR 一致 | 常量定义 | `64 / 512 / 300s / 3600s`，与 ADR 第 3.1 条逐一对应 |
| 复用同一 `tsnet.Server`，禁止第二个节点 | 启动路径 | `outbound.inbounds.startAsync(ctx, ensureStarted, outbound.server)`，`provider.Listen` 即 `server.Listen`；生产代码中无 `tsnet.Server{...}` 新建 |
| 空 `inbounds` 保持 `T32` 惰性 | `TestTailscaleInbound_LazyStartPreservedWhenEmpty` | `PASS` |
| 与 `observer.enabled` 解耦 | `TestTailscaleInbound_DecoupledFromObserverDisabled` | `PASS` |

**结论**：独立复核与 3.4 一致，`0002` 的实现与 `ADR-0002` 护栏逐条对齐，未发现越界实现（截至 3.5 的离线复核尚未执行真实 Tailnet 反向入站；非 Android 侧真实 Tailnet 反向入站已于下文 3.6 补测，Android 真机侧仍待执行）。

### 3.6 `AT35` 非 Android 侧实测：真实 Tailnet 反向入站（2026-12-11）

`AT35` 要求在 Mihomo 和 Android 真机上分别验证，设备条件见 [ADR-0042](../../../docs/adr/0042-android-device-eligibility.md)。Android 侧需要真机，但 **Mihomo 侧不需要**：本机已在真实 Tailnet 内，可直接用同一 Tailnet 的另一个节点发起反向连接。本节补的正是这一半。

**被测配置**（刻意**不配置** `observer`，以同时验证 `T44` 的 `inbounds` / `observer` 解耦）：

```yaml
proxies:
  - name: ts-at35
    type: tailscale
    hostname: mihomo-at35
    auth-key: tskey-auth-<redacted>
    state-dir: <SAFE_PATHS 内路径>
    ephemeral: true
    inbounds:
      - name: loopback-http
        network: tcp
        listen: ":18080"
        target: "127.0.0.1:18080"
```

被测端另起一个仅绑定回环的 HTTP 服务（`127.0.0.1:18080`，响应体 `AT35-LOOPBACK-OK`），随后从**同 Tailnet 的另一个节点**发起请求。

**实测结果**（两次独立运行）：

```text
RESULT loopback=OK addr=127.0.0.1:18080
RESULT parse=OK (observer omitted)
run #1  node=100.64.0.2  GET /  -> HTTP 200  7.741 ms  body=AT35-LOOPBACK-OK
run #2  node=100.64.0.3  GET /  -> HTTP 200  6.899 ms  body=AT35-LOOPBACK-OK
```

**同时验证的三项护栏**：

| `ADR-0002` 要求 | 实测 |
|---|---|
| 监听仅存在于 `tsnet` 用户态，不绑定宿主网卡 | 运行期间宿主 `ss -lntp` 仅出现 `127.0.0.1:18080`（回环服务自身），**无 `0.0.0.0:18080`** |
| 复用同一 `tsnet.Server`，不新增逻辑节点 | 单次运行只注册一个节点；两次运行的节点名相同但地址不同，属两次独立运行各自的 ephemeral 注册 |
| `inbounds` 与 `observer` 解耦（`T44`） | 未配置任何 `observer` 段，入站转发仍正常接受并转发 |

**由此确认**：`AT35` 的非 Android 部分已通过真实 Tailnet 验证——`proxies[].inbounds` 能在真实控制平面下监听本节点 Tailnet TCP 端口、将流量转发到字面回环目标，且宿主侧不产生任何广域监听。

**本节未覆盖**：Android 真机侧（`AT09`/`AT10`/`AT33`/`AT35` 的 FlClash 实机行为）、`inbounds` 目标为非回环地址时的运行期拒绝（该路径已由 3.4 的 20 例拒绝矩阵在构造阶段覆盖）。

---

## 4. 准入结论与遗留风险

- **结论**：`IN_PROGRESS`（解析、生命周期、并发竞态、裁剪编译、**真实控制平面入网**、`T81` 入站转发补丁单元测试与叠加兼容性、以及**真实 Tailnet 反向入站（`AT35` 非 Android 侧）**均已验证；剩余风险为 `Observer Server` 上报端到端联调、重载泄漏真网验证与 Android 真机侧验收，暂不得标为 `PASS`）
- **已验证项**：
  1. `adapter.ParseProxy` YAML 透传、互斥凭据与 FakeIP/非 Tailnet 地址拒止、配置及 Underlay `ErrSummary` 秘钥正则脱敏、`NewTailscale` 惰性不唤醒、异步非阻塞 `startServer`/`bootstrapAndRun` 启动、10 轮热重载 `runtime.NumGoroutine()` 归回基线（0 泄漏）、同 `StateDir`/节点去重与主所有者 `Close()` 故障切换接管（`promoteToPrimary`）及只读 Underlay 证据包装。
  2. **真实 Tailnet 控制平面入网**：`DialContext` 经 `ensureStarted` 触发真实 `tsnet.Server.Start()`，2.102 s 完成握手并对三个真实对端建立 TCP 连接，`Close()` 正常返回（见 3.3）。
  3. **`proxies[].observer` 确被解析**：以冲突凭据与 FakeIP `server_tailnet_ip` 做负向对照，均返回带 `observer:` 前缀的校验错误，证明字段未被 `ParseProxy` 静默丢弃（见 3.3）。
  4. **`proxies[].inbounds`（`T81` / `0002`）离线全量契约**：`ParseProxy` YAML 解析、20 项拒绝矩阵（`Funnel`/`allow-lan`/域名/LAN/CGNAT/FakeIP/未指定地址/重复端口/越界参数）、空 `inbounds` 保持 `T32` 惰性、并发上限拦截、空闲超时断开、3 轮重载零 Goroutine 泄漏及 `observer.enabled: false` 完全解耦均在 `-race` 下通过。
  5. **`AT35` 非 Android 侧真实反向入站**：在真实 Tailnet 中，同网另一节点经本节点 `tsnet` 监听端口反向访问，两次运行分别取得 HTTP `200`（7.741 ms / 6.899 ms），正文为被测回环服务的固定响应；运行期宿主 `ss -lntp` 仅见回环服务自身的 `127.0.0.1:18080`，**不存在 `0.0.0.0:18080`**，证明监听仅存在于 `tsnet` 用户态（见 3.6）。
- **未验证项与剩余风险**：
  1. **完整 `Observer Server` 上报端到端联调未执行**：`tailscaleObserverRuntime` 当前仅覆盖本地采集订阅与快照循环，具体 HTTP/HTTPS/TLS/gRPC 上报通道需在接入 `pkg/sdk` 后与 `Observer Server` 联合实测。
  2. **`AT35` 仅剩 Android 真机侧**：真实 Tailnet 的反向入站已由 3.6 验证（Mihomo 侧）；仍需在 Android 真机上验证 FlClash 实机行为，包括订阅导入后入站可用、`VpnService.protect` 防回环、Doze 保活与换订阅后的凭据隔离（`AT09`/`AT10`/`AT33`/`AT35`）。
  3. **重载零泄漏仅在单元测试层面验证**：3.1 与 3.4 的热重载基于局部测试桩，真实 `tsnet` 实例多轮重载资源收敛需在 Phase 1 复测。
  4. **多出站同 `StateDir` 去重未在真实控制平面下复现**：`promoteToPrimary` 接管路径仍需在真实 `tsnet` 实例上验证，当前证据来自单测。
  5. **`HomeDir` / `SAFE_PATHS` 部署约束需写入文档**：`state-dir` 必须位于 Mihomo `C.Path.HomeDir()`（或其相对路径）之下，或显式列入 `SAFE_PATHS`，否则 `IsSafePath` 直接拒绝（见 3.3）。
- **后续处理 / 关联 ADR**：[`docs/adr/0001-pin-upstream-commits.md`](../../../docs/adr/0001-pin-upstream-commits.md)、[`docs/adr/0002-tailscale-inbound-forwarding.md`](../../../docs/adr/0002-tailscale-inbound-forwarding.md)、[`docs/PROTOCOL.md`](../../../docs/PROTOCOL.md)、[`docs/ARCHITECTURE.md`](../../../docs/ARCHITECTURE.md)
