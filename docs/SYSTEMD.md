# Observer Server 首次安装与恢复

私有试用包，依据 PRD D02、D06、D08、D09、T3、T17、T18、T22、T30、T40、T54、T73、AT01、AT14、AT24、ADR-0010、ADR-0013 及 [ADR-0071](adr/0071-server-full-install.md)。
Linux 以独立账号运行单个 Server，Windows Lite 绑定当前用户和现有客户端。配对与客户端操作见
[常驻运行指南](PRIVATE-RUNTIME.md)。本包尚未签名，单元校验和文件摘要都不能证明发布者身份。

| 主机现状 | 默认安装结果 | Tailscale 登录 |
| --- | --- | --- |
| 原生 Linux x86_64，支持 TUN 和 systemd，无原版和旧状态 | Server 和 Linux Full 一起准备 | 在本机启动 Full 并登录一次，Server 复用同一节点和地址 |
| 系统 Tailscale 或 Full 正在运行，网卡和套接字可用 | 安装 Server，保留系统客户端 | 复用健康的宿主节点，配对时再核验 |
| 发现旧状态、冲突或未启动的系统客户端 | 停止合装，保留现场 | 先核实宿主。替换原版须走单独的迁移与回退流程 |
| ARM64 或显式选择 `--server-only` | 仅准备 Server | 可复用宿主。没有宿主客户端时可单独入网 |

