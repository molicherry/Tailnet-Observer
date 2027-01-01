# 私有 Observer Server 验证入口

依据 [PRD](../../PRD.md) D06、T40、T54、AT01、G05、G07 和
[ADR-0005](../../docs/adr/0005-private-runtime-boundaries.md)。
本模块提供 Lite 实例注册、快照上报、按授权来源查询节点和 24 小时单向历史。Linux 常驻套件另含
[私网监控面板](../../docs/PRIVATE-RUNTIME.md#私网监控面板)，遵循 [ADR-0012](../../docs/adr/0012-private-dashboard.md)。
使用 Go 1.27.5 和官方 Tailscale v1.106.4，需在本目录单独构建。

Linux 的 [Full 开发包](../../docs/PHASE3A-FULL.md) 另带固定补丁的系统核心。使用专用非 root 身份
执行 `full-inspect NODE_ID TAILNET_ID`、`full-join ABSOLUTE_DIR SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN]`、
`full-check ABSOLUTE_DIR` 与 `full-run ABSOLUTE_DIR`。新增 Linux Lite 可用 `lite-run ABSOLUTE_DIR --match-core`
显式核对同核观测。以上模式仅支持私网。原读取端可用 `lite-collectors` 查找已批准的 `fc-` 来源，
用 `lite-links` 和 `lite-history` 的 `--source` 读取。启动新核心前先核对[预检与回退步骤](../../deploy/full/README.md)。

[Windows Full 开发套件](../../desktop/README.md)的监控程序用
`-tags=ts_omit_logtail,observer_windows_full` 构建，仅开放同名的四个 `full-*` 命令。
它要求增强核心和独立的用户私有目录。Windows Lite 安装和身份保留原样。
仅已安装的桌面进程可以在本机以 `full-run --desktop` 启动它自己的采集子进程。
该内部调用核对可执行文件、父进程、会话、管道端点、核心实例与本机节点。只读取当前用户
已配对的默认 Full 配置。关闭输入结束本次采集，回传固定的单字节状态，不传原始事件或日志。
普通命令行不能使用该参数。详见 [ADR-0029](../../docs/adr/0029-windows-desktop-monitor.md)。
[Embedded](../../docs/PHASE3B-EMBEDDED.md) 使用 Linux Server 的
`embedded-issue ABSOLUTE_DIR NODE_ID` 本机签发，待审批的 `ec-` 身份与 Lite、Full 分开。
另可用 `embedded-bootstrap ABSOLUTE_DIR NODE_ID` 签发十分钟一次性邀请，
用 `embedded-cancel ABSOLUTE_DIR INVITATION_ID` 取消尚未兑换的邀请。兑换后按 `ec-` 申请批准、拒绝或撤销。
配置只写入专用目录的私有文件，不能作为网页下载内容或日志。只读用户可在批准后选择该来源。

按 [T53/T76 的独立授权说明](../../docs/TUNNEL.md)，仅独立模式的 Linux `observer_web` 构建可选
`origin-web-init ABSOLUTE_DIR HOST USERNAME` 和 `serve ABSOLUTE_DIR --origins`。
Windows/Linux Lite 可单独选择 `lite-run ABSOLUTE_DIR --public-fallback HOST`。
均默认关闭。现有私网端口只用于已验证 Tailnet，不能作为代理目标。

## 常驻试用

按 [ADR-0010](../../docs/adr/0010-persistent-lite.md) 和[常驻运行指南](../../docs/PRIVATE-RUNTIME.md)，
从仓库根目录运行 `./scripts/build-private-runtime.ps1`。Linux 以专用普通账号运行
`server-init` 选择身份，Windows 用 `lite-init` 进行配对。常驻启动分别使用
`serve` 与 `lite-run`，`lite-check` 离线检查用户凭据，`lite-status` 从服务端读回最新快照。
生成的配置额外固定 `server_tailnet_ip`，两端仅使用所选私有地址的 TCP 8080。
Linux 服务运行期间独占状态目录。不能将临时测试身份、配对消息或运行目录用于常驻服务。

按 [ADR-0070](../../docs/adr/0070-host-server.md)，全新原生 Linux 默认优先使用宿主系统节点。指定 `--mode host` 只允许已验证的宿主，`--mode standalone` 使用自己的持久化 tsnet。旧部署保持原有身份。`server-mode DIR status` 查询两套配置，`server-mode DIR check` 检查尚未占用的宿主网卡和端口。另一身份须先独立配对。`server-mode DIR switch host` 或 `server-mode DIR switch standalone` 在下次重启尝试切换，重启前可用 `server-mode DIR cancel` 取消。详见[双向切换和恢复](../../docs/SERVER-MODES.md)。管理命令始终传入同一个状态根目录。

[默认合装](../../docs/SYSTEMD.md)的原生 x86_64 主机由 Full 完成唯一一次 Tailscale 登录。已准备但未启动的 Full 仍选择宿主模式。已有独立接收端加装时，标准安装路径的私网面板管理员只能请求一次由本机预置的固定内容，接收端没有系统管理权限。加装不改变现有接收端身份或开启 VPN。详见 [ADR-0071](../../docs/adr/0071-server-full-install.md)。

宿主接收端管理员可在私网设置中授权[本机被动采集](../../docs/PRIVATE-RUNTIME.md#接收端本机采集)。网络请求仍不能以接收端身份注册。按 [ADR-0072](../../docs/adr/0072-local-collection-and-rebind.md)，已有 Lite 或 Full 通过 `lite-rebind`、`full-rebind` 保持运行目录不变，另行申请、核验新目标后提交选择。原配对读取端使用 `lite-rebind DIR pair`。用法与失败恢复见[客户端重绑](../../docs/SERVER-MODES.md#4-保持原客户端目录并更换接收端)。

按 [ADR-0016](../../docs/adr/0016-private-collectors.md) 在原服务上[接入更多 Lite](../../docs/PRIVATE-RUNTIME.md#多采集器接入)。
Windows 和 Linux 可用 `lite-join` 申请只写身份，`lite-run` 在批准后开始上报。
Linux 服务账号可运行 `collector-target`、`collector-list` 和 `collector-approve`、`collector-deny`、
`collector-revoke`。原 Windows 读取端使用 `lite-collectors [目录] [--list]` 核对来源，
并在下列 `lite-links` 和 `lite-history` 命令末尾追加 `--source AGENT_ID` 切换。
机器注册和上报格式不变，新增凭据不含读取权限。常规临时验证不启用多采集器。

新版 Windows 客户端的 `lite-web` 命令核对并显示已有私网入口。Linux 服务账号可运行
`web-approve` 授权一个浏览器首次建号。该命令只访问独立认证库，不启动第二个网络实例。
常驻套件的 Linux 构建使用 `-tags=ts_omit_logtail,observer_web`，依赖事先构建的
`web/dist/`。下方未带 `observer_web` 的普通开发构建只包含机器接口。

按 T15 和 [ADR-0015](../../docs/adr/0015-lite-link-views.md)，Windows 可以使用
`lite-links ABSOLUTE_DIR` 查询当前绑定 Lite 的出向链路汇总。显式追加 `--list` 才请求
拓扑标签并显示设备名称、稳定 ID 和每个方向的路径信息。命令不发起对端探测。
升级 Server 后使用新版读取程序，原采集配置可保留。

按 T3、T68、T77 与 [ADR-0013](../../docs/adr/0013-lite-link-history.md)，Windows 可运行
`lite-history ABSOLUTE_DIR [PEER_ID]` 读取绑定采集端到可见对端的历史汇总，省略对端时读取监控链路。
可追加 `--week` 或 `--range FROM TO`，起止时间用 RFC3339 整点，`--source AGENT_ID` 放在最后。
`doctor ABSOLUTE_DIR` 校验实际通路，方案 C 可显式加 `--browser-dns`。`lite-diagnostics ABSOLUTE_DIR`
汇总当前诊断，详见[运行手册](../../docs/PRIVATE-RUNTIME.md#基础诊断和自检)。
旧版常驻采集器可以继续上报。新版 Server 首次启动时将旧监控库备份至原版本并升级至 v5，采集授权库独立备份并升级至 v3。[被动连接质量](../../docs/PROTOCOL.md#full-被动连接质量)需要新版 Full 核心和采集器。回退需要
[一致状态备份](../../docs/SYSTEMD.md#更新停止和恢复)。

按 [ADR-0011](../../docs/adr/0011-attended-service-pairing.md)，首次安装方案 A 时也可运行
`start-lite-auto.ps1`。Windows 的 `lite-auto` 与 Talus Connect 0.5.0 的专用终端自动交换
配对消息，独立模式首次入网需在官方页面批准新设备。宿主模式无需额外入网。已配对的两端继续使用原有配置。

## Linux 与 Windows 跨主机测试

见[方案 A 操作清单](../../docs/SCHEME-A-FIELD-TEST.md)与[方案 C 操作清单](../../docs/SCHEME-C-FIELD-TEST.md)。所有实测需要有人值守，批准同一
Tailnet 下的临时节点。Windows 的 `field-auto` 可通过可选的 Talus Connect 0.4.0
适配器启动 Linux 的 `field-host`，并验证配对、服务重开和退出回执。协议与信任边界见
[ADR-0008](../../docs/adr/0008-supervised-field-check.md)。没有该适配器时，按
[ADR-0007](../../docs/adr/0007-cross-host-scheme-a.md) 使用 `field-send` 和 `field-host` 手动配对。

默认 A 仍用 IPv4。按 [ADR-0009](../../docs/adr/0009-scheme-c-field-check.md)，
在 `field-auto` 或 `field-send` 参数末尾显式追加 `--https DOMAIN` 选择方案 C，
再加 `--ipv6` 可验证 IPv6。用 `field-plan` 加相同选项只检查模式和域名。
Linux 以专用普通账号运行 `field-cert-check DOMAIN`，检查预置证书和权限。
两端均限定本次配对的地址族和私有 TCP 8080。C 保留原始域名的 Host、SNI 和系统
证书验证，拒绝重定向与 HTTP 降级。申请证书前请注意域名和 SAN 可能永久公开在 CT 日志中。

在已配置 Go 1.27.5 的 PowerShell 7.3+ 中，从仓库根目录运行
`./scripts/build-field-check.ps1`，可生成 `build/observer-field-kit.zip` 和解压版
`build/field-kit/`。包内有 Linux amd64、Linux arm64、Windows amd64 程序、各自的
SHA-256 校验值、`start-field-auto.ps1` 及中文方案。测试包不包含插件、已授权的状态、配置或数据库。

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

## Windows 单机方案 A 实测

[ADR-0006](../../docs/adr/0006-ephemeral-scheme-a-check.md) 记录了临时身份的使用范围。
需要已登录官方 Tailscale 的 Windows 客户端、同一 Tailnet 新增临时节点的权限，
以及允许本机访问该节点 TCP 8080 的访问策略。登录由操作者在本机默认浏览器完成。
该命令每次会申请一个新节点，仅在有授权时运行。使用上面构建的程序。

按 T40、AT12，临时接收端、迁移对端和服务端初始化共用登录状态提示。最初 1 分钟内需取得
官方登录请求，包括首次读取本地状态的时间。交给浏览器或私密终端之后，继续使用原有总时限。
程序只在阶段变化时显示提示。`Waiting for Tailscale login confirmation` 表示本地尚未确认登录，
`Waiting for Tailscale device approval` 表示设备待批准，`Tailscale node starting` 表示节点启动中。
`Tailscale status unavailable` 表示最近一次读取失败，不能据此判断用户是否批准。
超时或取消时附带最后一次观测到的阶段。只在已交付登录请求并读到运行状态后进入身份复核，
提示中不包含登录链接、原始错误或其他设备的信息。

```powershell
..\..\build\tsnetserver.exe live-check
```

1. 核对本机官方适配器与当前节点身份，然后启动独立的临时 `observer-server`。
   在打开的官方 Tailscale 页面选择与当前客户端一致的 Tailnet 并授权。
   需要管理员批准设备时，请核对这次新增的测试节点。全程最长 12 分钟。
2. 程序核对双方的稳定 ID 与所属 Tailnet，仅在临时节点的私网 IPv4 上监听。
   Lite 固定源地址与 Tailscale 接口，校验实际路由和连接对端，再发送一次被动快照。
   不需要域名、公网端口、证书或持久的 Server 身份。
3. 注册、确认回执和完整读回通过后，程序验证随机错误令牌和上报令牌均不能读取节点。
   相同批次重复提交不得改变接收时间。随后关闭监听和 SQLite，保留临时节点身份，
   重开服务并在重放前验证原快照仍可读，再重放核对。
4. 成功返回 0。退出时检查临时节点的注销回执与数据库清理提示。若进程被强行终止，
   应复核本次测试节点及当前用户临时目录内对应的 `observer-session-*` 目录。
   注销回执不代表管理台中的设备历史记录已删除。

若身份比对失败，请核对登录的 Tailnet、设备审批与节点可见性。路由或拨号失败时，
检查 Tailscale 适配器、目标路由和 TCP 8080 访问规则。不要关闭 VPN 或改用普通 HTTP
拨号来绕过校验。本项不覆盖整机断网、跨主机、方案 C 及长期运行。

## 使用已有专用身份启动 serve

以下旧式独立节点说明仅适用于已有专用 tsnet 身份。复用宿主的安装请按上面的常驻试用步骤操作，切勿拷贝系统守护进程的状态文件。

1. 在仓库之外准备受信任的本机绝对路径，限制为服务账号独占。Unix 下目录
   用 `0700`，敏感文件用 `0600`。Windows 仅接受盘符绝对路径，拒绝 UNC、
   设备路径及备用数据流。程序不检查盘符映射或 NTFS ACL，管理员须核实磁盘
   位于本机，路径不经重解析点，且目录及敏感文件仅允许服务账号和管理员访问。
   对每个目标使用独立目录和新凭据，禁止复用旧数据库或其他客户端的身份。
2. 目录内的 `tsnet/tailscaled.state` 必须来自已独立授权的专用 tsnet 节点，
   只含一个当前有效的官方控制台配置。程序检查该配置与指定稳定节点 ID 的绑定，
   `serve` 不提供首次登录入口。tsnet 会更新自身状态并在启动时重置 Serve 配置。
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
按 Ctrl+C 停止。[方案 A 跨主机验证](../../test/phase0/SCHEME-A-CROSS-HOST-2026-12-12.md)
与[方案 C 双栈实测](../../test/phase2/SCHEME-C-2026-12-14.md)分别记录实测范围。
关闭 MagicDNS 与官方 HTTPS 的专用测试环境仍待验证。
