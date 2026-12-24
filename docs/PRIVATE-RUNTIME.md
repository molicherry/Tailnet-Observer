# Linux Server 与多台 Lite 常驻试用

适用于 Phase 2 Lite 与 Phase 3A 私网 Server，依据 PRD D06、D08、T3、T17、T35、T38、T40、T54、T67、T68、T73、T77、
AT01、AT06、AT13、AT14、AT23、AT24、AT27、ADR-0010 至 ADR-0013。先升级 Server，再启用新版 Lite。
保留首次配对的 Windows Lite 和唯一读取端。其他 Windows 或 Linux 节点可单独申请上报权限，
各自保存快照、幂等回执和有限的单向路径历史。尚未完成长稳和 G05、G07 全量验收。

## 准备两端

- 按 [Linux 安装与恢复](SYSTEMD.md) 构建、核对 ZIP 的 SHA-256 并完成首次安装。
  新的原生 x86_64 主机默认合装 Full。安装后服务处于停止状态。由主机管理员启动并登录 Full 后，Server 复用同一节点，无需第二次 Tailscale 登录。仍需配对 Windows 读取端。
  已有独立 Server 可在私网设置中选择加装 Full，完成后另行[切换到宿主模式](SERVER-MODES.md)。不要复制临时检查的 `field-host` 或宿主的节点状态。
- Windows amd64 使用已登录的官方 Tailscale 客户端，当前用户能读取 LocalAPI 和
  `tailscale status --json`。将同一份已校验的包解压到仅受信任用户可写的固定本地目录。
  下列 PowerShell 命令在该目录运行。配置目录另行创建，不放在构建或解压目录里。
- 默认方案 A 使用所选接收端身份的 Tailnet IPv4 和 TCP 8080。允许该 Windows 节点访问此端口，
  核实同一 Tailnet 内的设备可见性和审批条件。无需为宿主开放公网端口、调整路由或重启宿主 VPN。
  如需 HTTPS，请在首次配对前阅读下文方案 C 的准备要求。

## 私网监控面板

本节适用于已经配对、正在运行的两端。首次安装请先完成下文的配对与启动。
Linux 私有套件把面板嵌入 Server，沿用原来的 Tailnet 私有端口。已配对的旧版 Lite
可继续上报。下列地址检查请使用新版套件中的客户端，不需要替换正在采集的进程。

1. 在配对的 Windows 账户下核对已有配置和目标。第一条命令只设置本机变量。
   第二条通过固定路由和预期节点身份检查面板入口，只输出已验证的私网地址。

   ```powershell
   $dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
   $url = .\observer-lite.exe lite-web $dir
   if ($LASTEXITCODE -eq 0 -and $url) { Start-Process -FilePath $url }
   ```

2. 仅在可信设备上使用，先确认浏览器地址、Tailnet 私有连接及代理绕过规则。浏览器自行解析
   和连接，不能继承 CLI 的接口固定。方案 A 由 WireGuard 保护，HTTP 缺少独立应用层
   TLS 身份验证，浏览器 Cookie 没有 Secure 属性。方案 C 要求浏览器正确解析到私网地址、
   信任公共 CA 且域名匹配。连接失败时核查 ACL、地址、身份与证书，禁止关闭校验或降级。
3. 首次建号时页面显示公开的浏览器指纹。仅对亲自打开的可信浏览器授权。默认安装下，
   展开“服务器管理员操作说明”，在 Linux 的 root 终端执行完整命令。文本框与下载文件
   均包含切换服务账户的 `runuser` 前缀及当前指纹。管理工具也可通过已获准的 SSH 执行。
   使用下方示例时，将最后一项替换为页面的 32 位十六进制指纹。不要传输 Cookie、密码或登录链接。

   ```sh
   runuser -u observer-server -- /usr/local/bin/observer-server web-approve /var/lib/observer-server BROWSER_FINGERPRINT
   ```

   已在 `observer-server` 账户下运行时，从 `/usr/local/bin/observer-server` 开始执行即可。
   若看到 `cannot open existing web account store as the service user`，先核对执行身份及
   服务是否已启动并创建 `web.sqlite`。请保留状态目录的 0700 和账户库的 0600 权限。

4. 原浏览器每 5 秒检查一次授权，自动转到创建账户页。引导 Cookie 最长 15 分钟，
   单次授权最长 10 分钟，以较早到期者为准。两者均会在服务重启或更换浏览器后失去匹配。
   新授权替换旧授权。若过期，请重新核对当前指纹。设置独立用户名和 12–128 个字符的密码。
   用户名为 3–32 位 ASCII 字母、数字、点、下划线或短横线，首位为字母或数字。
   首个账户创建后永久关闭该建号入口。请妥善保存密码，本版本没有自助重置功能。
5. 后续仅使用面板账户登录。30 分钟后会话到期，退出登录或重启 Server 也会使会话失效。
   访问仅限现有读取节点，来自其他 Tailnet 设备的请求会被拒绝。不要公开映射端口。

