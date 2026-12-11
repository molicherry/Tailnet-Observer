# G01 真实 Tailnet 探针

用于 `G01` 的真实环境验证：加入真实 Tailnet、驱动真实 peer 流量、读取补丁记录的逐对端逐路径字节数。

## 为什么需要它

`wgengine/magicsock` 的单元测试全部基于构造分组与模拟 `PacketConn`，无法证明补丁在真实 `tsnet` 实例里也能正确归因。本工具补的就是这一段。

## 前置：准备打过补丁的上游

本模块不提交 `replace` 指令，因为绝对路径不可复现。构建前自行指向本地已打补丁的上游源码：

```bash
git clone https://github.com/tailscale/tailscale.git /tmp/tailscale-g01
git -C /tmp/tailscale-g01 fetch --depth 1 origin 495fc46e0376ace00c2c941cafd9d43a7be01e73
git -C /tmp/tailscale-g01 checkout FETCH_HEAD
git -C /tmp/tailscale-g01 apply /path/to/repo/upstream/tailscale/0001-magicsock-observer-hooks.patch

go mod edit -replace=tailscale.com=/tmp/tailscale-g01
go mod tidy
```

## 运行

```bash
export TS_AUTHKEY=tskey-auth-...   # 必须 Reusable
go run . -targets 100.64.0.1:22,100.64.0.2:22 -verbose
```

`-targets` 留空时只做入网与快照，不产生流量。

## 输出

三行一类，便于脚本解析：

```text
RESULT up=OK elapsed=1.868s backend=Running peers=12
RESULT magicsock=OK
SNAPSHOT phase=before peers=11
DIAL target=100.64.0.1:22 ok=3/3
SNAPSHOT phase=after peers=11
TRAFFIC addr=100.64.0.1 path=direct_ipv4 tx4=1248 rx4=0 ... derp_region=901
```

`TRAFFIC` 给出的是前后两次快照的差值，未变化的 peer 也会列出（全 0）。

## 两个必须记住的坑

**必须设置 `SystemDial`。** 不设置时 tsnet 会构造 `netns` dialer 并绑定具体网卡，绕过 TUN 的策略路由。在 FakeIP 环境下（DNS 返回 `198.18.0.0/15`）的表现是：卡在 `NeedsLogin` 一直到超时，日志里一个控制平面错误都没有，极难定位。

**`unsafe` 是权宜之计。** tsnet 不暴露它内部的 `LocalBackend`，本工具用反射读取未导出字段 `lb` 换取 `MagicSock`。产品代码不得沿用：`pkg/sdk` 需要正式的 Conn 注入点，否则任何上游字段重命名都会在运行时静默失败。

## 已知限制

- 只用 `Reusable` 的 auth key；一次性 key 在第一次运行后即失效，报 `invalid key: API key ... not valid`。
- 只覆盖 Direct 与 DERP。Peer Relay 需要能触发中继的拓扑（对称 NAT + 候选节点），当前未验证。
- 字节数为 WireGuard 净荷口径，未与 `tcpdump` 做误差比对（`AT02` 待办）。
- 真实节点地址不应写入本仓库；报告一律使用 `100.64.0.0/10` 占位地址。
