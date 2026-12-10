# Phase 0 技术准入验证报告（G01：核心路径归因与逐对端流量计数）

- **Gate ID**：`G01`
- **日期**：2026-12-10
- **执行人**：Phase 0 Track 1（Core Hooks / Mihomo Lifecycle / FlClash Diff）
- **状态**：`IN_PROGRESS`（双上游 `wgengine/magicsock` 最小补丁、零分配无锁原子计数、`HasNetLog` 无关入站采集、有界事件订阅及 `-race` / `-tags ts_omit_netlog` 单测与微基准已通过；待补真实跨节点 WAN / NAT / Peer Relay / DERP 实网测试与抓包比对）
- **关联 PRD ID**：`D04`, `T23`, `T24`, `T26`, `T45`, `AT02`, `AT03`, `G01`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `tailscale` | `https://github.com/tailscale/tailscale.git` | `v1.106.4` (`495fc46e0376ace00c2c941cafd9d43a7be01e73`) | `go.mod` 声明 `go 1.27.4`；通过 `GOTOOLCHAIN=auto` 验证；补丁 [`0001-magicsock-observer-hooks.patch`](../../../upstream/tailscale/0001-magicsock-observer-hooks.patch)（`5 files changed, 1002 insertions(+), 4 deletions(-)`） |
| `metacubex-tailscale` | `https://github.com/metacubex/tailscale.git` | `ff0ecd81818198276db45f60d6912b4ef518fac4` | `go.mod` 声明 `go 1.20`；补丁 [`0001-magicsock-observer-hooks.patch`](../../../upstream/metacubex-tailscale/0001-magicsock-observer-hooks.patch)（`5 files changed, 991 insertions(+), 4 deletions(-)`） |
| 测试硬件 / OS / 工具链 | Linux `linux/amd64`，Intel Xeon @ 2.30GHz（2 vCPU） | `go version go1.24.3 linux/amd64` + `GOTOOLCHAIN=auto`（`go 1.27.4`） | 本地浅克隆独立编译测试；无真实 WAN / 公网 DERP / NAT 真机链路 |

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

---

## 4. 准入结论与遗留风险

- **结论**：`IN_PROGRESS`（可作为 Phase 0 补丁原型进入后续实网联调；暂不得标为 `PASS`）
- **已验证项**：双上游代码级挂钩位置、`0 allocs/op` 原子统计、`HasNetLog` 无关入站归因、非阻塞有界事件队列、`go test -race` 并发安全与独立克隆补丁应用性。
- **未验证项与剩余风险**：
  1. **真实跨节点 WAN / NAT / Peer Relay / DERP 实测未执行**：当前测试基于本地模拟 `PacketConn`、`derpWriteCh` 与构造分组，尚未在真实双节点 + 自建 DERP + 对称 NAT Peer Relay 环境下做 `tcpdump` / `pcap` 字节误差比对（`AT02`）。
  2. **高吞吐端到端开销对照未执行**：待在 `G08` 补充开启/关闭 Observer SDK 下的实际 WireGuard 吞吐、P99 延迟与 CPU 占用对照测试。
- **后续处理 / 关联 ADR**：[`docs/adr/0001-pin-upstream-commits.md`](../../../docs/adr/0001-pin-upstream-commits.md)、[`docs/TESTING.md`](../../../docs/TESTING.md)、[`docs/UPSTREAM.md`](../../../docs/UPSTREAM.md)
