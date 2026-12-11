# Phase 0 技术准入验证报告（G01：核心路径归因与逐对端流量计数）

- **Gate ID**：`G01`
- **日期**：2026-12-10
- **执行人**：Phase 0 Track 1（Core Hooks / Mihomo Lifecycle / FlClash Diff）
- **状态**：`IN_PROGRESS`（双上游 `wgengine/magicsock` 最小补丁、零分配无锁原子计数、`HasNetLog` 无关入站采集、有界事件订阅及 `-race` / `-tags ts_omit_netlog` 单测与微基准已通过；**真实 Tailnet 跨节点联调已补齐并取得 Direct / DERP 混合路径的逐对端字节计数（见 3.4）**；仍待补 `tcpdump` 字节误差比对、Peer Relay 实测与 WAN / NAT 拓扑验证）
- **关联 PRD ID**：`D04`, `D09`, `T23`, `T24`, `T26`, `T45`, `AT02`, `AT03`, `G01`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `tailscale` | `https://github.com/tailscale/tailscale.git` | `v1.106.4` (`495fc46e0376ace00c2c941cafd9d43a7be01e73`) | `go.mod` 声明 `go 1.27.4`；通过 `GOTOOLCHAIN=auto` 验证；补丁 [`0001-magicsock-observer-hooks.patch`](../../../upstream/tailscale/0001-magicsock-observer-hooks.patch)（`5 files changed, 1002 insertions(+), 4 deletions(-)`） |
| `metacubex-tailscale` | `https://github.com/metacubex/tailscale.git` | `ff0ecd81818198276db45f60d6912b4ef518fac4` | `go.mod` 声明 `go 1.20`；补丁 [`0001-magicsock-observer-hooks.patch`](../../../upstream/metacubex-tailscale/0001-magicsock-observer-hooks.patch)（`5 files changed, 991 insertions(+), 4 deletions(-)`） |
| 测试硬件 / OS / 工具链 | Linux `linux/amd64`，Intel Xeon @ 2.30GHz（2 vCPU）；真实联调为 Debian 12 / AMD EPYC 7K83 | 单测 `go1.24.3` + `GOTOOLCHAIN=auto`（`go 1.27.4`）；真实联调 `go1.27.5` | 单测阶段为本地浅克隆独立编译；真实联调阶段已接入真实 Tailnet 多节点拓扑（见 3.4），Peer Relay 与对称 NAT 拓扑仍缺 |

### 1.1 补丁文件与钩子位置（非阻塞、零决策修改）

两套上游均仅在 `wgengine/magicsock/` 下新增 2 个文件并在 3 个文件插入最小调用点：

1. `wgengine/magicsock/observer.go`（新增）：
   - `ObserverPathKind`：`ObserverPathUnknown`、`ObserverPathDirectIPv4`、`ObserverPathDirectIPv6`、`ObserverPathPeerRelayIPv4`、`ObserverPathPeerRelayIPv6`、`ObserverPathDERP`。
   - `observerCounters`（直接嵌入 `endpoint`）：20 个分路径 Tx/Rx 包数与字节 `atomic.Uint64` 计数器 + `lastDERPRegion` / `activePathKind`（`atomic.Uint32`），零堆分配、无互斥锁。
   - `ObserverPathSubscription` / `(*Conn).SubscribeObserverPathEvents(bufSize)`：通过 `Conn.observerSub atomic.Pointer[ObserverPathSubscription]` 挂载有界 channel；发送端在 `ObserverPathSubscription.emit` 内使用 `select { case s.ch <- ev: default: s.dropped.Add(1) }` 非阻塞投递，队列满时仅累加 `Dropped()`；`Close()` 使用 `CompareAndSwap(s, nil)` + `sync.RWMutex` 保护关闭，避免与并发发射竞态。
   - `(*Conn).SnapshotObserverPeerTraffic()`：仅短时获取 `c.mu.Lock()` 遍历 `c.peerMap`，读取各 `endpoint` 原子计数器复制到切片后立即释放 `c.mu`，不持有任何 `de.mu`。
