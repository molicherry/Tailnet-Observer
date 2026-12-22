# Phase 2 可选的只读 Web 和备用上报

依据 [PRD](../PRD.md) D06、D10、T17、T40、T53、T54、T76、AT13、AT23 及第 8.1.1 节。
边界见 [ADR-0020](adr/0020-tunnel-origins.md)，协议见 [8.6](PROTOCOL.md)。
本文的地址、网卡和域名均为示意。请先使用[私网套件](PRIVATE-RUNTIME.md)完成注册和私网读写验证。

## 是否需要开启

默认的 `serve ABSOLUTE_DIR` 和 `lite-run ABSOLUTE_DIR` 不启用公网。
方案 A 或 C 均可只在 Tailnet 运行。现有 systemd 单元、Windows 任务和配对命令不自动更改。
仅当用户同意指定第三方处理数据时，才分别为下列用途授权。

| 用途 | 经 Cloudflare 处理的数据 | 限制 |
|---|---|---|
| 只读 Web | 用户登录、会话、节点和采集器名称、状态、诊断、历史及访问元数据 | 单独账户登录，可查看本服务器授权范围内的监控视图。没有初始化、审批和写配置权限 |
| 已注册 Lite 或 Embedded 备用上报 | 备用凭据、已有绑定对应的监控批次、确认回执及访问元数据 | 仅 `POST /api/v1/telemetry/batch`，没有注册、签发、命令、管理或通用查询 |

第三方边缘终止 HTTPS。启用前检查其访问、缓存、请求记录、留存策略和当地合规要求。
禁用敏感请求头、请求体、响应体和会话日志。两个域名禁止缓存动态响应。不得把控制面、
私网 HTTP 端口、初始化、DERP Manager 或 Runner 配置成 Tunnel 目标。

## 同机部署前提

1. 使用带 `observer_web` 的 Linux Server，在专用非 root 账户下运行。已有私网身份和
   监控库需完整保留。启动时仍会核对本机私网身份。通过后两个入口有各自的套接字和鉴权，
   不通过 tsnet 转发请求。现有宿主机服务不会因创建 Docker 网络而自动加入该网络。
2. 为 Observer 和选定的 cloudflared 单独创建同机 Docker `--internal` 网络，
   只连接这两个容器。用未占用的 RFC1918 IPv4 `/29`，固定两个地址。各自原有的
   必要出站连接应与这张网分离。禁止宿主端口映射、host 网络、共享代理网络和跨机明文跳转。
   不接入其他应用、Manager 或 Runner。主机、内核、Docker 管理员和连接器必须可信。
3. 从容器内核对专用网卡名、地址、掩码和成员。示例使用 `eth1`、`172.28.8.2` 和
   `172.28.8.3`。监听器绑定网卡和单一地址，只接收该连接器的 TCP 源地址。
   不满足上述隔离条件时保持关闭。当前实现没有可替代同机隔离的跨机 Origin TLS 模式。
4. 在两个独立的公开 DNS 名称上强制客户端 HTTPS，采用可信域名证书。
   保留原始 Host，只接受边缘给出的单个 `X-Forwarded-Proto: https`。该信号仅用于拒绝
   非 HTTPS 请求。应用不会把转发头、Cloudflare 头或主机名作为用户或设备身份。
   禁止将请求重写到私有 A/C 服务。需要公网功能时请参考
   [Cloudflare 的 Tunnel 路由协议说明](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/routing-to-tunnel/protocols/)。

下面是**两个入口都获得授权**时的配置示例。只保留实际需要的顶层键。
不使用 `null` 或 `enabled`。域名用小写规范主机名，不能包含协议、端口或路径，也不能
使用 IP、通配符、`ts.net` 名称、私网方案 C 主机名或另一项的域名。

```json
{
  "web": {
    "host": "view.example.test",
    "interface": "eth1",
    "listen": "172.28.8.2:19081",
    "connector": "172.28.8.3"
  },
  "telemetry": {
    "host": "upload.example.test",
    "interface": "eth1",
    "listen": "172.28.8.2:19082",
    "connector": "172.28.8.3"
  }
}
```

## 配置、验证和启停