同机共用的是一个 VPN 节点。Observer 的设备配对、面板账号、采集授权彼此独立。需要采集接收端自己的流量时，登录后在私网设置中开启[本机采集](PRIVATE-RUNTIME.md#接收端本机采集)。无需再启动一个向自身上报的采集器服务。已有 Server 请直接看下方的面板加装步骤。

## 构建和传输

在仓库根目录用 PowerShell 7.3+、Go 1.27.5、Node.js 24 和 npm 执行。默认组合为 Linux amd64 与
Windows amd64。Linux ARM64 需在构建和校验命令上均追加 `-LinuxArch arm64`。

```powershell
./scripts/build-private-runtime.ps1
./scripts/test-private-runtime.ps1
(Get-FileHash -LiteralPath ./build/observer-private-runtime.zip -Algorithm SHA256).Hash
```

构建时按 `web/package-lock.json` 重新安装前端依赖并测试、类型检查和打包。
首次构建需要 npm 仓库或完整缓存。amd64 还会从固定上游版本和补丁构建 [Linux Full](../deploy/full/README.md)，运行包内校验后把完整 ZIP 放入外层套件。按 ADR-0012，只有 Linux Server 包含面板与前端许可，
使用 `ts_omit_logtail,observer_web` 标签。服务器不需要 Node.js 或独立静态文件服务。
amd64 暂存于 `build/private-runtime/`，ARM64 使用独立的 `build/private-runtime-arm64/`。当前构建输出为 `build/observer-private-runtime.zip`，构建另一架构前请先单独保留 ZIP 和摘要。
打包程序在 Windows 和 Linux 上均将归档内的 `observer-server` 标记为普通文件 0755，
其余文件为 0644。解压后的权限还会受 `umask` 限制。校验脚本只读比对归档成员、
权限、摘要、Go 构建信息和受限服务指令。私钥、机器凭据、
状态目录、数据库和 Talus 配置均不应进入构建目录。每次构建只包含一个 Linux 架构。归档中的 [SERVER-MODES.md](SERVER-MODES.md) 说明两种身份的准备、切换与回退。

## Linux 首装

适用于启用 systemd 的 Linux，使用 GNU coreutils、`getent`、`useradd`、
`nologin`、`runuser` 和 `unzip`。主机需能连接 Tailscale 控制面。只需按 Tailnet
访问策略允许预期采集端访问所选节点的 TCP 8080。无需更改公网入站规则、
主机现有 Tailscale 服务、TUN、DNS 或 Docker 配置。

1. 使用可信管理通道将 ZIP 放入仅 root 可读写的临时工作目录，另从可信构建端取得完整 SHA-256。
   以下操作在该目录中执行。先运行第一行，逐字核对摘要，相符后再解压。
2. 在 root 的可信终端执行安装准备和检查。先确认脚本来源，再运行脚本。

```sh
sha256sum observer-private-runtime.zip
```

```sh
umask 077
mkdir -m 0700 runtime
unzip -n observer-private-runtime.zip -d runtime
cd runtime
sha256sum --strict -c SHA256SUMS
sh ./install-server.sh --check
```

每步都必须成功。仅验证 Server 安装文件、适用的 Full 配套文件及 ELF 架构标识可用 `--verify`。
`--check` 还检查本机 CPU、服务管理器、父目录权限、重名账号、单元和状态目录，
合装时在 `/opt` 的临时私有目录解压并检查 Full，正常退出即清理，不安装或启动服务。安装前需有可用的 `/dev/net/tun`，并满足 [Full 系统安装条件](../deploy/full/README.md)。遇到已有安装或部分安装时，先按下文核对，切勿清空现有目录重试。

如果只需要接收端，在下面两步分别使用 `sh ./install-server.sh --check --server-only` 和 `sh ./install-server.sh --install --server-only`。该选项只决定安装哪些组件。初始化时仍可明确选择宿主或独立身份。

3. 确认要在此主机建立专用服务后，再以 root 执行以下命令。

```sh
sh ./install-server.sh --install
systemd-analyze verify /etc/systemd/system/observer-server.service
```

脚本只负责首次安装。它创建同名的 `observer-server` 系统用户和组，用户无登录 shell。
它创建权限为 `0700` 的 `/var/lib/observer-server`，放置 root 所有的
`/usr/local/bin/observer-server` 和 `/etc/systemd/system/observer-server.service`，
再让 systemd 重读配置。安装不会入网、启用或启动服务。安装失败可能留下部分资源，
需核实归属和各文件摘要，不能直接覆盖。

默认合装会先准备 `/opt/observer-full`、`observer-tailscaled.service` 和 `observer-agent-full.service`。核心状态归 root，采集器使用独立的 `observer-full`，接收端无权读取两者的凭据。若后半段失败，保留已准备的 Full，核实后再处理 Server。

## 已有 Server 从面板加装

仅适用于标准路径的原生 Linux x86_64 私网部署。已运行原版时可以直接复用，面板不会自动替换原版。Docker 和公网 Origin 没有宿主安装权限。

1. 在已配对的设备上以管理员打开私网面板的 **设置 → 本机 Observer Full**。没有本机授权时，点 **在本机安装 Full** 可查看和下载授权命令。旧版没有这个界面时，先按升级步骤备份并更新 Server 与标准单元。
2. 由主机管理员核对同一构建的套件与完整摘要，在上文解压的 root 私有目录内授权一次。命令会比对已装程序、运行中进程和服务单元，拒绝在现有 VPN 或残留状态上全新安装。

```sh
sh ./install-server.sh --allow-web-full
```

3. 回到面板点 **重新检查 → 在本机安装 Full**，核对目标后用当前面板管理员密码确认。浏览器不接收主机密码、包地址或脚本。面板只请求安装本机已授权的固定内容。收到受理回执后等待“已检测到 Full”，如果断开请重新查询，勿重复提交。
4. 本机授权保存在 `/run/observer-full-install`，本次启动期间只能领取一次。受理前可用 `systemctl stop observer-full-install.socket` 撤销。已受理后停止套接字不会撤回安装。若提示核查，请在本机检查 `claimed`、`done`、`failed` 目录与 systemd 日志，保留已写入的文件。重启不重新开放授权。
5. 此时 Server 仍使用原身份。按下一节仅启动新 Full 并登录，然后按[模式切换](SERVER-MODES.md)准备宿主配对、显式切换、重启 Server 并复核访问。切换前同时运行独立接收端和 Full 时会有两个节点。切换后面板地址、采集端目标和读取凭据随身份改变，旧历史与授权保留在原模式。

## 首次配对与运行

仅对刚安装且未登录的 Full，在有独立控制台的维护窗口执行下列命令。启动 VPN 可能改变本机网络。在官方页面批准一次，确认 VPN 在线、设备和业务可达后，继续配对。已有运行中的系统客户端可跳过这一步。

```sh
systemctl start observer-tailscaled.service
tailnet-observer login
tailnet-observer status
```

如需在重启后保持 VPN，验证正常后单独执行 `systemctl enable observer-tailscaled.service`。启动 Server 不会替你启动 VPN。未登录、不可用或验证不通过时，先解决宿主问题，避免意外添加第二台设备。

先核对[接收端身份与模式切换](SERVER-MODES.md)。全新安装优先复用健康的宿主 Tailscale，已有配置沿用原身份。下文的手动示例显式选择宿主模式。仅需独立接收端时把 `--mode host` 换成 `--mode standalone`。服务账号无需管理宿主 VPN 的权限。

配对必须使用可信、无录制的交互终端。方案 A 可按[常驻运行指南](PRIVATE-RUNTIME.md)
在 Windows 执行 `start-lite-auto.ps1`，由 Talus 专用适配器以服务账号自动初始化。
使用自动配对时跳过下方命令。仅在手工首次配对时才切换到专用账号执行以下命令。

```sh
runuser -u observer-server -- /usr/local/bin/observer-server server-init /var/lib/observer-server --mode host
```

若需要方案 C，**申请证书前请注意自有域名和 SAN 可能永久留在证书透明度（CT）公共日志中**。
先按常驻运行指南准备专用证书和私钥，再在两端显式选择相同的 `--https DOMAIN` 和地址族。
不要用临时测试节点的状态或凭据。令牌、登录链接、配对消息和原始状态不得写入日志、
shell 历史或工单。

在两端配对成功后启动服务，再检查实际读写。每次启动校验已选身份。
宿主模式只在指定的 Tailscale 网卡及地址上监听，独立模式只在专用 tsnet 内监听。退出时保留状态。

```sh
systemctl start observer-server.service
systemctl is-active observer-server.service
systemctl show observer-server.service -p User -p Group -p MainPID -p NRestarts -p Result
```

按常驻运行指南启动 Lite 并用独立读取权限检查已提交快照。`active` 只表示进程运行。
验证数据能正常刷新后，若希望开机自启，执行 `systemctl enable observer-server.service`。
服务异常退出后等待 30 秒再试，15 分钟内最多允许 6 次启动。达到上限后，先检查服务账号、
配置、目录权限、独立身份、证书及网络，排除原因后再执行 `systemctl reset-failed observer-server.service`
和 `systemctl start observer-server.service`。

## 监控库空间和写入保护

在私网管理员的「设置 → 监控库空间」查看本次读数。根据 [ADR-0101](adr/0101-server-storage-pressure.md)，接收端约每 10 秒在独立连接尝试一次被动回写。打开设置页或点击「刷新读数」只读最近一次采样。页面超过 30 秒没有新读数会标明过期。只覆盖当前模式的 `private.sqlite`。监控数据按逻辑库大小减可复用页计算，包含 SQLite 内部开销。主文件和写入日志各自的长度不能用于推算整个磁盘的可用空间。

可在服务单元的 `[Service]` 中按需设置环境变量，重启接收端时生效。以下为示例，默认两项都不设置。

```ini
[Service]
Environment=OBSERVER_SERVER_DB_MIB=6144
Environment=OBSERVER_SERVER_WAL_MIB=128
```

- 第一项限制监控库逻辑页数，接受 64 至 1048576 MiB。小于现有库时拒绝打开，先核实备份与可用空间，再调整上限。
- 第二项按待回写页量暂停新上报，接受 8 至 4096 MiB。它还约束 WAL 正常复用时的保留长度。采样间隔内的写入、单次大事务或维护操作仍可能超出阈值。长读期间先检查持续打开的查询和备份，解除后再查看待回写量。不得手动删除 WAL。
- 两项都只接受不带单位、符号和前导零的十进制整数。要撤销限制应移除对应变量。升级时为账号、身份、日志、备份及临时文件另留空间。
- 写满时先核对数据库上限和文件系统。失败批次不发成功回执，客户端可按原策略重试，长时间未恢复仍可能超过离线队列上限。确认采集器的最后上报时间和缺口，不能以此判断 VPN 离线。已提交的批次仍可去重。

## 监控历史在线快照

开发版，依据 [ADR-0102](adr/0102-history-snapshot.md)。在 Linux 本机使用专用服务账号。先核对剩余空间，确保当前模式已完成首次采集登记，没有尚待重启的身份切换。以下命令中的 `DIR` 为服务启动所用的状态根目录，`ID` 为创建命令返回的本机编号。

```sh
observer-server history-backup DIR create
observer-server history-backup DIR verify ID
observer-server history-backup DIR restore-copy ID
```

- 创建时直接读 SQLite 一致快照，按页复制，包含该时刻已经提交的 WAL。每次命令最多运行约 5 分钟，期间请勿切换接收模式。备份可能增加待回写量，请检查写入保护。
- 独立模式输出到 `DIR/history-backups/ID/`，复用宿主机输出到 `DIR/host/history-backups/ID/`。只有命令成功并通过 `verify` 的目录可用于恢复。将其中的 `private.sqlite` 与 `manifest.json` 一起按敏感数据保护，目录 0700、文件 0600。不要把临时目录、旁路日志或单独的主库文件当成备份。
- `restore-copy` 在同一模式的 `history-restores/ID/` 生成隔离副本并复核，不替换现网。已有同名副本时停止。模式、版本、绑定、清单、权限或摘要不符时保留原件。核对后由管理员决定是否停服恢复，切勿在服务运行时替换文件。不要将恢复副本当作长期备份。此命令不会自动定期运行、删除旧备份或更换身份。
- 这里只包含监控历史。账号、授权、站点计量、配置、VPN 身份与 Manager 状态仍须按各自的权限和停服流程另行备份。参见[本地演练](../test/phase5/RECEIVER-STORAGE.md)。

## 更新、停止和恢复

按 [ADR-0072](adr/0072-local-collection-and-rebind.md)，更换接收身份时先核验备份与恢复通路。确认新模式成功启动后再按[客户端重绑和回退](SERVER-MODES.md#4-保持原客户端目录并更换接收端)更换客户端选择。将各客户端的完整目录及权限纳入备份，包含 `receiver-bindings/`。原身份的账户、授权、队列与历史不随新目标启用。只更新同一模式的程序不必更换绑定。

- 按 [ADR-0139](adr/0139-peer-collector-grants.md)，固定目标的常驻服务创建或升级
  `collectors.sqlite` 至版本 4，保存所有采集器的授权绑定、凭据摘要、决定和撤销时刻，
  以及 [Embedded 一次性邀请](adr/0036-embedded-enrollment.md)的摘要、期限和使用结果。
  该库必须由服务账号私有，目录 0700，数据库 0600。它与 `private.sqlite` 版本 5、
  私网 `web.sqlite` 版本 2 分开保存，恢复时一起核对。升级本身不授权任何新设备。
  [只写 Lite 单元](PRIVATE-RUNTIME.md#linux-追加采集器常驻)是独立选项，不随服务自动安装。
- 备份和恢复期间暂停本机授权命令。恢复旧授权库可能重新启用已撤销的凭据。
  隔离监听并核对所有授权，先补齐撤销记录，再开放服务。回退到只支持单来源的版本前，
  停止附加 Lite、Full 与 Embedded，保留当前状态，并恢复对应的单来源监控库和配套状态。旧版的节点查询
  无法按新增授权过滤多来源数据，不能直接用它读取已接入新采集器的库。

- 本分支支持 [Linux Full 只写采集器](PHASE3A-FULL.md)。监控库为 v5，采集授权库为 v3，
  私网账户库从 v1 事务升级到 v2，独立公网库维持 v1。先更新 Linux Server，核对[原有节点和状态](PRIVATE-RUNTIME.md#节点名称和状态)
  与旧 Lite 上报后再升级 Lite。单独部署 Full 需要系统级联网验证，升级 Server 不会替换 VPN。
- [私网设置](PRIVATE-RUNTIME.md#网络概览与设置)使用账户库保存管理员、只读账号和上报周期。升级前保留 v1 停服一致备份。
  旧版不能直接打开 v2。必须回退时先停止新版并备份当前状态，离线恢复匹配的程序和对应时点的整套数据。
  提前评估回退期间的监控缺口、密码及授权变化，避免恢复已撤销的权限。核实后再开放访问。
- 历史功能兼容原有配对和服务单元。先更新 Linux 程序，再按
  [私网监控面板](PRIVATE-RUNTIME.md#私网监控面板)验证。不要重新配对或运行首装脚本。
  服务会创建独立的 `web.sqlite`，仅限专用账号访问。它保存目标绑定、建号授权、
  用户名、随机盐与口令派生值，必须作为敏感状态单独保护。禁止放进遥测或诊断导出。
  恢复时核对读取节点与目标绑定，勿以删除认证库的方式重置管理员。
- 更新前核对协议、数据库和 tsnet 状态兼容性，保留已验证的原二进制和服务单元。
  先用 SQLite 原生在线备份或 `VACUUM INTO` 制作一致快照并验证可读性。停止服务后，
  单独备份完整私有状态和配置，保留所有者与权限。不能仅在运行时复制主数据库文件。
- 预留备份、临时文件和后续历史数据的空间。新版 Server 启动时使用 SQLite `VACUUM INTO`，
  在旧库目录创建 0600 的恢复点。`private.sqlite` 按起始版本 v1、v2、v3、v4 分别生成
  `private.sqlite.before-v2-*.sqlite`、`private.sqlite.before-v3-*.sqlite`、
  `private.sqlite.before-v4-*.sqlite` 或 `private.sqlite.before-v5-*.sqlite`。
  v5 在原始帧上增加可空的被动质量记录，保留旧计数和历史。旧二进制需要匹配的旧库。
  `collectors.sqlite` 从 v1 升级时另存为 `collectors.sqlite.before-v2-*.sqlite`，
  从 v2 或 v3 升级时分别另存为 `collectors.sqlite.before-v3-*.sqlite` 或 `collectors.sqlite.before-v4-*.sqlite`。
  v4 仅在首次启用时登记原配对的 Lite 写入权限。请将同目录下的 `collectors.bound` 一并纳入私有备份。
  它只记录配对作用域的摘要。若已绑定的授权库缺失、未初始化或版本过旧，服务会停止启动，防止旧凭据重新生效。
  请恢复同一次备份的整套私有状态，禁止删除标记或仅凭配对文件重建。
  旧版无法识别这份授权的撤销状态，已移除或替换时禁止直接用旧版本恢复写入。回退前停用新版 Embedded 上报，
  恢复后在隔离环境逐项复核已撤销的采集器及已使用、已取消的邀请，避免重新生效。
  各库分别核对应用标识、版本、结构和 `quick_check` 后再执行迁移。管理命令不升级旧授权库。
  任一库失败停止启动，保留原始备份。各库事务独立，前一个库可能已经升级。
  必须保留停服时完整一致的备份，含 `web.sqlite`、节点状态和配置。禁止将备份放入安装包或诊断导出。
- 启动后核对服务专用账号、原绑定身份、`lite-collectors` 和 `lite-web`。使用新版客户端的
  `lite-history` 核对两次连续观察后样本及覆盖时长增加。升级不会从旧快照推造历史。
  旧程序无法读取新版库，禁止直接修改 `user_version` 或将旧主库与新 WAL、SHM 文件混用。
  后台按来源回填仍保留的原始帧。若日志出现 `link history maintenance delayed`，
  核对磁盘空间与数据库状态。等待重算的小时暂时显示缺口。保留时间见 [ADR-0018](adr/0018-history-rollups.md)。
- 需暂停时执行 `systemctl stop observer-server.service`。若同时取消开机启动，执行
  `systemctl disable observer-server.service`。停止后保留专用账号、私有目录、节点和数据。
- 首装脚本不执行升级。维护窗口内确认旧进程已停，再由管理员更新经校验的程序及配套单元，
  执行 `systemctl daemon-reload` 并重新启动。按先 Server 后 Lite 的顺序验证。
- 更新失败时先停止新服务。仅在确认状态兼容后恢复原程序和配套单元。若状态已迁移且旧版本
  无法读取，保留当前副本，在单独目录恢复与旧版匹配的完整备份，核对节点、证书和数据库后
  才能切换。任何时候仅允许一个进程写同一份状态，不能启动两个持有相同节点身份的副本。
  恢复旧备份会缺少升级后新增的回执与观测，先保留新状态并核对差异。未验证备份或身份不一致时保持停止，不强制降级。