2. `wgengine/magicsock/endpoint.go`：
   - `endpoint` 结构体嵌入 `observerCounters`。
   - `setBestAddrLocked`（官方 `clearBestAddrLocked` 与 `metacubex` 版本均直接委托 `setBestAddrLocked(addrQuality{})`，无需重复打点）：仅当 `v.epAddr != de.bestAddr.epAddr` 时在锁内复制值语义字段并通过 `de.observerEmitPathChangeLocked(de.bestAddr.epAddr, v.epAddr)` 进行无阻塞发送，零 I/O、零等待。
   - `(*endpoint).send`：UDP 批量发送后仅在 `err == nil` 时调用 `de.recordTxUDP(udpAddr, uint64(len(buffs)), uint64(txBytes))`，按 `udpAddr.vni.IsSet()` 与 `Is4()`/`Is6()` 归因 Direct / Peer Relay；DERP 循环中仅在 `sendAddr` 返回 `ok == true` 时调用 `de.recordTxDERP(derpAddr.Port(), uint64(len(buff)))`。
3. `wgengine/magicsock/magicsock.go`：
   - `Conn` 新增 `observerSub atomic.Pointer[ObserverPathSubscription]`。
   - `(*Conn).receiveIP` 在 `ep.noteRecvActivity(src, now)` 之后且**位于 `if buildfeatures.HasNetLog` 分支之外**调用 `ep.recordRxUDP(src, uint64(geneveInclusivePacketLen))`，确保在 `-tags ts_omit_netlog` 裁剪场景下入站统计依然完整。
   - `(*Conn).Close()` 调用 `c.closeObserverSubscription()`。
4. `wgengine/magicsock/derp.go`：
   - `(*Conn).processDERPReadResult` 在 `ep.noteRecvActivity(srcAddr, mono.Now())` 之后调用 `ep.recordRxDERP(srcAddr.ap.Port(), uint64(n))`。
5. `wgengine/magicsock/observer_test.go`（新增）：覆盖四项并发/功能测试与四项热路径微基准。

### 1.2 WireGuard Payload vs Geneve 封装长度口径说明

- **出站 Direct / Peer Relay（`endpoint.go` `(*endpoint).send`）**：`txBytes` 对 `buffs` 跳过 `offset == packet.GeneveFixedHeaderLength`（8 字节）累加 `len(b[offset:])`，因此 Direct 与 Peer Relay 出站均统计 **WireGuard 净荷字节数**（与上游 `de.c.metrics.outboundBytesDirect*`、`outboundBytesPeerRelay*` 及 `connCounter` 一致）。
- **入站 Direct / Peer Relay（`magicsock.go` `(*Conn).receiveIP`）**：`geneveInclusivePacketLen := len(b)` 在剥离 Geneve 8 字节头之前取长度：
  - Direct 入站（`!src.vni.IsSet()`）：记录 **WireGuard 净荷字节数**。
  - Peer Relay 入站（`src.vni.IsSet()`）：记录 **WireGuard 净荷 + 8 字节 Geneve 头长度**，与上游 `connCounter` 及 `ReceiveIPv4` / `ReceiveIPv6` 的 `peerRelayBytesMetric` 口径一致。`SnapshotObserverPeerTraffic` 同时导出包数 `RxPacketsPeerRelayIPv4` / `RxPacketsPeerRelayIPv6`，上层若需换算纯 WireGuard 净荷字节，可精确扣除 `RxPacketsPeerRelay* × 8`（`packet.GeneveFixedHeaderLength`）。
  - **首包解密前（`lazyEndpoint`）边界说明**：当远端源地址 `src` 首次到达且尚未在 `cache` 或 `c.peerMap.endpointForEpAddr(src)` 中命中对应 peer 时，`receiveIP` 会在 WireGuard 解密完成前返回 `&lazyEndpoint{c: c, src: src}` 并直接上送 `wireguard-go`，此时尚无法安全归因到具体 peer，因此与上游 `c.connCounter` 同样跳过该解密前首包的预计数，后续映射建立或缓存命中的分组均精确归因，且 `netlog` 关闭构建（`-tags ts_omit_netlog`）下依然有效。
