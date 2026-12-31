# Linux Full 开发验证包

依据仓库 PRD v1.4 的 D02、D04、T18–T27、T30、T35、T40、T42、T54、T66–T68、T78、AT01–AT06、AT12 与 ADR-0021、ADR-0022、ADR-0056、ADR-0057。
本包是 Tailnet Observer 的开发构建。它使用修改过的 Tailscale 开源核心和独立的 Observer 客户端。
仅在可恢复的 Linux x86_64 测试机验证。已在隔离环境验证 systemd 新装、内核 TUN、普通用户读状态和模拟故障回退。同机保留身份的真实入网迁移、业务互通与性能仍需独立验收。
不含服务端升级、登录凭据、域名、可复用的节点身份或公网回退。

ARM64 BusyBox 设备使用[离线安装说明](busybox/README.md)准备程序。需要接管已有 VPN、开机恢复或采集上报时，参阅[管理包说明](busybox/BUSYBOX.md)。
只有在独立控制台和恢复条件具备时才开始试用。请勿在这类设备上运行本页的 systemd 安装或迁移步骤。

## 验证来源

从可信构建机取得 ZIP 整体 SHA-256，核对后在全新目录解压。执行 `sha256sum -c SHA256SUMS`。
包内摘要只能检测损坏，不能证明发布者身份。`BUILD.txt` 包含上游 commit、补丁摘要和构建依赖。
打包后的 `licenses/LICENSE` 和 `licenses/NOTICE` 对应主项目的 MIT 许可证与版权声明。Go 和 Tailscale 的许可与声明在同一目录中单独保留。本包仅供私有开发验证，重新分发前需完成发布许可与签名核对。

## 先选安装方式

