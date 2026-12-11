# G01 真实 Tailnet 探针

用于 `G01` 的真实环境验证：加入真实 Tailnet、驱动真实 peer 流量、读取补丁记录的逐对端逐路径字节数。

## 为什么需要它

`wgengine/magicsock` 的单元测试全部基于构造分组与模拟 `PacketConn`，无法证明补丁在真实 `tsnet` 实例里也能正确归因。本工具补的就是这一段。

## 前置：准备打过补丁的上游

本模块不提交 `replace` 指令，因为绝对路径不可复现。构建前自行指向本地已打补丁的上游源码：

```bash
git init /tmp/tailscale-g01
git -C /tmp/tailscale-g01 remote add origin https://github.com/tailscale/tailscale.git
git -C /tmp/tailscale-g01 fetch --depth 1 origin 495fc46e0376ace00c2c941cafd9d43a7be01e73
git -C /tmp/tailscale-g01 checkout FETCH_HEAD
git -C /tmp/tailscale-g01 apply /path/to/repo/upstream/tailscale/0001-magicsock-observer-hooks.patch

go mod edit -replace=tailscale.com=/tmp/tailscale-g01
go mod tidy
```

验证完成后还原临时模块修改，防止误提交本机绝对路径与临时 `go.sum`：

```bash
git checkout -- go.mod && rm -f go.sum
```

## 运行

```bash
export TS_AUTHKEY=tskey-auth-...   # 必须 Reusable
go run . -targets 100.64.0.1:22,100.64.0.2:22 -verbose
```

`-targets` 留空时只做入网与快照，不产生流量；`-state-dir` 留空时每次运行创建 `os.MkdirTemp("", "g01-probe-*")` 并在退出时自动清理（避免在系统临时目录遗留节点状态文件）。

## 输出

结构化行输出，便于脚本解析（`TRAFFIC` 行按对端 Tailnet 地址升序排列）：

```text
RESULT up=OK elapsed=1.868s backend=Running peers=12
RESULT magicsock=OK
SNAPSHOT phase=before peers=12
DIAL target=100.64.0.1:22 ok=3/3
SNAPSHOT phase=after peers=12
EVENTS count=1 dropped=0
PATH_EVENT addr=100.64.0.1 prev=derp next=direct_ipv4 prev_vni=0 next_vni=0
TRAFFIC addr=100.64.0.1 path=direct_ipv4 tx4=1248 rx4=0 ... derp_region=901
```

`TRAFFIC` 给出的是前后两次快照的差值，未变化的 peer 也会列出（全 0）；`PATH_EVENT` 记录运行期间经 `SubscribeObserverPathEvents` 捕获的选中路径切换。

## 两个必须记住的坑

**必须设置 `SystemDial`。** 不设置时 tsnet 会构造 `netns` dialer 并绑定具体网卡，绕过 TUN 的策略路由。在 FakeIP 环境下（DNS 返回 `198.18.0.0/15`）的表现是：卡在 `NeedsLogin` 一直到超时，日志里一个控制平面错误都没有，极难定位。

**`Server.Sys()` 属于上游非稳定内部接口。** `tailscale v1.106.4`（及同源 `metacubex-tailscale`）已导出 `(*tsnet.Server).Sys()`，探针可直接调用 `s.Sys().MagicSock.Get()` 而无需 `unsafe`/反射；但上游在 `Sys()` 注释中明确声明 `This is not a stable API, nor are the APIs of the returned subsystems`，因此产品代码 `pkg/sdk` 仍须定义正式的 `MagicSock` / Conn 注入接口，避免耦合内部子系统布局。

## 已知限制

- 只用 `Reusable` 的 auth key（仅限独立测试用 OAuth Client/密钥，严禁复用 `DERP Manager` 策略写凭据）；一次性 key 在第一次运行后即失效，报 `invalid key: API key ... not valid`。
- 只覆盖 Direct 与 DERP。Peer Relay 需要能触发中继的拓扑（对称 NAT + 候选节点），当前未验证。
- 字节数为 WireGuard 净荷口径（Peer Relay 入站含 8 字节 Geneve 头），未与 `tcpdump` 做误差比对（`AT02` 待办）。
- 真实节点地址与对端公网 underlay 端点不应写入本仓库；报告一律使用 `100.64.0.0/10` 占位地址。