- **DERP 收发与纯 DERP Peer `ActivePath` 归因**：出站按单包 `len(buff)` 在 `ok == true` 时累加；入站按 `uint64(n)` 累加并记录 `uint16(srcAddr.ap.Port())` 区域 ID。针对从未触发 `setBestAddrLocked`（无 Direct/Peer Relay 候选切换）的纯 DERP 节点，`recordTxDERP` / `recordRxDERP` 通过 `oc.activePathKind.CompareAndSwap(uint32(ObserverPathUnknown), uint32(ObserverPathDERP))` 将初始 `ObserverPathUnknown` 无锁提升为 `ObserverPathDERP`（若后续升迁到 Direct/Peer Relay，仍以 `setBestAddrLocked` / `clearBestAddrLocked` 为准），避免出现虚报 `Unknown` 路径。

---

## 2. 验证步骤与复现命令

```bash
# 1. 在浅克隆的官方 tailscale v1.106.4 (495fc46e) 中校验竞态、裁剪 NetLog 与微基准
git -C /tmp/phase0-upstream/tailscale apply --check /path/to/repo/upstream/tailscale/0001-magicsock-observer-hooks.patch
GOTOOLCHAIN=auto go test -race -v -bench=BenchmarkObserver -benchmem ./wgengine/magicsock -run TestObserver
GOTOOLCHAIN=auto go test -tags ts_omit_netlog -race -v ./wgengine/magicsock -run TestObserver
GOTOOLCHAIN=auto go test -bench=BenchmarkObserver -benchmem -run=^$ ./wgengine/magicsock
GOTOOLCHAIN=auto go test -vet=off -v ./wgengine/magicsock -run "TestObserver|TestConn_receiveIP|TestProbeUDPLifetime"

# 2. 在浅克隆的 metacubex-tailscale (ff0ecd81) 中校验竞态、裁剪 NetLog、全包回归与微基准
git -C /tmp/phase0-upstream/metacubex-tailscale apply --check /path/to/repo/upstream/metacubex-tailscale/0001-magicsock-observer-hooks.patch
go test -race -v -bench=BenchmarkObserver -benchmem ./wgengine/magicsock -run TestObserver
go test -tags ts_omit_netlog -race -v ./wgengine/magicsock -run TestObserver
go test -bench=BenchmarkObserver -benchmem -run=^$ ./wgengine/magicsock
go test -race ./wgengine/magicsock
go test -vet=off -v ./wgengine/magicsock -run "TestObserver|TestConn_receiveIP|TestProbeUDPLifetime"
```

---

## 3. 实测数据与原始证据

### 3.1 功能与并发安全单测结果（默认构建 + `ts_omit_netlog` + `-race`）

以下测试均在两套上游源码上全部 `PASS`：