| 本机情况 | 第一步 |
|---|---|
| 全新 Linux x86_64 主机，使用 systemd | 依下文执行 `sh ./setup.sh check`。无需先装官方客户端 |
| 已有正在运行的标准原版 | 先阅读[迁移与回退](MIGRATION.md)，在原版保持运行时执行 `sh ./setup.sh check` |
| 已登录的系统 Full，且为独立安装或迁移已确认 | 使用[独立签名的试用升级](#试用升级)。原地保留配置、身份、队列、恢复材料和旧程序 |
| 存在其他配置、未完成的迁移或遗留目录 | 保留原样，先核对现有服务和恢复记录。不要覆盖目录 |
| 独立容器 | 使用[隔离 Docker 验证](#隔离-docker-验证)，不执行宿主准备脚本 |

本包基于 Linux 核心 1.106.6。请先确保接收端支持 `full-linux-2`。迁移要求原版不高于该版本且满足服务和状态要求。
标准同版文件存储可显式试用保留身份。无法通过保留预检时，只能维持原状或单独选择兼容的重新登录路径。
新装与迁移使用相同的 `Tailnet Observer`、核心、命令行和监控入口。新机没有可用的本地身份，需在官方页面登录。
迁移保留原程序、原身份文件和恢复记录，确认后只运行 Full。不要同时启动两个核心。

## 新测试机使用 systemd

准备内核 TUN、systemd、GNU coreutils、iproute2、procps、getent、useradd、CA 根证书、适用的防火墙工具和独立救援控制台。
在本机 root 终端进入已下载且已核验 ZIP 整体摘要的目录。以下示例使用 unzip，保留文件权限。
确保先解压到一个全新的 root 私有目录，不要在已有安装目录中操作。

```sh
kit=$(mktemp -d) &&
unzip -q observer-full-linux-amd64.zip -d "$kit" &&
cd "$kit" &&
sh ./setup.sh check
```

`check` 是默认动作。它核对程序清单、主机、系统服务、安装目录和账号冲突，不写入主机配置。
若提示已有客户端，保留其服务和状态，不要卸载或删除目录来通过检查。

选择首次安装时，在同一个解压目录执行以下命令。

```sh
sh ./setup.sh prepare
```

`prepare` 会重新检查，按固定清单将程序放入 `/opt/observer-full`，准备仅 root 可读的
`/var/lib/observer-tailscaled` 和专用账号 `observer-full` 的 `/var/lib/observer-agent-full`。
它写入核心及采集器的两个 systemd 单元，重新读取单元并核对服务均已加载、未运行且未启用自启。
不会替换原版、启动服务、加入网络、注册采集器或设置开机启动。若中断，请按提示核实执行到哪一步。
已创建的程序、状态目录、账号和单元会保留，不自动清理或覆盖。

准备成功后，在维护窗口用独立控制台单独启动 VPN。此时系统网络可能发生变化。

```sh
cd /opt/observer-full
systemctl start observer-tailscaled.service
tailnet-observer login
```

在官方页面完成登录和审批。不要把认证链接、授权码或状态文件复制到工单、终端历史或 CI。

## 试用升级

仅限 Linux amd64、systemd、已登录的独立 Full，或已确认迁移且原版保持停用的 Full。
先保有独立控制台、可恢复快照和维护窗口，核实接收端能接受新版本。在本机控制台记录业务基线，
冻结本次试用以外的安装、服务、采集和网络配置操作。升级会中断 VPN，试用期间暂停采集。
容器、其他状态后端、未确认迁移和自定义单元不走此流程。通常两套清单的 systemd 文件应完全一致。
唯一支持的单元差异是已核实的 22a 原始 24 项清单升级至完整的 26 项布局，采集单元只增加
`NotifyAccess=main`。启动方式、权限、服务路径和其他单元不变。其他 1.106.4 包不能仅凭版本号采用此路径。

1. 通过独立可信来源取得管理员固定的 Linux 更新公钥、已核对的候选包，以及只对应新旧两份 `SHA256SUMS` 的 `UPDATE.json` 与原始 64 字节 `UPDATE.json.sig`。公钥 (Ed25519 PKIX PEM) 放在 `/etc/tailnet-observer/linux-update.pub`，不要信任候选包自带的公钥。未取得配对签名时保留现有安装。
2. 先从独立可信来源核对 ZIP 摘要。在全新的 root 专用目录（如 `/opt/observer-candidate`，权限 0700）解压，把两份授权文件放到与 `setup.sh` 相同的目录。各级父目录仅限 root 可写，勿使用共享临时目录。进入该目录执行 `sh ./setup.sh check-update`。通过后在独立控制台运行 `sh ./setup.sh prepare-update`。第二步准备独立副本、事务、恢复单元模板并重载 systemd，不切换服务。22a 还会在系统单元目录保留 `.observer-full-update-RUN_ID.agent`。它与原采集单元成对保留，不要启动、替换或移除。
3. 以下 `RUN_ID` 替换成刚才输出的 32 位事务编号。核对计时器确实处于 enabled 与 active。未通过时不要开始。已准备的事务也可显式取消。

```sh
id=RUN_ID
op="/opt/observer-full-updates/$id/operator"
timer="observer-full-update@$id.timer"
systemctl enable --now "$timer"
systemctl is-enabled "$timer" && systemctl is-active "$timer"
"$op" update status
```

4. 基线无误后，单独执行 `"$op" update begin "$id" --recovery-console --baseline-verified`。它会在暂停前后分别保留状态，交换程序目录，核实身份、服务、地址和策略。22a 路径在停稳后先原子交换采集单元并重载，再原子交换程序目录。失败回退按相反顺序处理。15 分钟从准备好首份备份后开始，按输出的 UTC 截止时间和本次开机时钟共同限制。恢复程序与两套程序独立。
5. 在独立控制台检查常用业务、双向连接和名称解析。只有都正常才运行 `"$op" update confirm "$id" --business-verified`，按原状态恢复采集并核对首报。主动回退用 `"$op" update rollback "$id" --recovery-console`。不要一起执行。未确认重启、进程中断或超时由独立定时器检查并恢复。只恢复原程序，不用旧备份覆盖当前身份。
6. 再运行 `"$op" update status`。只有 `committed`、`restored`、`aborted` 为终态，核实业务后才可 `systemctl disable --now "$timer"`。保留整个更新目录和原迁移记录。`console-required` 时停止操作，通过独立控制台核实当前服务与备份，不要反复启动或删除文件。

## 打开客户端

普通用户可在系统应用列表启动 Tailnet Observer，或执行 `tailnet-observer desktop`。
需要 Python 3、PyGObject、GTK 3 和正在运行的系统 D-Bus。修改设置时由本机 `pkexec` 单独授权。
`tailnet-observer tray` 尝试只在托盘中打开。支持传统状态图标的桌面可右键连接、断开、登录、退出登录，
或打开设备、网络和监控页。托盘不可用时保留普通窗口。关闭窗口或退出图形界面不停止后台 VPN。
「连接」页的「登录桌面后启动托盘」默认关闭。用户确认后仅在自己的 XDG 配置目录中添加
`autostart/tailnet-observer-tray.desktop`。关闭时仅移除内容未改变的该启动项，同名文件、链接或权限异常时保留现场。

未登录、无既有节点或账号时可在「连接」页点「使用入网密钥」。命令行使用 `sudo tailnet-observer login-key`，在本机终端无回显提示中输入专属的 Tailscale Auth Key。请勿追加参数、重定向输入或通过环境文件传入。显示已提交后，等待设备审批并核对真实连接状态。已有身份仍按原流程重连或使用浏览器登录。Docker 核心用 [Compose 命令](../docker/README.md#默认合装)。见 [ADR-0087](../../docs/adr/0087-local-auth-key.md)。
没有 GTK 的服务器无需安装图形依赖，直接使用以下本地接口。

按 [ADR-0080](../../docs/adr/0080-observer-versions.md) 与 [ADR-0081](../../docs/adr/0081-observed-relays.md)，
连接和监控页可核对本机 Observer 版本及服务端回执。配套的 `observer-agent-full.service` 使用 `NotifyAccess=main`。
试用升级前后系统服务单元必须保持一致。仅在当前服务的主进程有最近 90 秒的有效回执时显示接收端版本。
开发版支持在首页或以普通用户执行 `tailnet-observer status` 查看[底层网络](../../docs/PRIVATE-RUNTIME.md#本机底层网络)。使用兼容的核心与客户端时，即使未配置采集也可查看近期 STUN 和映射协议发现结果。只读操作不会触发新的外部探测。

新版 Linux Full 的「设备」页提供「选路」，命令行通过 `tailnet-observer paths` 查看。两端各自允许相同的私有中继后，可[手动指定或自动择优](../../docs/zh-CN/PRIVATE-PATH.md)，例如 `sudo tailnet-observer path PEER_IP auto RELAY_IP`。将占位符换成当前设备的 Tailnet IPv4，每端指定对方作为 PEER_IP。用 `sudo tailnet-observer path PEER_IP off` 恢复上游选路。详见 [ADR-0089](../../docs/adr/0089-full-private-path.md)。

普通用户在「设备」和 `devices` 可查看当前路径。已确认的 DERP 显示节点短名，有区域代码时一并显示。已核实的设备中继显示设备短名。缺失时不采用首选区域。

| 操作 | 命令 |
|---|---|
| 仅查询本机客户端版本 | `tailnet-observer --version` |
| 查询当前状态与在线、离线、过期设备 | `tailnet-observer status`、`tailnet-observer devices` |
| 登录、退出账号、连接、断开 | `tailnet-observer login`、`logout`、`connect`、`disconnect`，后三项也要加相同程序名 |
| 网络选项 | `tailnet-observer dns on`，同样支持 `routes`、`shields`、`exit-lan`、`advertise-exit` 和 `off` |
| 使用或停用出口 | `tailnet-observer exit-node PEER_IP` 或 `tailnet-observer exit-node off` |
| 上游高级命令 | `/opt/observer-full/bin/tailscale --socket=/run/tailscale/tailscaled.sock help` |

修改操作由本机管理员执行。切换出口、收紧入站、断开和退出登录可能中断远程访问。发布出口还需要主机支持转发和网络管理员批准。
迁移试用期间请遵循迁移向导，勿从客户端调整网络。此版本不接管发行版的包管理、原客户端快捷方式或第三方自动启动脚本。

## 注册采集器

三种准备方式都已创建专用账号及独立采集目录。完成入网或确认迁移后，打开客户端的“监控”，填写接收端的
Tailnet IPv4，或以管理员执行 `tailnet-observer monitor SERVER_IP`。仅在已验证的私网内使用方案 A。
核对面板中的申请、设备和 Full 模式后批准，进程会自动开始上报。进程运行不代表已经获批。
已有授权可用 `tailnet-observer monitor on` 或 `tailnet-observer monitor off` 启停。停采保留原授权与 VPN。
更换接收端时不能沿用原凭据或队列。

也可选择以下手动注册方式，请勿和客户端重复申请。
从管理端核对稳定节点 ID 和 Tailnet ID。替换下文的大写参数，均为标识或路由参数。
检查、申请、启动由不同步骤完成，首次检查和申请都以采集账号执行。

```sh
cd /opt/observer-full
runuser -u observer-full -- ./check-full.sh NODE_ID TAILNET_ID
runuser -u observer-full -- ./bin/observer-agent-full full-join /var/lib/observer-agent-full SERVER_IP SERVER_NODE_ID TAILNET_ID
```

服务端需使用本分支的私网运行包。默认方案 A 使用已核实的 Tailnet IPv4。方案 C 在申请命令末尾加
`--https DOMAIN`，用相同的 Tailnet IP 固定拨号并校验自有域名和公共 CA。所有路径均不需要额外公网入口。
在管理员看板核对设备、Full 模式和完整申请 ID，10 分钟内批准。若已超时请按新申请处理，保留原目录并核对目标。
看板导出的命令适合非 root 用户前台验证，使用该用户的专用主目录。与本节的 systemd 注册方式二选一。

```sh
runuser -u observer-full -- ./bin/observer-agent-full full-check /var/lib/observer-agent-full
systemctl start observer-agent-full.service
```

`full-check` 只检查本机写入配置，`full-inspect` 验证本机核心与身份。两者都不能证明服务端可达。
实际检查需等待看板显示上报，至少两次连续采样后查看有向链路历史，分别核对收发字节和包数。
停止 `observer-agent-full.service` 应保留 `observer-tailscaled.service` 和业务连接。
只有验证通过后才按需设置开机启动。不要将采集器加入管理员组或设为 VPN 的 operator。

## 通信和丢包

Full 默认被动上报路径和加密收发计数。需要参考丢包时，在已启动采集的客户端“设备”里对一个在线对端点“测量丢包”，
或由管理员执行 `tailnet-observer probe PEER_IPV4`。不能选择本机或接收端。管理员授权后只重启采集服务，
本次开机的选择与当前采集器和对端绑定。停止采集或 `tailnet-observer probe off` 可撤销。切换对象请先撤销旧选择。
管理员授权、接收端批准、近期私网回执、内核允许普通账号发 ICMP 回显和可核实的接口、身份都满足后才测量。
默认每五分钟最多一次，每小时不超过十二次。内核不允许时保持未知，不为此调整内核权限或提升采集账号权限。
面板按同一来源和测量方法统计已发请求中未按期收到回显的比例，不用收发差推算业务丢包。对端禁回显也可能造成超时。
独立前台调试可在停止服务后，以采集账号执行 `./bin/observer-agent-full full-run /var/lib/observer-agent-full --probe-peer STABLE_NODE_ID`，
此选择随进程结束。容器不使用宿主机选择文件。

本机管理员还可使用 [私有中继专项测量](../../docs/zh-CN/PRIVATE-DERP.md#在两台-full-上对比私有中继)。它与回显共用预算。放置 `/etc/tailnet-observer.no-probes` 文件可禁用这两项操作。该文件不负责控制独立的 Full 选路策略，关闭选路需单独使用 `tailnet-observer path 对端IPv4 off`。

## 隔离 Docker 验证

在解压目录内操作，使用新的 Compose 项目名和空卷。需要 Docker Compose v2、Linux TUN 与本机管理权限。
仅核心容器取得 `NET_ADMIN`、`NET_RAW` 和 TUN。VPN 路由只服务该网络命名空间，不接管宿主网络。
采集容器以 UID 10001 运行，不增加能力，只共享核心网络命名空间和 LocalAPI 套接字目录。
只读挂载不能限制 Unix Socket 的请求方法，须保留独立 UID 和上游 LocalAPI 权限检查。
不要接入宿主套接字、已有 VPN 状态或 Docker 管理接口。测试镜像使用 Debian bookworm-slim，
首次构建需要受信任的镜像源和包源。

```sh
docker compose --profile monitor config --quiet
docker compose --profile monitor build
docker compose up -d core
docker compose exec core tailscale up
docker compose run --rm collector full-inspect NODE_ID TAILNET_ID
docker compose run --rm collector full-join /var/lib/observer-writer/profile SERVER_IP SERVER_NODE_ID TAILNET_ID
```

在管理端单独批准 Full 后执行 `docker compose --profile monitor up -d`。用 `docker compose stop collector`
单独停采，复核核心仍可通信。重建核心容器后同步重建采集容器以重新关联网络命名空间。
`docker compose --profile monitor down` 停止测试服务并保留卷。临时身份要按授权在管理端撤销。
不要将本示例接入现有生产项目或公开端口。

## 旧客户端与回滚

对正在使用标准原版 Linux systemd 服务的测试机，先阅读[完整迁移与救援说明](MIGRATION.md)。
`bin/observer-migrate` 先检查兼容性并保留两份私有备份。明确授权后才切换到独立目录，
由用户通过官方流程重新登录。试用期间没有在 15 分钟内完成身份验证和业务确认会触发自动回退。
需要保留原节点 ID 或缺少独立控制台时，请继续使用原版。不要将本工具放进 Docker 容器或交给采集账号。