单机概览展示当前采集器最新可见节点、当前单向活跃链路、已知选定路径比例及本机采集覆盖率。
已知路径比例的分母为活跃业务链路数。采集覆盖率为有新鲜本机采样的可见节点数除以当前视角的可见节点数，
含采集端自身。各视角独立计算，不能据此推断整个 Tailnet 的设备总数。
监控服务自身对端从业务链路单列。节点列表支持筛选、搜索与分页。详情页分别列出采样、
入库和具体路径观测时间。反向路径只取自对端自身的独立上报。Lite 的连续 RTT、实际流量和中继区域仍未知。

### 节点名称和状态

清单包括本机和该 Lite 客户端可见的对端。优先显示 `tailscale status` 中的机器短名，
其次用安全的主机名。缺少名称时仍可按稳定 ID 查找。设备改名保留同一条历史，
多台同名设备保留各自的记录。可用名称、ID 或 Tailnet IP 搜索，也可以单独筛选「仅对端」。

- 「在线」「离线」取自采样时 Tailscale 到控制平面的连接状态。在线且链路空闲是正常组合。
- 「密钥已过期」可独立筛选，也可以和「离线」同时选择。已标记的节点已计入节点总数。
  详情页显示可用的节点密钥到期时间，按浏览器时区显示。采集过程不读取密钥内容。
- 旧版 Lite、缺失字段或快照过期时，在线状态为未知。密钥信息缺失时不推断永久有效。
  采集器失联和节点离线分开显示。

