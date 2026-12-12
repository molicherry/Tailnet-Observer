# 私有 Observer Server 验证入口

依据 [PRD](../../PRD.md) D06、T40、T54、AT01、G05、G07 和
[ADR-0005](../../docs/adr/0005-private-runtime-boundaries.md)。
本模块只提供单个 Lite 实例的注册、快照上报和按 Tailnet 查询节点。
使用 Go 1.27.4 和官方 Tailscale v1.106.4，需在本目录单独构建。

## 离线验证

```powershell
go test -tags=ts_omit_logtail ./...
go vet -tags=ts_omit_logtail ./...
go build -tags=ts_omit_logtail -o ../../build/tsnetserver.exe .
```

依赖缓存齐备后可设置 `GOPROXY=off`。测试用内存身份、临时 SQLite 和模拟
Listener，覆盖共享节点拒绝、节点与地址变更、状态预检、方案 C 缺证书及退出。
这些测试无法证明真实 Tailnet 上的注册、上传、读取或 TLS 握手已经通过。
已获授权时，可按[本机 LocalAPI 验证说明](../../docs/PHASE2-LOCAL.md)
使用 `integration` 标签显式核对本机 WhoIs。该检查不启动 Server。

## 仅在授权测试环境启动

1. 在仓库之外准备受信任的本机绝对路径，限制为服务账号独占。Unix 下目录
   用 `0700`，敏感文件用 `0600`。Windows 仅接受盘符绝对路径，拒绝 UNC、
   设备路径及备用数据流。程序不检查盘符映射或 NTFS ACL，管理员须核实磁盘
   位于本机，路径不经重解析点，且目录及敏感文件仅允许服务账号和管理员访问。
   对每个目标使用独立目录和新凭据，禁止复用旧数据库或其他客户端的身份。
2. 目录内的 `tsnet/tailscaled.state` 必须来自已独立授权的专用 tsnet 节点，
   只含一个当前有效的官方控制台配置。程序检查该配置与指定稳定节点 ID 的绑定，
   不提供首次登录入口。tsnet 会更新自身状态并在启动时重置 Serve 配置。
   入口预检拒绝已有 Serve 配置、服务或路由通告的状态。
   请勿复制在用节点状态、传入控制台凭据或授予策略写入权限。
3. 在此目录创建 `config.json`，以下值仅示意。通过可信渠道确认本机、发送端和
   读取端的稳定节点 ID 及 Tailnet 的稳定 ID。为两个角色分别生成高熵随机令牌，
   仅填入令牌原始字节的 SHA-256 十六进制摘要，每项 64 位。请勿把原始令牌传入命令行。

```json
{
  "namespace": {
    "server_node_id": "server-example",
    "tailnet_id": "tailnet-example",
    "local_node_id": "agent-node-example",
    "instance_id": "instance-example",
    "server_url": "http://100.64.0.1:8080",
    "channel": "scheme_a_tailnet_http"
  },
  "agent_id": "agent-example",
  "reader_node_id": "reader-node-example",
  "agent_sha256": "<发送端令牌摘要>",
  "reader_sha256": "<读取端令牌摘要>"
}
```

方案 A 的 URL 必须使用本节点的 Tailnet IP。方案 C 将 `channel` 改为
`scheme_c_public_domain_https`，将 URL 改为对应 HTTPS 域名源地址，
并在专用目录提供 `fullchain.pem` 和 `privkey.pem`。程序校验系统信任链、
域名与密钥配对，失败即退出。证书更新后需重启。客户端仍需通过经确认的
Tailnet 路径连接域名所指向的私有服务。

上游 `tsnet` 默认会创建日志上传器，运行时要求已用 `ts_omit_logtail` 构建。
清除鉴权、强制登录及控制地址覆盖环境变量后，仅在获准连接时执行以下命令。

```powershell
..\..\build\tsnetserver.exe serve "D:\ObserverPrivate"
```

运行时在专用目录创建 `private.sqlite`，只使用 tsnet 的本节点 TCP 监听。
处理器按请求校验 Host、通道、角色令牌以及本机和对端身份。WhoIs 使用连接的真实
远端地址，拒绝共享节点、无法核实的节点以及仅通过子网路由可达的地址。该版本
通常只给本机下发稳定 Tailnet ID，因此必须预先核准对端稳定 ID。
按 Ctrl+C 停止。真实 A/C 双端验收和完整部署仍待单独验证。
