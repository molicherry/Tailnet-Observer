# Phase 2 本地快照验证

首轮提供两个命令行程序。Lite 只读取一次状态，Server 从标准输入导入一份快照并查询已保存的节点。两个程序都不会启动监听、修改 VPN 配置或向外部上报。下方示例使用虚构数据，无需登录 Tailscale。

## 从源码运行

在仓库根目录使用 PowerShell 7 和 Go 1.26.1 或更新版本。下列命令只在当前会话中选择工具链。已有本地编译产物时可直接执行第二段。

```powershell
if (Test-Path ./build/tools/go/bin/go.exe) {
    $env:PATH = "$PWD\build\tools\go\bin;" + $env:PATH
    $env:GOPATH = "$PWD\build\gopath"
    $env:GOCACHE = "$PWD\build\cache"
}
go build -o build/bin/ ./cmd/observer-agent-lite ./cmd/observer-server
```

```powershell
$sample = '{"BackendState":"Running","Self":{"ID":"node-1","TailscaleIPs":["100.64.0.1"]},"Peer":{"a":{"ID":"node-2","Active":true,"CurAddr":"192.0.2.3:4321"},"b":{"ID":"node-3","Active":false,"Relay":"xyz"}}}'
$sample | ./build/bin/observer-agent-lite.exe snapshot -tailnet-id demo -stdin |
    ./build/bin/observer-server.exe import-local -tailnet-id demo -data-dir ./build/demo

$nodes = ./build/bin/observer-server.exe nodes -tailnet-id demo -data-dir ./build/demo | ConvertFrom-Json
$nodes.snapshot.peers | Format-Table peer_node_id, path_type, activity, rtt_ms
```

应返回 `acked_through_seq=1`。快照不含事件，因此 `accepted_count=0`。查询时能看到
`node-2` 的 `direct_ipv4`、`node-3` 的 `unknown` 和空的 RTT。仅凭空闲节点的
`Relay` 字段无法确认观测路径。示例公网端点和原始 JSON 不入库。

## 现有 Tailscale 客户端

省略 `-stdin` 时，Lite 只调用本机 `tailscale status --json`。请使用当前账户私有的目录，
快照可能包含稳定节点 ID、机器短名、主机名、Tailnet 地址、在线状态和节点密钥到期时间。
字段边界见 [ADR-0014](adr/0014-lite-node-presence.md)。勿将真实输出提交到仓库。

```powershell
./build/bin/observer-agent-lite.exe snapshot -tailnet-id my-network |
    ./build/bin/observer-server.exe import-local -tailnet-id my-network
./build/bin/observer-server.exe nodes -tailnet-id my-network
```

- `-tailnet-id` 是操作者选定的本地命名空间标签，不能用作网络身份凭证。单库绑定一个标签。切换网络请另指定专用 `-data-dir`。
- 默认数据库是 `server/data/local/local-snapshots.sqlite`。本地导入仅接受可信操作者的输入，不可接到网络服务。每次导入视为一次新的本地采样会话。读取结果是最后保存的快照，接收时间不代表当前在线。
- 本地导入的裸快照没有独立的整体采样时间，首次接收按批次发送时间排序。已替换会话的重放不会刷新当前快照。对于从未接收过的会话，无法仅凭新的发送时间辨别历史重放。常驻 Lite 另通过[协议第 8.1 节](PROTOCOL.md)的批次元数据保留原始采样时间。

## 使用本机已有的 Tailscale 客户端

用 PowerShell 7.3 或更高版本执行 [本地验证脚本](../scripts/test-lite-local.ps1)。
它在临时私有目录导入一次快照，另起进程查询，逐字比对快照并验证其他命名空间不可见。
只输出汇总，结束后清理该次运行生成的数据库。运行前先构建上文的两个程序。

```powershell
./scripts/test-lite-local.ps1
```

[独立服务原型](../integrations/tsnetserver/README.md)使用 Go 1.27.4。
在已准备好依赖的该模块目录下，可额外调用本机 LocalAPI 检查 WhoIs。
测试从当前状态选择已有直连活动的对端，每个地址族最多一次，用模拟端口比对稳定节点 ID。
无符合条件的对端时输出 SKIP。此测试不拨号、不启动服务、不验证真实入站授权。