先[备份并升级 Server](SYSTEMD.md#更新停止和恢复)，再停止原 Lite 任务，保留配置和缓存，
以原用户更新经校验的 Windows 程序与清单，运行 `lite-check` 后启动原任务。无需重新配对。
浏览器会话在服务重启后失效，请使用原账户登录。只升级 Server 时仍能接收旧 Lite 的快照。
回退前确认新批次已送达且没有待发队列，先回退 Lite，再按数据库版本恢复 Server。
见 [ADR-0014](adr/0014-lite-node-presence.md)。

刷新每 15 秒读取最新入库状态，后台标签页暂停请求，不发起探测。暂停刷新期间数据仍会老化。
缺少两次计划采样后，路径不再计入当前状态。默认 60 秒，监控页可查看实际周期。90 秒未见有效上报仅表示采集器失联。
晚到的旧快照可以证明发生了投递，不能证明当前 VPN 在线。缺少采样时间的旧快照只显示身份。
默认不启动公网入口。可选的[只读 Web 和备用上报](TUNNEL.md)需要分别授权，
不能将私网监听端口接到 Tunnel。Manager 审批单独隔离。
[Embedded](PHASE3B-EMBEDDED.md) 通过 Linux 服务账号签发直配片段或一次性邀请，每个写端须独立批准。
[Linux Full 开发包](PHASE3A-FULL.md)独立提供核心、采集器和部署示例。新版 Server 可在私网
接收 Full，面板选择 Full 生成加入命令。Linux Lite 可显式使用 `lite-run DIR --match-core`
读取同一核心的本次运行标识以比较路径。不会导入 Full 计数器。
监控库 v3 的[备份、升级和验收记录](../test/phase2/PRIVATE-UPGRADE-2026-12-14.md)可供升级前核对。

## 多采集器接入

按 [ADR-0016](adr/0016-private-collectors.md) 试行 T1、T2、T15、T35、T40、T54、T66–T68 与 AT05 子集。
已经配对的服务先[备份并升级 Server](SYSTEMD.md#更新停止和恢复)。保留原有配置、账户、计划任务和队列。
追加采集器不需要重新运行 `server-init` 或 `lite-init`，也不会新建 Tailscale 节点。

已经注册的设备更换接收节点时，按[重新绑定和回退](SERVER-MODES.md#4-保持原客户端目录并更换接收端)操作。主读取端、新增写入端与桌面客户端各有独立入口。切换时历史记录保留在原接收身份下，旧队列不会发往新目标。

使用 Windows Full 时，在私网面板「采集器」中选「Windows Full」，按[桌面接入步骤](../desktop/README.md#在向导或客户端配置监控)
填写接收端地址。管理员核对模式、申请 ID 和节点 ID 后批准。客户端会自动开始本轮采集，检查首批回执及上报时间。
下面的终端步骤适用于 Lite。

1. 选择另一台已登录同一官方 Tailnet 的设备。确保它能直接看到服务节点，允许访问对应私网 TCP 8080。
   设备要能读取本机 LocalAPI 和 `tailscale status --json`。使用与平台和架构匹配的同版可信运行包。
   Linux 使用内核模式 `tailscale0`，专用非 root 账号和私有的本地目录。无需重启宿主 VPN。
2. 在原读取设备登录面板，选择「采集器」→「添加采集器」，选 Windows 或 Linux。
   可在文本框选择命令，也可下载文本。命令含私网目标及稳定 ID，请仅交给预期设备。
   在新设备上先核对包和文件摘要，再到解压目录执行。Linux 用 `unzip` 解压新版包后可直接运行。
   若解压工具未保留执行位，核对文件后运行 `chmod u+x ./observer-server`。
   同一 Linux 程序使用 `lite-join` 和 `lite-run` 子命令时只运行采集器。后台安装见下文。
3. 将新设备终端的完整申请 ID 与面板待审批项核对，确认对应的稳定节点 ID 后批准。名称可能重复。
   申请有效期 10 分钟，重试不延长。命令的后半段会每 15 秒等待批准，获批后立即开始采集。
   新设备不会得到读取权限。拒绝、过期或撤销的申请不可恢复，重新申请须使用新私有目录。
4. 在「已授权」检查注册、首报和采样时间。点击「查看视角」或进入「单机概览」选择「采集视角」。
   选择「方向矩阵」查看当前来源及反向。两端分别遵守各自的观测窗口，可能显示不同路径。
   详情中的「查看反向历史」会切换到对端视角。只有一端上报时不补造反向或时长。
5. 在新设备上按 Ctrl+C 停止前台采集。以后运行 `lite-run ABSOLUTE_DIR` 即可。
   `lite-check ABSOLUTE_DIR` 只检查本地配置。Windows 可用下文的登录任务，指定新增目录。
   原配对目录含 `profile.dpapi`，新增目录只含只写配置 `collector.profile` 及本地运行文件。
   Windows 采用当前用户 DPAPI。Linux 通过专用账号、0700 目录和 0600 文件保护，不提供磁盘加密。
   终端中断后可以在原设备用相同参数重试未过期的申请。切勿复制凭据、队列或混用配置目录。

### 原配对端读回

在原来的 Windows 用户下使用新版程序。默认只输出汇总，`--list` 会列出敏感的设备信息。
按节点核对清单，将 `$source` 和 `$peer` 分别设为对应的 Agent ID 和可见对端的节点 ID。

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\observer-lite.exe lite-collectors $dir
.\observer-lite.exe lite-collectors $dir --list
.\observer-lite.exe lite-links $dir --source $source
.\observer-lite.exe lite-links $dir --list --source $source
.\observer-lite.exe lite-history $dir $peer --source $source
```

省略 `--source` 使用原配对来源，`lite-status` 始终只核对原来源。上报超时不表示 VPN 离线。
采集来源上限为原配对加其他 49 个实例，同时待审最多 50 项。每个新增节点可分别批准一个 Lite 和一个 Full。
两个模式使用独立目录、凭据、队列和审批。`lite-links` 与 `lite-history` 的 `--source` 也接受 `fc-` 标识。
同一节点换实例时先停止原采集器，在面板中核对完整标识再撤销。撤销阻止后续写入，并将该来源移出视图，
保留现有审计和按原保留策略管理的历史。撤销不会远程停止该进程或清空本地队列。
新实例从新目录和空队列开始。原配对身份不在这一撤销流程中。

### 服务端本机管理

可在受信任的服务端终端使用以下命令。`collector-target` 输出申请所需参数，含方案 C 的域名选项。
`collector-list` 显示主来源、生效及待审项，另列最近 25 条失效记录。清单勿写入公开日志。

```sh
cd /
runuser -u observer-server -- /usr/local/bin/observer-server collector-target /var/lib/observer-server
runuser -u observer-server -- /usr/local/bin/observer-server collector-list /var/lib/observer-server
```

逐项决策使用 `runuser -u observer-server -- /usr/local/bin/observer-server ACTION /var/lib/observer-server COLLECTOR_ID`。
将 `ACTION` 替换为 `collector-approve`、`collector-deny` 或 `collector-revoke` 中的一项。
`COLLECTOR_ID` 必须是已核对的完整 `lc-` 开头的申请 ID。命令仅访问本机配置和授权库，不发起入网。

### Linux 追加采集器常驻

Linux 设备只需安装采集端。使用独立的 `observer-lite` 系统账号和同名组，禁止交互登录。
核对没有同名现有服务、可执行文件或目录后，在已校验解压目录由管理员执行以下首装步骤。
若准备常驻，直接在此目录结构中申请，不要先使用面板命令中的前台目录再搬运凭据。

```sh
install -o root -g root -m 0755 observer-server /usr/local/bin/observer-lite
install -o root -g root -m 0644 observer-agent-lite.service /etc/systemd/system/observer-agent-lite.service
install -d -o observer-lite -g observer-lite -m 0700 /var/lib/observer-lite
systemctl daemon-reload
cd /
runuser -u observer-lite -- /usr/local/bin/observer-lite lite-join /var/lib/observer-lite SERVER_IP SERVER_NODE_ID TAILNET_ID
```

最后三个占位参数依次是服务端私网 IP、稳定节点 ID、稳定 Tailnet ID。方案 C 还必须追加
`--https DOMAIN`，使用已经验证的自有域名，不能改用 HTTP。原面板批准后再执行
`systemctl enable --now observer-agent-lite.service` 并核对 `systemctl is-active observer-agent-lite.service`
及原读取端的两次连续回执。用 `systemctl disable --now observer-agent-lite.service` 停用。
独立进程向其他接收端上报时使用自己的账号、目录和身份。Server 安装脚本不会配置此单元。向同一宿主上的本机接收端提供样本时，使用下面的面板入口。

### 接收端本机采集

按 [ADR-0072](adr/0072-local-collection-and-rebind.md)，宿主模式的私网管理员可以在「设置 → 接收端本机采集」选择 Lite 或 Full，用当前面板密码确认。原版系统客户端支持 Lite。选择 Full 需要正在运行的增强核心。仅安装了程序、核心未运行或无法读取计数时，先排查原因，服务不会自行降低采集模式。

同一接收身份最多保留一份有效的本机授权。页面受理后先显示等待首报，核对最近采集时间，再检查至少一个连续区间。本机样本由接收端进程被动读取，使用面板的上报周期。没有回环 HTTP、额外登录或分发给自己的令牌。来自网络的同节点申请仍会被拒绝。重启同一模式后继续采集。切换 Lite 与 Full 前先撤销当前授权。撤销会停止后续写入并从活动来源移除，已有数据按原保留策略留存。

## 网络概览与设置

[ADR-0056](adr/0056-private-settings-and-client.md) 对应 PRD T2、T11、T37、T40、T67、AT06、AT31。
依照 [ADR-0058](adr/0058-overview-and-local-ui.md)，登录私网面板会进入「网络概览」。首页展示 Observer 从所有已授权采集器看到的设备和链路，并按采集器保留采样时间、上报状态与通信质量。点击预览进入「全网拓扑」。没有采集器看到的设备或连接无法在图中补全。

- 同一节点的多份上报按稳定节点 ID 合并。采集覆盖率按有新鲜本机采样的节点数除以可见节点数计算。同机多个采集器只占一个节点。
- 业务方向按起点和终点去重，两个方向分别计数。监控服务本身不计入。选定路径相互矛盾时，该方向计入未知。已知路径比例只使用当前活跃的业务方向作分母。
- 设备在线、离线和未知分别统计，密钥过期另列。采集器失联只能说明接收端缺少及时上报。过期数据不再用于判断当前状态。
- 「单机概览」可切换采集器，查看它的接收回执、业务对端和路径。节点、链路及诊断页仍可选来源。返回首页时采集器选择不影响全网统计。没有全网快照会明确提示，缺少当前业务观测时显示「—」。

独立的公网只读面板不请求全网投影，继续展示获准的单机信息。指定详情的私网书签仍可直达。

「设置」中区分当前浏览器与接收端设置。

| 设置 | 适用范围 |
|---|---|
| 主题与语言 | 跟随系统、浅色、深色，简体中文或 English。只保存界面选项，禁用网站存储时只在当前页生效 |
| 刷新周期 | 5、10、15、30 或 60 秒，默认 15 秒。暂停只影响查看。手动刷新不会触发主动探测 |
| 上报周期 | 管理员可选 10、15、30 秒，默认 30 秒。新版私网 Lite、Full 在下一次实时上报获确认后采用，离线补传、移动端、旧客户端和公网不改变周期。缩短周期增加流量与存储消耗 |
| 管理员账号 | 修改账号和密码后原会话失效。可在保留当前浏览器的同时退出管理员的其他会话 |
| 只读账号 | 管理员可创建至多 16 个账号、重置密码或移除，需验证管理员当前密码。重置和移除会撤销受影响的会话。只读用户能读已授权的私网监控，无法查看待审信息、审批采集、修改账号和上报策略 |

管理员保存的是「目标周期」。可在概览的「采集状态」和采集器列表核对设备报告的「本次采样周期」。
采集器需要先收到设置，再传回采用新周期的样本。10、15、30 秒对应的最新观测有效期分别为 20、30、60 秒。
旧版、无确认或服务端刚重启时仍沿用 60 秒，面板不会把目标周期显示为已确认。

账号名长 3–32 个字符，首字符是英文字母或数字，后续还可用点、下划线和连字符。登录区分大小写，不能以大小写差异重复建号。
新密码为 12–128 个字符。账号不能绕过原有设备验证，不能获得 VPN 或网络管理权限。私网账号与公网只读入口分开。
升级前按[停服备份与回退](SYSTEMD.md#更新停止和恢复)保留私网 `web.sqlite` 的一致备份，首次打开自动升至 v2。

### 用途统计

「网络概览 → 按用途查看流量」按采集器列出最近的连续区间、收发字节、包数及有计数的方向覆盖数。只合计同一来源和同一时间区间的值。两端同时观测不会相加，缺失或过期的区间不补零。Lite 可显示方向，但没有 Full 的流量计数。

| 类型 | 包含范围 |
|---|---|
| 业务链路 | 两端均非当前接收节点的方向，可能包含主动测量 |
| 监控专用 | 连接独立接收节点的方向 |
| 混合链路 | 任一端为复用宿主的接收节点，业务和上报都可能经过该链路 |

这些分类依据观测到的端点，不检查流量内容。监控专用和混合方向均不计入纯业务统计。展开「私网上报量」可单独查看本次服务启动后最近 5 分钟内成功受理的上报请求体字节数和次数。按解压前大小计，包含成功重传，不含请求头、协议开销或本机直接采集。此计数重启清空，不从加密链路的流量中扣减。

## 如何看通信质量

概览优先展示有探测超时或通信量较大的方向。全网拓扑、节点卡片和链路详情区分采集来源。
近期收发按同一个采集器的两个连续有效核心快照计算，分开发送、接收的加密字节和包数。计数重置、跨进程和断档不作有效区间。
普通 Lite 缺乏核心计数时只能提供实际看到的状态与选路。零字节必须有连续计数证据。

全网图汇总最近一小时，详情按所选时段核对。Full 默认被动，Windows 可在「监控采集」选择低频测量，
[Linux](../deploy/full/README.md#通信和丢包)可在设备列表指定一个在线对端。Embedded 按原有授权使用 DISCO。
回显超时比例为超时数除以有效请求数，分母只含回应与已发超时。未发出、取消或不可用单列，无分母时保持未知。
RTT 的 P50、P95、P99 只用成功回应。方法与来源分开，ICMP 不绑定最后一条 VPN 路径。
抖动取同一方向、方法和路径下相邻有效 RTT 的平均绝对差。两次回应完全相同时为 0 ms，只有一次时显示「—」。
防火墙、限速和禁回显都会影响结果，不能代表某个远程桌面会话的业务丢包。

在「链路详情」的「主动延迟测量」中切换 RTT 中位数、抖动和探测丢包率，点选时间段或用方向键逐段核对样本。
所选时段不超过一小时的趋势分成 12 段，更长的分成 24 段。没有有效请求的区间留空，只有一次回应时没有抖动值。
Windows [双对端测量](adr/0068-paired-focus-and-quality.md)在本机按设备分开展示本次进程最近一小时的结果，每段 5 分钟。
带有[本机连接状态记录](adr/0074-windows-link-health.md)的 Windows 版本也可从「本机概览」和「对端连接」选择测量对端。
客户端的状态带和上下线记录只覆盖窗口可见期间的近期连接，打开这些页面不会发送探测。远端历史以面板已入库的样本为准。
面板只显示接收端已入库的数据。补传中、进程重启或查询时段不同都可能导致两边样本数量不同。

## 事件中心

登录私网面板后，在「事件中心」查看最近一小时已收到的选路变化和探测超时。按设备名、来源、类型或级别筛选。点击「仅看此方向」保留这对设备的同向记录，点击「核对详情」查看对应采集器的链路历史。反向记录由另一端独立上报。同一设备的 Full 和 Embedded 来源各自保留。

「转为中继」表示核心由直连改选中继。「恢复直连」表示从中继切回直连。首次选路、两种中继之间的切换或单次探测超时都不足以认定业务中断。密钥过期和超过上报期限按当前可见状态单列。Lite 没有核心选路事件，列表为空也可能是来源、可见范围或记录保留的限制。

只读接口 `GET /api/web/v1/events` 复用私网面板账号、采集授权和拓扑并发限制。按当前可见业务对端过滤后，每个已注册的 Full 或 Embedded 来源最多返回 100 条，超过时提示截断。界面只合并同来源、同方向、同一精确时刻和证据完全相同的记录。公网只读入口不提供此接口。参见 [ADR-0069](adr/0069-private-event-evidence.md)。

Windows 客户端仅显示本机近期连接中的切换记录，窗口为 15 分钟，每台最多 3 条。查看记录不会发起探测。两端记录范围不同，不能按条数进行核账。事件中心目前提供站内查询，尚无持续告警、静默或外部通知。

## 全网拓扑

在私网面板的主导航选择「全网拓扑」。此页使用所有已授权采集器的最新快照，不受「采集视角」选择影响。
原有的 Lite、Full 和 Embedded 无需重新注册。单击、触屏点按节点或聚焦后按 Enter 会筛选相关方向，同时打开连接卡片。
关闭卡片保留筛选。只有点击「查看详情」才进入节点页。
这里分别列出本机采集器、该节点报告的方向和其他设备对它的观测。点「本机详情」可打开相应采集器的本机视图，
点方向中的「详情」查看这份观测的历史。多个采集器同时观测同一设备时，按来源选择。
返回全图可继续查看先前的缩放与筛选。只想筛选相关方向时，按住 Shift 单击节点或聚焦后按空格。
单击箭头则只显示该方向，拖动画面不会打开详情。
可按机器名或稳定节点 ID 查找，放大后拖动查看局部。观测清单每页 8 个方向，翻页不改变图中的连线。
独立模式用「监控链路」控制专用方向，宿主模式用「宿主机链路」控制混合方向。活跃业务方向总数始终排除这两类方向。

若 A 和 B 都上报了 C，可以同时看到 A → C 和 B → C。即使 C 未安装采集器，也能作为对端出现。
箭头表示谁报告了谁，无法判断谁发起了远程桌面，也不能据此补出 C → A、C → B 或 A 与 B 之间的路径。
若某条线缺失，先清除筛选，核对源采集器是否已获批、有上报，以及它的快照中能否看到这个对端。
同名设备保留各自的稳定 ID。已授权但尚未上报的来源可以独立出现。
在 Windows Full 上可直接通过[向导或桌面客户端](../desktop/README.md#在向导或客户端配置监控)申请接入。
只作为对端出现的设备也能查看别人对它的观测。若需要查看它自身的发送方向，请完成本机接入并核对上报时间。

同一方向的多份报告共用一条箭头，分别列出采集模式、活动、路径和时间。多份有效路径不同时标为
「多来源路径不同」。点击某份报告打开该采集器的历史。不同采集器的流量不会相加。
暂停刷新后，过期的观测仍可用于定位设备，当前路径和活动结论按各自期限失效。撤销后下次成功读取会移除该来源。
该功能只读，未接入公网只读面板。详见 [ADR-0050](adr/0050-private-network-topology.md)。

## 链路拓扑和方向矩阵

在「单机概览」点「活跃链路」，或从主导航进入「链路视图」。同一台 Lite 可以同时看到多个对端。
「链路拓扑」从本机指向每个可见对端。实线表示有新鲜的选定路径，虚线表示缺少当前路径证据。
「方向矩阵」每行列出一个对端，单独标明两个方向。只有本机上报时，反向一律显示「未观测」。
「仅对端」表示此服务尚未收到该设备独立的本机上报，无法由此判断它是否安装了采集器。

默认优先显示活跃业务方向，每页最多 6 条。按名称、稳定 ID、地址或状态搜索时，默认会同时
查找空闲和活动未知的设备。手动选定活动类别后，搜索只在该类别中进行。选择「全部业务」
或「清除筛选」查看完整列表。「近 30 秒有路径观测」按当前路径的证据时间筛选。
监控链路单列。点对端进入详情和历史，返回时保留筛选条件。页面不会发起对端探测。

升级 Server 后，原有 Lite 可以继续采集。要在命令行核对结果，请使用新版 Windows 程序，
以原用户执行以下只读命令。默认仅输出业务和监控方向数、活动与路径汇总。加 `--list`
才显示设备名称和 ID，请勿将详细清单转发或贴入公开日志。详见 [ADR-0015](adr/0015-lite-link-views.md)。

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\observer-lite.exe lite-links $dir
.\observer-lite.exe lite-links $dir --list
```

## 单向路径历史

升级前阅读 [Linux 安装与恢复](SYSTEMD.md#更新停止和恢复)。Server 首次打开旧监控库时备份并迁移，
原有配对和账户保留，重启会使浏览器会话失效。旧版常驻 Lite 可继续采集。历史从新入库的样本开始，
无法用升级前的单张快照或回执补齐。通常第二次连续采样后才有第一段时长。

在「节点列表」选择可见对端，在「路径历史」查看采集端到该节点的单向记录。Observer Server
属于监控链路。可选最近 24 小时、最近 7 天，或最近 365 天内按 UTC 小时对齐的区间。
日期输入和展示采用浏览器时区。图表可选逐小时或所选窗口末尾一小时逐分钟，
点击柱形或使用左右方向键查看时段。切换记录按新到旧列出，时间范围由相邻的两次采样确定。
从首次观察到中继至重新观察到直连的时长为估算值。中间有缺口时不推断恢复时间。

覆盖率按可连续观测时长除以所选窗口长度计算。活跃路径已知比例按路径已知的活跃时长除以全部活跃时长
计算。直连时间占比的分母仅含路径已知的活跃时长。空闲、未知和观测缺口分列。Lite 无法确认
DERP 独占或混合路径，也无法根据选定路径推算实际流量。数据不足时显示横线。

需要从命令行核对时，在新版套件目录用原 Windows 账户运行以下只读命令。默认查看监控链路，
也可追加当前可见的对端节点 ID。客户端沿用已绑定的通路和独立读取凭据，只输出时间和汇总值。

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\observer-lite.exe lite-history $dir
.\observer-lite.exe lite-history $dir --week
$end = [DateTime]::UtcNow.Date
.\observer-lite.exe lite-history $dir --range $end.AddDays(-14).ToString('yyyy-MM-ddTHH:mm:ssZ') $end.ToString('yyyy-MM-ddTHH:mm:ssZ')
```

`Samples` 表示有效样本数，`covered` 为连续观测时长，`known active` 为路径已知的活跃时长。
`excluded` 统计因时间异常或采样记录过大被隔离的帧，`limited` 提示查询达到上限或部分汇总缺失。
超过保留时间的原始数据、缺口和对端离开可见范围都可能影响可查结果。

## 基础诊断和自检

依据 [ADR-0017](adr/0017-lite-diagnostics.md)、[ADR-0018](adr/0018-history-rollups.md)。
从源码目录执行 `go run ./cmd/observer-cli doctor --json`，仅汇总当前本机官方客户端状态。
命令不读取 Observer 凭据。无客户端、无法读取、需要登录、地址缺失会返回非零退出码。
本机就绪只说明能读取当前配置，不保证与服务端连通。

在套件目录中运行以下命令。第一条使用已配对的本地配置，验证固定的 Tailnet 身份和通路，
不会发送账户或采集凭据。新加入的只写 Lite 也可以自检，使用匿名质询确认服务端。
第二条仅限已配对的 Windows 读取端，沿用独立读取凭据，可在最后追加 `--source AGENT_ID`。

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\observer-lite.exe doctor $dir
.\observer-lite.exe lite-diagnostics $dir
```

仅方案 C 可追加 `doctor` 的 `--browser-dns` 参数。该操作向系统解析器查询已配置的证书域名。
若无结果，核对 Split DNS 和仅针对该域名的 Rebinding 例外。遇到 FakeIP 时核对该域名的
FakeIP Filter。地址族或预期节点不符时先核对路由与绑定，证书报错时核对主机名、时钟及完整信任链。
系统解析器与浏览器可能不同。SDK 仍直拨已经绑定的 IP，域名用于 Host 与 TLS 身份校验。

面板「基础诊断」按当前采集视角展示证据。R15 表示新鲜快照明确报告节点密钥过期。
单向历史在窗口内至少两次确认从直连转为中继时展示 R02。可展开查看时间、缺失证据、
置信度和核对建议。无法据此确定 NAT 故障、真实丢包、MTU、业务可达性或跨机时钟偏差。
证据过期后不继续展示为当前结论。启动不依赖 Manager，诊断不会调整 VPN。

## 方案 A 首次自动配对

仅对尚未绑定的两端执行一次。已完成配对时直接进入下方的启动验证。
使用 Talus Connect 0.5.0 或更高版本、Windows 上的 Node.js 24 和完整的同版解压包。
Linux 已按上文安装，尚未启动。程序默认使用当前用户的
`%LOCALAPPDATA%\TailnetObserverLite`，可用 `-ProfileDir` 指定新目录。

1. 在 Talus 核对服务器编号、名称和已信任的 SSH 主机密钥。使用已获得授权的 root SSH 连接，
   需开启插件本机 Exec，具备目标服务器的 `servers:read`、`servers:terminal` 权限。
   SSH 终端和 Windows 本机均须可信且无额外录制。专用适配器检查 Linux 程序的摘要、
   属主和目录权限，通过 `setpriv` 切换到专用服务账号，只执行固定的初始化命令。
2. 在已核验的解压目录中打开 PowerShell。以下参数均为示例，请替换成已核对的值。

   ```powershell
   $pair = @{
       PluginDir = 'C:\path\to\talus-connect'
       ServerId = 1
       ServerName = 'example-server'
   }
   .\start-lite-auto.ps1 @pair -CheckOnly
   .\start-lite-auto.ps1 @pair
   ```

3. 第一条脚本命令只检查本地条件。第二条自动交换配对消息。宿主模式使用已登录的系统节点。
   独立模式首次入网会在系统浏览器打开 Tailscale 官方授权页。核对并批准同一 Tailnet 中的 `observer-server`。若需管理员批准，
   等待设备审批完成。已完成独立入网、仅需续接配对的节点可能无需再次登录。
4. 成功退出后再按下文启动服务。自动配对不会启用服务或登记登录任务。终端权限、摘要、
   主机身份或保存回执校验失败时停止。若本地已保存但远端结果不明确，请先核对双方状态。
   不要重新执行、替换凭据、关闭校验或将配对内容发给他人。

## 双终端首次绑定

未使用 Talus 或选择方案 C 时，可在未配对的设备上使用以下方式。不需要重复执行两种流程。

在两个可信、无录制的交互终端中操作。两端各有 20 分钟时限，首次入网授权最多等待 10 分钟。
不要重定向输入输出。配对消息包含设备标识和公钥材料，仅在两个终端之间传递。
不要把配对消息、登录链接、日志原文、私钥或配对目录发到聊天、工单或仓库。

1. 在 Linux 管理终端中启动初始化，等待输入。

   ```sh
   runuser -u observer-server -- /usr/local/bin/observer-server server-init /var/lib/observer-server
   ```

2. 在日常使用的 Windows 用户下开始配对。让程序在已有的父目录下创建专用目录，
   请勿手工预建、使用共享盘、映射盘或目录链接。

   ```powershell
   $dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
   .\observer-lite.exe lite-init $dir
   ```

3. 将 Windows 输出的 `TOP1W.` 整行粘贴到 Linux 正在等待的程序中。宿主模式跳到第 4 步。独立模式首次入网时，
   在受信任的浏览器中打开 Linux 终端显示的官方授权地址，选择与 Windows 相同的 Tailnet，
   核对并授权独立的 `observer-server` 设备。如需设备审批，等待管理员批准该设备。
4. 把 Linux 输出的 `TOP1L.` 整行连同空格后的校验值粘贴回 Windows。Windows 验证对端后，
   用当前用户的 DPAPI 分别加密写入和读取凭据。把保存成功后输出的 `TOP1OK.` 整行粘贴回 Linux。
   Linux 收到有效回执并复核对端后才写入配置，配置中只存两份令牌的摘要。
5. 等待两端成功退出。Windows 可用 `.\observer-lite.exe lite-check $dir` 离线验证目录与凭据。
   此检查不访问网络。日常启动不再执行初始化。

若中断时 Linux 已有完整的 `enrolled-node` 及配套专用身份，且尚无配置或数据库，
可重试初始化，重新交换本轮消息。Windows 已有配置时使用新目录。若只有不完整的节点状态，
应由管理员核实设备归属和授权情况后处理，程序不会接管未知身份、覆盖配置或清除历史状态。

## 启动并验证

Linux 在初始化进程退出后启动。状态根目录为 `/var/lib/observer-server`。独立模式的身份和 SQLite 沿用根目录，宿主模式的配对和 SQLite 存在 `host/` 子目录。系统服务停止时不会注销节点。详情见[接收端身份与模式切换](SERVER-MODES.md)。

```sh
systemctl start observer-server.service
systemctl is-active observer-server.service
```

Windows 在前台启动采集。程序立即读取一次，之后默认每 30 秒采集一次。兼容版本可在私网收到[上报周期](#网络概览与设置)。按 Ctrl+C 停止。
以下命令使用默认配对目录。若配对时指定了其他目录，请在启动、读回和登记登录任务时
将 `$dir` 设为当时使用的同一个绝对路径。

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\observer-lite.exe lite-run $dir
```

见到 `Lite snapshot acknowledged` 后，从同一用户的第二个 PowerShell 窗口在解压目录读回。
间隔约 40 秒再查一次，核对采样时间和接收时间是否前进。

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\observer-lite.exe lite-status $dir
Start-Sleep -Seconds 40
.\observer-lite.exe lite-status $dir
```

- `Captured` 是原始采样时间，`received` 是当前快照首次被服务端接收的时间，均为 UTC。
  `peers` 为快照中的对端数量。缓存状态对应采样当时。读到旧快照不能证明 VPN 当前状态。
- `Peers at capture` 只汇总对端的名称覆盖数、在线、离线、状态未知及标记密钥过期的数量，
  不含采集端本机。仅汇总已知的过期标记。旧快照缺少信息时不能据此断言没有密钥过期。
- 如需验证重启，在维护窗口暂停 Lite，记下最后一次读回的两个时间。在 Linux 执行
  `systemctl restart observer-server.service`，待服务就绪后、重启 Lite 前再次读回。
  两个时间应保持一致。随后恢复 Lite，核实新快照再次推进。
- 如需验证补传，在维护窗口仅停止 Observer Server，保持两端 Tailscale 运行。等 Lite 采集
  至少两轮，看到延迟提示后重启服务。观察回执恢复和新快照推进。当前接口只返回最新快照，
  不能用它证明每个中间批次均成功写入。

## 可选自启

首次读写成功后，可在 Linux 执行 `systemctl enable observer-server.service`。
Windows 可选择当前用户登录时启动。先停止手动运行的实例，保留已校验的程序目录和配置路径。

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\register-lite-task.ps1 -ProfileDir $dir -CheckOnly
.\register-lite-task.ps1 -ProfileDir $dir
```

第一行仅检查本地路径、程序摘要和用户配对凭据。第二行显式登记计划任务
`Tailnet Observer Lite`，从下次登录开始运行，不覆盖同名任务。任务采用当前用户的有限权限，
失败后每分钟重试一次，最多三次。停止并取消登录启动可在任务计划程序中停止和禁用该任务。
注销用户后不保证持续采集。每个配置目录只允许一个写入进程，读回可独立执行。

## 离线与异常处理

- `profile.dpapi` 与当前 Windows 用户、角色和目录绑定。`pending.sqlite` 保存无凭据的快照，
  依赖专用目录的访问控制，数据库自身未加密。禁止上传或跨用户复制整个目录。
- 网络暂时不可用时，保留待发批次，按入队顺序退避重试。重启后沿用原幂等键和采样时间。
  收到匹配回执才确认投递。默认保留 24 小时，批次 JSON 总量最多 64 MiB，另需 SQLite 开销。
  达到限制时淘汰过期或最早的批次。缓存状态 `buffering` 表示有积压，
  `degraded_dropped` 表示出现采样缺口或丢弃。采集失败不判定为 VPN 离线。
- 鉴权失败、绑定冲突或其他不可重试的请求错误会暂停投递。先核对两端版本、节点、时间、
  权限和证书，再重启 Lite。重新绑定目标时使用新凭据、专用状态和空队列，不迁移旧队列。
  同一服务的升级和恢复见 [Linux 安装与恢复](SYSTEMD.md)。

## 可选方案 C

**申请证书前请确认自有域名和 SAN 可能永久出现在公开的证书透明度（CT）日志中。**
准备系统信任的公共 CA 证书，在所选模式的专用状态目录放置 `fullchain.pem` 和 `privkey.pem`（宿主模式用受保护的 `host/` 子目录），
由服务账号持有，使用普通文件和 `0600` 权限。不要设置 `SSL_CERT_FILE` 或 `SSL_CERT_DIR`。
两端的初始化命令均在目录参数后追加相同的 `--https DOMAIN`，将 DOMAIN 替换为自有小写域名。
若要固定使用 Tailnet IPv6，两端都在最后追加 `--ipv6`。日常启动沿用已保存绑定。

拨号仅走已核实的私有地址和 TCP 8080，保留原始域名的 Host、SNI 和证书验证。
证书到期、域名或链不匹配时停止连接，无 HTTP 降级或公网回退。证书更新后重启服务并重新验证。