- `TestObserverPerPeerTrafficAttribution`：校验单节点并发存在多个 peer 时，Direct IPv4/IPv6、Peer Relay IPv4/IPv6 与 DERP（含 `regionID`）收发包数与字节数精确归属各自对端；UDP 发送返回错误时计数器保持 `0`。
- `TestObserverInboundIndependentOfHasNetLog`：验证默认构建与 `-tags ts_omit_netlog` 下，`receiveIP` 仍准确累计入站 Direct 与 Peer Relay 字节/包数。
- `TestObserverPathChangeEvents`：校验 `setBestAddrLocked` / `clearBestAddrLocked` 在 `DERP -> DirectIPv4 -> PeerRelayIPv6 (VNI=77) -> DERP` 迁移过程中准确发射前后路径类型、地址、VNI 与时间戳，且相同最佳地址不重复发射事件。
- `TestObserverDERPOnlyPeerActivePath`：校验从未触发 `setBestAddrLocked` 的纯 DERP peer 在 DERP 收/发后 `ActivePath` 从 `ObserverPathUnknown` 自动切换为 `ObserverPathDERP`，且记录 `DERPRegionID` 与字节数（`-race` 与 `-tags ts_omit_netlog` 下双上游 `5/5 PASS`）。
- `TestObserverBoundedQueueNonBlockingUnderConcurrency`：多 Goroutine 并发饱和 `bufSize=16` 有界通道并并发触发 `sub.Close()`，确认零阻塞、`-race` 零竞态、`Dropped() > 0` 且 `drained + dropped >= 预期总事件数`。
- 上游既有回归：`tailscale` 额外运行 `TestConn_receiveIP`（8 个子用例）与 `TestProbeUDPLifetimeConfig_*`（12 个子用例）全数 `PASS`（0.063s）；`metacubex-tailscale` 全包运行 `go test -race ./wgengine/magicsock` 通过（1.268s）。
- 注：两套仓库直接执行未加 `-vet=off` 的 `go vet ./wgengine/magicsock` 时，均仅在未修改的上游既有行报错（`tailscale`：`endpoint_test.go:747:15` `literal copies lock value from pm`；`metacubex-tailscale`：`derp.go:929,932` `loop variable regionID captured by func literal`），本次新增与修改的 5 个文件零 vet 告警。

### 3.2 热路径开销微基准实测（`0 B/op`, `0 allocs/op`）

#### 官方 `tailscale v1.106.4`（非 `-race` 与 `-race`）

| 子基准 | 非 `-race` 耗时 | `-race` 耗时 | 内存分配 |
|---|---|---|---|
| `BenchmarkObserverCounterHotPath/RecordTxDirectIPv4-2` | `17.02 ns/op` | `384.9 ns/op` | `0 B/op`, `0 allocs/op` |
| `BenchmarkObserverCounterHotPath/RecordRxPeerRelayIPv6-2` | `17.63 ns/op` | `415.5 ns/op` | `0 B/op`, `0 allocs/op` |
| `BenchmarkObserverCounterHotPath/EmitPathChange_NoSubscriber-2` | `29.25 ns/op` | `591.6 ns/op` | `0 B/op`, `0 allocs/op` |
| `BenchmarkObserverCounterHotPath/EmitPathChange_FullQueueDrop-2` | `177.9 ns/op` | `1429 ns/op` | `0 B/op`, `0 allocs/op` |

#### `metacubex-tailscale ff0ecd81`（非 `-race` 与 `-race`）

| 子基准 | 非 `-race` 耗时 | `-race` 耗时 | 内存分配 |
|---|---|---|---|
| `BenchmarkObserverCounterHotPath/RecordTxDirectIPv4-2` | `27.41 ns/op` | `387.9 ns/op` | `0 B/op`, `0 allocs/op` |
| `BenchmarkObserverCounterHotPath/RecordRxPeerRelayIPv6-2` | `32.07 ns/op` | `421.2 ns/op` | `0 B/op`, `0 allocs/op` |
| `BenchmarkObserverCounterHotPath/EmitPathChange_NoSubscriber-2` | `24.84 ns/op` | `634.4 ns/op` | `0 B/op`, `0 allocs/op` |
| `BenchmarkObserverCounterHotPath/EmitPathChange_FullQueueDrop-2` | `137.0 ns/op` | `1601 ns/op` | `0 B/op`, `0 allocs/op` |

### 3.3 补丁归档与干净应用校验

- [`upstream/tailscale/0001-magicsock-observer-hooks.patch`](../../../upstream/tailscale/0001-magicsock-observer-hooks.patch)：在独立克隆 `495fc46e` 上 `git apply --check` 通过。
- [`upstream/metacubex-tailscale/0001-magicsock-observer-hooks.patch`](../../../upstream/metacubex-tailscale/0001-magicsock-observer-hooks.patch)：在独立克隆 `ff0ecd81` 上 `git apply --check` 通过。

### 3.4 真实 Tailnet 联调（2026-12-11）