```powershell
$env:OBSERVER_CHECK_LOCAL_WHOIS = '1'
try {
    go test -count=1 -v -tags "integration,ts_omit_logtail" -run '^TestInstalledLocalWhoIs$' .
} finally {
    Remove-Item Env:OBSERVER_CHECK_LOCAL_WHOIS
}
```

在 Windows 上核对方案 C 的 IPv4 和 IPv6 路由时，在同一模块下追加网卡检查。
测试通过本机 LocalAPI 获取现有活跃直连对端，对两个地址族分别核对预期身份、
源地址、Windows 选择的路由和官方适配器。检查子项结果，`SKIP` 不算通过。

```powershell
$env:OBSERVER_CHECK_LOCAL_WHOIS = '1'
$env:OBSERVER_CHECK_INTERFACE = '1'
try {
    go test -count=1 -v -tags 'integration,ts_omit_logtail' -run '^(TestPinnedWindowsRoutes|TestInstalledLocalWhoIs|TestPinnedWindowsInterface)$' .
} finally {
    Remove-Item Env:OBSERVER_CHECK_LOCAL_WHOIS,Env:OBSERVER_CHECK_INTERFACE
}
```

## 验证范围

`go test -race ./...` 中的 [Lite 测试](../internal/lite/report_test.go) 用回环 HTTP(S)、
模拟的专用拨号和对端身份验证注册、gzip 上传、提交后确认、重启重放和冲突拒绝。
HTTPS 用例使用测试进程内的临时证书，验证 Host、SNI 与拒绝不受信任的证书。
[Server 测试](../internal/server/private_test.go) 覆盖读写分权、错误身份、超限输入及敏感字段。
Windows 竞态测试需要启用 cgo 并准备兼容的 C 编译器。

另有显式启动的 [Windows 单机方案 A 实测](../integrations/tsnetserver/README.md)。
它会在本机打开浏览器申请临时节点，使用现有客户端、专用绑定拨号和独立的 tsnet
监听验证注册、上报、权限隔离、重放与重连。只读 LocalAPI 测试和该命令分别执行。
2026-12-12，[方案 A 跨主机测试](SCHEME-A-FIELD-TEST.md)使用 `field-auto` 完成了
[Windows Lite 到 Linux 临时 tsnet 节点的实测](../test/phase0/SCHEME-A-CROSS-HOST-2026-12-12.md)。
注册、快照上报与读回、权限隔离、重放、监听与 SQLite 重开及清理检查均通过。
[方案 C 测试工具](SCHEME-C-FIELD-TEST.md)可用同一套命令验证指定 Tailnet IPv4
或 IPv6 的 HTTPS 通道。离线测试用内存网络和临时证书检查域名、SNI、权限、持久化、
过期证书、错误签发者和 HTTP 降级。实网测试另需自有域名、公共 CA 证书和 Linux 专用账号。

## 常驻试用

按 [Linux systemd 安装指南](SYSTEMD.md)和[常驻运行指南](PRIVATE-RUNTIME.md)为
Server 授权独立节点并配对单个 Windows Lite。常驻模式使用专用状态与数据库，
不能复用上述临时节点或本地导入库。Lite 默认每 30 秒被动采样，补传保留原始采样时间。

[首装、手动配对和服务重启已通过实测](../test/phase2/PRIVATE-RUNTIME-2026-12-13.md)。
Linux 套件内嵌[私网面板](PRIVATE-RUNTIME.md#私网监控面板)，从已配对的读取节点查看最新快照和
[单向路径历史](PRIVATE-RUNTIME.md#单向路径历史)。本地导入的裸快照没有会话采样证据，不生成历史区间。
[方案 C 双栈实测](../test/phase2/SCHEME-C-2026-12-14.md)已通过。[监控库 v3 私网升级](../test/phase2/PRIVATE-UPGRADE-2026-12-14.md)及
[Tunnel 隔离开关和双域名公网链路](../test/phase2/TUNNEL-2026-12-14.md)已通过。公网使用临时身份、合成数据及注入的私网不可达信号。关闭 MagicDNS 与官方 HTTPS 的独立网络、常驻首次自动配对、长稳、完整凭据轮换与撤销、DNS-01 续期仍需分别验证。继续按
[Phase 0 退出评审](PHASE0-EXIT-REVIEW.md) 跟踪。Android 与 Windows 工具条件可用
[只读清点脚本](../test/phase0/LOCAL-CHECK.md) 检查。
