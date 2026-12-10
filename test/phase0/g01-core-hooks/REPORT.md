# Phase 0 技术准入验证报告（G01：核心路径归因与逐对端流量计数）

- **Gate ID**：`G01`
- **日期**：2026-12-10
- **状态**：`IN_PROGRESS`（源码调研已完成，待编写最小补丁、编译及可控网络实测）
- **关联 PRD ID**：`T23`, `T24`, `T26`, `T45`, `AT02`, `AT03`

---

## 1. 固定上游与环境

| 仓库 / 组件 | 来源 | 固定版本 / Commit |
|---|---|---|
| `tailscale` | `https://github.com/tailscale/tailscale.git` | `v1.106.4` (`495fc46e0376ace00c2c941cafd9d43a7be01e73`) |
| `metacubex-tailscale` | `https://github.com/metacubex/tailscale.git` | `v0.0.0-20260821153257-ff0ecd818181` (`ff0ecd81818198276db45f60d6912b4ef518fac4`) |
| 调研方式 | 本地浅克隆源码静态核查（尚未运行补丁编译与网络测试） | Windows amd64 / Go 1.26.1 |

---

## 2. 源码核查发现（精确位置与锁纪律）

1. **双分支高度一致**：官方 `v1.106.4` 与 `metacubex ff0ecd81` 的 `wgengine/magicsock/` 文件结构与计数器逻辑几乎一致，均已内置全局分路径计数与 `connCounter syncs.AtomicValue[netlogfunc.ConnectionCounter]`。
2. **逐对端 × 逐路径收发字节钩子点**（均在释放 `de.mu` 锁之后或无锁接收热路径上）：
   - **出站 Direct IPv4/IPv6 与 Peer Relay IPv4/IPv6**：`wgengine/magicsock/endpoint.go` `(*endpoint).send(...)`（官方 `L1150–L1188`、`metacubex L1088–L1126`），通过 `udpAddr.vni.IsSet()` 区分 Peer Relay 与 Direct，通过 `udpAddr.ap.Addr().Is4()` / `Is6()` 区分地址族，直接关联 `de.publicKey` / `de.nodeAddr`。
   - **出站 DERP**：`wgengine/magicsock/endpoint.go` `(*endpoint).send(...)`（官方 `L1189–L1209`、`metacubex L1127–L1147`），直接关联 `de.publicKey` 与 `derpAddr`（`regionID`）。
   - **入站 Direct IPv4/IPv6 与 Peer Relay IPv4/IPv6**：`wgengine/magicsock/magicsock.go` `(*Conn).receiveIP(...)`（官方 `L2010–L2017`）。注意官方此处 `c.connCounter` 受 `buildfeatures.HasNetLog` 裁剪开关保护；Observer 最小钩子不得依赖 `HasNetLog`，应在 `endpoint` 增加无锁 `atomic.Uint64` 分路径原子计数器或注册专用轻量无锁回调。
   - **入站 DERP**：`wgengine/magicsock/derp.go` `(*Conn).recv(...)`（官方 `L776–L783`、`metacubex L769–L776`），可直接关联 `ep`、`srcAddr`（regionID）与字节数 `n`。
3. **选路变更事件钩子点**：
   - `wgengine/magicsock/endpoint.go` `setBestAddrLocked`（`L139–L158`）与 `clearBestAddrLocked`：在锁内仅做状态快照，通过非阻塞有界缓冲（丢弃计数自增）投递到后台 Goroutine，绝不在 `de.mu` 锁内执行 I/O。

---

## 3. 下一步待实测事项

- [ ] 在 `upstream/tailscale` 与 `upstream/metacubex-tailscale` 制作最小 `.patch`（只读计数 + 有界事件回调）；
- [ ] 构建双节点 + DERP + Peer Relay 受控测试，验证统计字节与实际加密抓包误差及开启/关闭 SDK 吞吐对比（`G08`）。