本节补齐 3.1 遗留的「真实跨节点」缺口。验证工具见 [`probe/`](probe/README.md)。

**环境**：Debian 12 / `linux/amd64` / `go1.27.5`，探针以 `tsnet` 用户态节点加入真实 Tailnet（单 Tailnet，符合 `D09`），对端分布于不同网络出口。按 [docs/TESTING.md](../../../docs/TESTING.md) 第 5.2 节第 4 条，节点地址一律以 `100.64.0.0/10` 占位，真实地址不写入仓库。

| 组件 | 版本 / 取值 |
|---|---|
| 探针依赖 | `tailscale.com v1.106.4`（`replace` 指向已应用 G01 补丁的本地源码） |
| 接入方式 | `tsnet.Server` + `Reusable` auth key + `Ephemeral` 节点 |
| 观测入口 | `(*tsnet.Server).Sys().MagicSock.Get()` → `(*magicsock.Conn).SnapshotObserverPeerTraffic()`（探针另已接入 `SubscribeObserverPathEvents()` 供后续实网采集迁移事件） |

**复现命令**：

```bash
# 前置：按 probe/README.md 准备已打补丁的上游并 replace
cd test/phase0/g01-core-hooks/probe
go mod edit -replace=tailscale.com=/path/to/tailscale-with-g01-patch
go mod tidy

export TS_AUTHKEY=tskey-auth-<redacted>   # 必须 Reusable
go run . -targets 100.64.0.1:22,100.64.0.2:22,100.64.0.3:22 -verbose
```

**实测输出（取差值，已脱敏）**：

```text
RESULT up=OK elapsed=1.868s backend=Running peers=12
RESULT magicsock=OK
SNAPSHOT phase=before peers=12
DIAL target=100.64.0.1:22 ok=3/3
DIAL target=100.64.0.2:22 ok=3/3
DIAL target=100.64.0.3:22 ok=3/3
SNAPSHOT phase=after peers=12
TRAFFIC addr=100.64.0.1 path=direct_ipv6 tx4=0   rx4=960  tx6=1248 rx6=0 derp_tx=148  derp_rx=92   derp_region=901
TRAFFIC addr=100.64.0.2 path=derp        tx4=0   rx4=1200 tx6=0    rx6=0 derp_tx=1636 derp_rx=92   derp_region=901
TRAFFIC addr=100.64.0.3 path=derp        tx4=0   rx4=0    tx6=0    rx6=0 derp_tx=1396 derp_rx=1292 derp_region=901
```

> 为可读性，上表省略了全部为 0 的 `prtx4` / `prrx4` / `prtx6` / `prrx6`（Peer Relay）字段；探针原始输出包含它们。

未产生任何流量的 peer 全部保持 `path=unknown` 且计数为 0，未出现虚报。

**结论性观察**：

1. **同一 peer 上 Direct 与 DERP 计数并存**：G01 补丁仅在 WireGuard 数据/握手路径打点（disco 探测包在 `handleDiscoMessage` 提前返回，不计入 `derp_tx`/`derp_rx`）。`100.64.0.1` 直连 1248 字节的同时 DERP 记到 `derp_tx=148` 与 `derp_rx=92`，恰好对应经 DERP 完成初始 WireGuard Noise IK 握手（Initiation 148 B / Response 92 B）后切换至直连 UDP 数据面——既印证了补丁的字节归因精度，也证明能同时刻画两条路径而非只保留「最佳路径」。
2. **`ActivePath` 是实时状态而非静态配置**：同一调用序列在两次运行中分别得到 `direct_ipv4` 与 `direct_ipv6`，与 `T23` 要求的「实际选路」语义一致。
3. **收发方向独立且可不对称**：`100.64.0.1` 的 `tx6` 有值而 `rx6` 为 0，入站记在 `rx4`。若按单计数器合并收发，该非对称路径会被抹平，印证 `T24` 与 [PRD.md](../../../PRD.md) 第 6.2 节「链路状态和数据质量」方向独立规则（及 `AT05`）的必要性（注：`T78` 关注的多采集器新鲜度仲裁与同源去重需在多端联调中验证）。
4. **归因维度完整**：每 peer 分别给出 Direct IPv4/IPv6、Peer Relay IPv4/IPv6、DERP 的收发包/字节，满足 `T24` 的逐对端逐路径要求。

