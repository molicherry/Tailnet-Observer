# Linux 接收端身份与模式切换

适用 [PRD](../PRD.md) D06、T35、T39、T40、T53、T54、T73、T75、T76、AT01、AT13、AT23、AT24 和 [ADR-0070](adr/0070-host-server.md)。这里的模式决定 **Observer Server** 以哪个节点接收请求。Windows Lite 和 Full 采集器沿用本机的 VPN 身份。切换接收端不会安装、升级或卸载任何 VPN 客户端。

| 场景 | 选择 | 对 Tailnet 的影响 |
| --- | --- | --- |
| 原生 Linux，已有兼容的系统 Tailscale 或 Linux Full | `host` | 使用宿主机已有的节点和地址，无需为接收端再次登录 |
| 默认合装的 Linux Full 已准备但未登录 | `host` | 先在主机启动 Full 并登录一次。未就绪时终止配对，防止重复入网 |
| 仅需要接收端或需要单独的设备策略、身份与故障域 | `standalone` | 用内嵌 tsnet 单独入网。宿主机也登录时有两个真实节点 |
| 首次原生安装未指定模式 | `auto` | 优先检查宿主机。没有系统客户端、服务、状态、套接字或网卡迹象时可选独立模式 |
| 已有安装升级或正常重启 | 原有选择 | 不重新探测选择，不替换身份。旧版配置默认仍是独立模式 |
| [Docker 合装](../deploy/docker/README.md) | `host` | 只共享该组合内 Full 的节点，不挂容器外的 VPN 套接字 |
| 独立 Docker 或可选公网 Origin | `standalone` | 不挂宿主套接字。启用 Origin 需要另行授权和配置 |

`auto` 只用于初始化。已发现宿主服务或网卡但无法安全使用时，先排查问题或明确选择独立模式。未完成的独立入网按原身份续接。要避免在系统守护进程暂时停止时误选独立模式，可明确指定 `--mode host`。

按 [ADR-0071](adr/0071-server-full-install.md)，默认[合装](SYSTEMD.md)只在全新的原生 x86_64 上准备 Full。已有独立接收端时，管理员可在私网设置选择加装。安装本身保留接收端的独立身份和当前连接。下列检查、配对、切换完成后才会复用 Full 的节点。两个节点登录相同账号不会自动合并，切勿复制状态文件。

## 1. 检查环境

先按[安装说明](SYSTEMD.md)核验并安装新版 Linux 二进制。已有安装先做一致备份，升级后让原模式正常启动。下面的命令在可信 Linux 管理终端执行。目录使用默认值，全程以专用非 root 账号运行接收端程序。不要把 `host/` 子目录直接作为命令的状态根目录。

```sh
bin=/usr/local/bin/observer-server
state=/var/lib/observer-server
runuser -u observer-server -- "$bin" server-mode "$state" status
```

- `selected` 是已选择的配置，`pending` 是下次重启的目标，`failed` 是上一次尚未完成或失败的切换。`configured` 只表示该模式的配置可读取，不能证明服务正在运行。首次使用时会显示 `selected=none`，两边都是 `not-paired`，先完成首次配对。
- 在**尚未运行宿主模式**时，可执行下列检查。它会短暂绑定精确地址的 TCP 8080 后关闭，不处理连接，不变更 VPN。方案 C 的 IPv6 可追加 `--ipv6`。

```sh
runuser -u observer-server -- "$bin" server-mode "$state" check
```

宿主检查要求官方控制面、已登录且运行的内核模式、未过期的节点密钥、允许入站和可访问的本机 LocalAPI。固定入口为受保护的 `/run/tailscale/tailscaled.sock`。服务账号须可读自己的状态、偏好及 WhoIs，无需加入管理组或成为 VPN 操作员。要求 `tailscale0` 已启用且配置所选的单主机地址，内核允许非特权套接字绑定并读回网卡。地址、网卡和端口均固定，不支持通配监听、回环代理、共享节点或子网转发地址冒充来访者。

如果显示 `network=requires-paired-reader`，旧版宿主未报告稳定网络 ID。接收端仍需与支持稳定网络 ID 的 Windows 配对读取端可信配对。后续会持续使用本机网络映射复核该读取节点的 ID 与原分配地址。读取端可以离线，但从映射移除、密钥过期、被共享或地址改变都会阻止认证。显式网络 ID 冲突必须处理，不能手填网络名称代替。已使用完整网络 ID 配对的宿主不能静默退回旧版校验。

## 2. 准备所需身份

首次安装只运行一种初始化。已有实例仅在目标模式尚未配对时需要本步骤，原模式可继续服务。以下以准备宿主模式为例。

```sh
runuser -u observer-server -- "$bin" server-init "$state" --mode host
```