1. 如需只读 Web，以服务账户在本机交互式终端运行以下命令。初始化本身不启动监听。
   用户名为 3–32 个 ASCII 字符，首字符为字母或数字，后续还可使用点、下划线或连字符。
   口令输入两次，不放在命令行、配置、环境变量或聊天中。使用独立随机口令，
   20–128 个可打印字符，至少 10 个不同字符，大小写字母、数字、其他字符至少三类，
   不含用户名。`origin-web.sqlite` 绑定私网身份和该公开主机名，独立于私网账户库。
   禁止通过公网首次设置、重置、复用其他库或自动改绑。现有账户不可用同一命令覆盖。

   ```sh
   observer-server origin-web-init /var/lib/observer-server view.example.test viewer
   ```

2. 在同一服务账户自有的 `0700` 状态目录中，以 `0600` 权限原子替换 `origins.json`。
   只允许普通文件，禁止链接、重复字段、未知字段和超过 4096 字节的输入。
   可先放入 `{}`，启动后再逐项配置。进入上述专用网络环境，在已有的
   `serve` 命令上显式加入 `--origins`。同一个状态目录不能启动第二个 Server。

   ```sh
   observer-server serve /var/lib/observer-server --origins
   ```

3. 约每 5 秒重新加载一次。出现 `Origin configuration applied` 后核对实际监听与网络成员，
   确认停用的端口未监听。如出现 `Origin configuration or listener unavailable`，
   核查文件、账户库、绑定网卡与来源地址。文件不可读或结构非法会关闭两个入口。
   单个监听器无法启动时不会把请求移交另一入口。
4. 本地验证通过后再分别发布精确路由。示例中 Web 目标为 `http://172.28.8.2:19081`，
   上报目标为 `http://172.28.8.2:19082` 且限制批次路径。这里的 HTTP 仅适用于上述
   受控同机专网最后一跳。只读用户通过 `https://view.example.test` 登录，确认能读取
   已知快照并退出。会话使用专用 Secure、HttpOnly、SameSite=Strict Cookie 和 CSRF 校验。
   无注册、采集器审批或凭据签发入口。当前未提供 TOTP。
5. 需要备用上报时，由已配对的 Linux 或 Windows Lite 用户显式选择上报主机名。
   修改原来的启动命令，避免并行占用同一队列。下例以 Linux 套件中兼用的二进制为例。

   ```sh
   observer-server lite-run /var/lib/observer-lite --public-fallback upload.example.test
   ```

6. 撤销时先撤下对应云端路由，再在 `origins.json` 中移除对应键。确认端口关闭、
   会话或令牌失效、另一端口与私网仍正常。全部关闭用 `{}`，后续还可移除 `--origins`。
   停止 Lite 的公网授权须移除其启动参数并重启该 Lite，保存既有私网配置和队列。
   Server 不持有 Cloudflare 控制台凭据，无法代替管理员撤下外部路由。

## 如何判断一次备用投递

- 每次先尝试私网。已注册的写端收到私网批次 ACK 后，才会向私网申请指定域名的
  独立授权。双方配置必须匹配。随机凭据仅驻留内存，服务端只存摘要，有效期最多一小时。
  正常私网上报时可提前刷新。重新签发、撤销写端、关闭或重启上报入口会使旧授权失效。
- 只允许本轮授权后、本次运行新采集的批次。历史队列不会因变更目的地而自动转发。
  连续三次确认绑定的 TCP 连接不可达才选择备用。身份、路由验证不符、TLS/证书错误、
  认证失败、限流、服务错误、重定向和无法定位阶段的超时均不能触发备用。
- 备用使用系统信任根、指定域名和 HTTPS 443。拒绝非公网目的地址、环境代理和重定向。
  失败保留原批次，恢复优先私网。记录原因、时间和通道，不记录授权内容。按原幂等键
  确认和去重，保留采样时绑定的私网方案。
- [Embedded](PHASE3B-EMBEDDED.md#探测与备用通道) 用单独的 `embedded_host` 字段申请授权。
  DNS 和 HTTPS 均需当前宿主在连接前同步确认套接字保护，网络代次改变时中止本次投递。
  不接受 Full、关联增强核心的 Lite 或任何引导、注册和管理请求。公网只读 Web 不提供 Embedded 视角。
  对新宿主适配的验证限于[隔离测试](../test/phase3b/EMBEDDED-2026-12-16.md)，真实 Android 和 Tunnel 组合尚待联测。
- [验收记录](../test/phase2/TUNNEL-2026-12-14.md)区分隔离容器、临时公网实测与单元测试。
  其中的共享 Traefik 跳转只供短时合成数据测试，不是常驻部署示例。