**联调中发现的工程约束（须写入 `pkg/sdk`）**：

1. **必须显式设置 `tsnet.Server.SystemDial`**。未设置时 tsnet 构造 `netns` dialer 并绑定具体网卡，绕过 TUN 策略路由；在 FakeIP 环境（DNS 返回 `198.18.0.0/15`）下表现为长时间停留在 `NeedsLogin` 直至超时，且不输出任何控制平面错误，仅凭日志难以定位。显式注入 `net.Dialer.DialContext` 后 2 秒内入网成功。该现象与 `G03` 的 FakeIP / DNS Rebinding 约束、以及 `server_tailnet_ip` 专用拨号器的设计动机同源。
2. **`(*tsnet.Server).Sys()` 属于非稳定内部 API**。`tailscale v1.106.4`（及同源 `metacubex-tailscale`）已直接导出 `(*tsnet.Server).Sys()`，探针可直接调用 `s.Sys().MagicSock.Get()` 而无需 `unsafe`/反射；但上游在 `Sys()` 注释中明确标注 `This is not a stable API, nor are the APIs of the returned subsystems`。`pkg/sdk` 必须定义正式的 `MagicSock` / Conn 注入接口，避免直接耦合上游内部子系统布局。
3. **一次性 auth key 会静默失败**。`Reusable` 未勾选时，首次成功注册后再次运行报 `invalid key: API key <nodeid> not valid`；自动化复现须使用 `Reusable` key，或仅面向**独立测试自动化**通过专属 OAuth Client 的 `auth_keys` scope 动态签发（严禁赋予 `DERP Manager` 策略写 OAuth Client 该权限，遵守 [PRD.md](../../../PRD.md) 第 9.5 节最小权限隔离红线）。

**原始证据**：本地运行日志留存于验证机，未入库（含真实节点地址）。

### 3.5 `tcpdump` 字节误差对照（`AT02`）

3.4 的数字全部来自补丁自身计数器，属于自证。本节用独立抓包做外部参照，回应 `AT02` 要求的「实测对照」。

**方法**：探针节点与本机 `tailscaled` 同机，直连路径落在 loopback 上，可用 `tcpdump` 完整捕获而不受外部链路干扰。

```bash
tcpdump -i lo -n -U -w /tmp/g01.pcap 'udp and (dst port 41641 or src port 41641)' &
TS_AUTHKEY=tskey-auth-<redacted> go run . -targets 100.64.0.1:22 -attempts 10 -verbose
# 按 WireGuard 消息类型字节(1-4)分离数据面与 disco
tcpdump -r /tmp/g01.pcap -n -q "udp and src port <probe-port> and udp[8] < 5"
```

**对照结果**（补丁 `tx4` / `rx4` 与抓包逐字节比对）：

| 方向 | 包数 | 长度分布 | 抓包合计 | 补丁计数 | 误差 |
|---|---:|---|---:|---:|---:|
| Tx | 44 | `3×80 + 41×96` | 4176 B | 4176 B | **0** |
| Rx | 34 | `10×128 + 1×92 + 23×96` | 3580 B | 3580 B | **0** |
| disco（应排除） | 16 | `8×110 + 8×124` | 1872 B | 未计入 | 符合预期 |

**口径自洽性**：WireGuard Type 4 Transport Data 的固定封装开销为 32 字节（16 字节 WireGuard 帧头 + 16 字节 Poly1305 tag），故 `80 = 16 + 48`（40 字节无选项 IPv4+TCP 头部按 16 字节对齐填充）`+ 16`；`96 = 16 + 64`（含 TCP Options/Timestamps 的 52–60 字节 IPv4+TCP 头部按 16 字节对齐填充）`+ 16`；`92` 是 WireGuard Noise IK 握手的 Response 全包长；`128 = 16 + 96 + 16` 对应携带应用净荷的数据包。抓包长度与补丁统计所用 `len(b[offset:])` 口径完全一致。