改为 `--mode standalone` 可准备独立节点。首次自动选择可省略 `--mode`。按[双终端首次绑定](PRIVATE-RUNTIME.md#双终端首次绑定)使用新的 Windows Lite 目录。已有配对读取端需要保留原目录时，请用下文的 `lite-rebind … pair` 代替 `lite-init`。宿主模式无须额外 Tailscale 登录，但仍要完成 Observer 读写配对。首次使用独立身份需在官方页面批准该设备。自动配对工具只用于它支持的全新未配对场景。不要向已有服务反复提交原配对请求。

两种模式都支持默认的 A 和可选的 C。需要 C 时，在对应模式的状态目录预置符合[方案 C 要求](PRIVATE-RUNTIME.md)的证书和私钥。宿主模式可预先创建 `$state/host`，归专用账号所有且权限为 0700。初始化的模式参数之后追加 `--https DOMAIN`，必要时再追加 `--ipv6`。两端的域名与地址族必须一致。切换时不会自动拷贝证书，C 失败不会降级成 HTTP。

首个配对成功后使用 `systemctl start observer-server.service`。准备第二套配置只会留下该套独立数据，需按下一步显式申请切换。

## 3. 切换并核对

先核对目标身份的 ACL 和 TCP 8080、直连路径与管理通道。切换将使面板会话失效，可能改变接收端地址及稳定节点 ID。为每个采集器保留原目标的配置和待发队列，安排重新接入窗口。即使 URL 相同也不得沿用另一身份的令牌。使用 `--origins` 的实例须先单独安排关闭公网入口，宿主模式不接入 Origin。

```sh
runuser -u observer-server -- "$bin" server-mode "$state" switch host
runuser -u observer-server -- "$bin" server-mode "$state" status
```

确认 `pending=host` 后才能重启。重启前如需取消，可执行 `runuser -u observer-server -- "$bin" server-mode "$state" cancel`。切换时只重启接收端。

```sh
systemctl restart observer-server.service
systemctl is-active observer-server.service
runuser -u observer-server -- "$bin" server-mode "$state" status
```

- `systemctl restart` 返回时程序可能仍在启动。等待 `selected=host pending=none failed=none`，再用新配置核对 `lite-web`、`lite-status`、面板「设置 → 接收端身份」与最新数据时间。首次访问需要单独创建面板账户。按[多采集器接入](PRIVATE-RUNTIME.md#多采集器接入)重新批准上报，并核对两次连续采样及历史。
- 目标启动检查未通过时，进程尝试恢复上次选择，`failed` 保留该目标。切换中途崩溃时，下次启动沿用上次提交的模式。即使服务为 active 也要核对实际选中的模式。两边均无法启动时应先检查监听冲突、原配置、账户权限和网络，勿删除状态或反复登录。
- 运行中失去宿主身份或网卡时，接收端会拒绝未验证请求并停止监听。systemd 可重试同一身份。恢复后若已达启动频率上限，排查原因后再重置失败状态并启动。不会自动登录另一身份。
- 切回已配对的独立模式时使用下列命令。确认 `selected=standalone pending=none failed=none` 后切回对应的面板和采集配置，不重新配对。

```sh
runuser -u observer-server -- "$bin" server-mode "$state" switch standalone
systemctl restart observer-server.service
runuser -u observer-server -- "$bin" server-mode "$state" status
```

## 4. 保持原客户端目录并更换接收端

按 [ADR-0072](adr/0072-local-collection-and-rebind.md)，限定同一 Tailnet、同一本地节点与采集角色。先备份客户端的整个私有目录和原服务端状态。升级有此功能的**两端**后再操作。每个客户端保留一个上次选择用于直接切回。原服务端的身份、授权和队列可用性决定能否切回。

### 配对读取端

仅用于已通过双端配对的 Windows Lite。新接收身份尚未配对时，在第 2 步执行 `server-init` 的同时，在原 Windows 用户的私密终端运行下面的命令。`$dir` 使用平时 `lite-run` 的绝对目录。按提示完成一次新的双端配对，勿把配对内容写入脚本、聊天或日志。方案 C 在 `pair` 后添加 `--https DOMAIN`，按需加 `--ipv6`。

```powershell
.\observer-lite.exe lite-rebind $dir status
.\observer-lite.exe lite-rebind $dir pair
```

原采集可持续到切换窗口。按第 3 步启动并核对新目标后，暂停 Windows 的采集任务，保留系统 VPN。在同一终端逐条执行，任何一步报错都先查状态。新目标必须通过读取权限和实际注册验证。

```powershell
.\observer-lite.exe lite-rebind $dir apply
.\observer-lite.exe lite-rebind $dir status
```

按原路径恢复采集。等到首报后再运行 `.\observer-lite.exe lite-status $dir`。仅确认注册时尚无样本，立即查询可能返回没有快照。打开 `lite-web` 显示的面板，按新身份完成管理员建号，确认连续两批数据。使用不同目录已配对的目标时，继续使用该目录及对应计划任务，避免再次配对。

### 追加的 Lite 和 Full

1. 在新面板的「采集器 → 添加采集器 → 切换接收端」选择平台和角色。可分别下载申请、应用和回退命令。按原客户端的安装路径和**原配置目录**核对示例，使用原运行账号。下表的 `DIR` 均为该目录。Full 把 `lite-rebind` 换为 `full-rebind` 并使用对应 Full 程序。
2. 执行申请，核对新面板的请求、设备、采集器 ID 和角色后批准。原目标保持选中。若申请回执丢失，先看 `status`，已暂存的申请可用 `apply` 重新联系新目标。
3. 只暂停采集进程，等待退出，执行应用命令。应用前还要重新核验本机和目标的实时身份、批准状态与实际注册回执。检查通过后才替换本机的选择记录。用原目录启动采集，核对新面板的首报和下一个区间。不要沿用旧目标的公网备用或测量参数。

| 操作 | 命令参数 |
|---|---|
| 查看选择指纹、是否原目录、是否配对读取端、待处理与可回退状态 | `lite-rebind DIR status` |
| 仅追加采集器申请 | `lite-rebind DIR stage SERVER_IP SERVER_NODE_ID TAILNET_ID [--https DOMAIN]` |
| 已获准，暂停采集后应用 | `lite-rebind DIR apply` |
| 放弃尚未应用的候选 | `lite-rebind DIR cancel` |
| 原接收端已恢复，暂停采集后切回 | `lite-rebind DIR rollback` |

### Windows Full 桌面

仅在使用客户端时同步的设备，暂停同步后在「监控同步 → 同步设置 → 手动填写服务器地址」填写新目标并申请。旧版入口为「监控采集 → 配置监控」。启用开机同步的设备请先按[同步说明](../desktop/README.md#监控同步)核对原授权和设置。新目标确认注册后才替换已有选择。若要切回，恢复原服务后再次输入原地址，不勾选「重新申请」。核对首报并确认该目标的自动采集偏好。桌面配置由客户端管理，勿用 CLI 直接修改它的内部目录。

### 失败和回退

- 若服务端启动失败并自动恢复原身份，先核对 `server-mode … status`，保持原客户端选择。若需放弃候选，执行 `cancel` 并在新面板拒绝申请或撤销未用授权。取消本机选择不会撤销服务端授权。
- 如果申请待批、超时、被拒、目标身份不符或注册失败，不会自动使用其他目标。先查 `status` 再按当前选择恢复采集。若应用时进程中断，重启后也先查已落盘的选择，勿手工编辑 `receiver-bindings`。
- 已应用后要回退，先使原服务端恢复可用，再暂停对应采集，在没有待处理候选时执行 `rollback` 并复核，最后恢复原任务。原授权失效时需先处理授权问题。禁止由 HTTPS 自动降到 HTTP。显式切回先前已验证的私网 HTTP 需要重新核验原目标。
- 旧凭据、未发数据与采样状态留在原配置下，只在重新选择该目标后使用，并受原有保留期限约束。新的绑定另建配置和队列。不要把子目录当作新的运行根目录，也不要用无法识别选择记录的旧程序启动整个目录。

## 5. 数据和节点

独立模式沿用根目录内的 `config.json`、`tsnet/` 和数据库。宿主模式仅在 `host/` 内保存自身配置和数据库，宿主 VPN 的密钥仍归系统守护进程。根目录中的 `server-mode` 是原子提交的选择记录。备份、恢复时保留整个状态目录和权限。不得手改选择文件、拼接不同模式的数据或让旧二进制忽略选择文件启动。旧程序回退应使用匹配的升级前独立模式备份。

宿主模式不为接收端再建 VPN 节点。要观察该节点，从私网面板「设置 → 接收端本机采集」授权一次。原版系统客户端选 Lite，增强核心可选 Full。无需向自己发注册请求。切换接收端时，本机采集授权只在其所属配置内生效。切到宿主模式后，保留的独立节点仍可能显示为离线设备。为保留切回能力，程序不会注销或删除它。切回独立模式也不会让宿主 VPN 下线。

两种身份的历史、账户和批准记录分开保留，切回原身份后可查原历史。新的面板只展示新身份下获准的采集。拓扑按实际稳定 ID 合并，接收端与宿主共用的方向按混合流量单列。详见[用途统计](PRIVATE-RUNTIME.md#用途统计)。

有关首次选择、混合流量、双向切换和失败恢复的实测方法与覆盖范围，见[接收端回归](TESTING.md#linux-接收端复用与切换)。