**由此确认**：

1. 补丁的 Direct 路径字节统计与独立抓包**逐字节相等**，不是近似值。
2. disco 探测包被正确排除——`processDERPReadResult` 与 `receiveIP` 都会在 `handleDiscoMessage` 后提前返回，16 个 disco 包的 1872 字节未污染计数。
3. WireGuard 握手包被如实计入（Rx 中那 1 个 `92` 字节），说明计数覆盖的是完整的数据面发送路径，而非仅应用净荷。

**本次未覆盖**：仅覆盖 loopback 上的 Direct IPv4 路径；DERP 路径（同轮 `derp_tx=148`）走公网 TCP 443，未纳入本次抓包；IPv6 与 Peer Relay 路径同样未覆盖。

---

## 4. 准入结论与遗留风险

- **结论**：`IN_PROGRESS`（真实环境的路径归因、逐对端计数与 `tcpdump` 独立字节对照均已成立；剩余风险集中在 Peer Relay 拓扑覆盖与 WAN 劣化场景，暂不得标为 `PASS`）
- **已验证项**：
  1. 双上游代码级挂钩位置、`0 allocs/op` 原子统计、`HasNetLog` 无关入站归因、非阻塞有界事件队列、`go test -race` 并发安全与独立克隆补丁应用性。
  2. **真实 Tailnet 跨节点归因**：以 `tsnet` 节点接入真实 Tailnet，对真实对端产生流量，成功读取逐对端、逐路径（Direct IPv4/IPv6、Peer Relay IPv4/IPv6、DERP）的字节与包计数。
  3. **混合路径与方向不对称可被如实刻画**：同一 peer 上 Direct 与 DERP 计数并存；`ActivePath` 随实时选路变化；收发方向独立且允许不对称，分别对应 `T23`、`T24` 与 `PRD §6.2`「链路状态和数据质量」方向独立规则（`T78` 多采集器仲裁留待多端联调验证）。
  4. **无流量 peer 不虚报**：12 个 peer 中未产生流量的保持 `unknown` 且全零。
  5. **`AT02` Direct IPv4 字节误差对照已通过**：`tcpdump` 独立抓包与补丁计数在 Direct IPv4 路径上逐字节相等（Tx `4176 B` / Rx `3580 B`，误差均为 0），且 disco 探测包 1872 B 被正确排除、WireGuard 握手包被如实计入（见 3.5）。
- **未验证项与剩余风险**：
  1. **Peer Relay 路径未实测**：需要对称 NAT 拓扑与具备中继条件的候选节点，当前真实联调与抓包只覆盖了 Direct 与 DERP。
  2. **公网 WAN 劣化场景未覆盖**：未构造人为丢包 / 抖动 / 路径回切序列，`ActivePath` 在频繁翻转下的事件流连续性尚未验证；本轮仅观测到一次 `derp → direct_ipv4` 迁移事件。
  3. **DERP / IPv6 路径未纳入抓包对照**：3.5 只覆盖 loopback Direct IPv4；DERP 走公网 TCP 443，IPv6 与 Peer Relay 均未做独立字节比对。
  4. **高吞吐端到端开销对照未执行**：待在 `G08` 补充开启/关闭 Observer SDK 下的实际 WireGuard 吞吐、P99 延迟与 CPU 占用对照测试。
- **后续处理 / 关联 ADR**：[`docs/adr/0001-pin-upstream-commits.md`](../../../docs/adr/0001-pin-upstream-commits.md)、[`docs/TESTING.md`](../../../docs/TESTING.md)、[`docs/UPSTREAM.md`](../../../docs/UPSTREAM.md)、[`probe/README.md`](probe/README.md)
