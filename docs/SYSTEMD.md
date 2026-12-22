# Observer Server 首次安装与恢复

Phase 2 私有试用包，依据 PRD D06、D08、D09、T3、T17、T30、T40、T54、T73、AT01、AT14、AT24、ADR-0010 与 ADR-0013。
Linux 以独立账号运行单个 Server，Windows Lite 绑定当前用户和现有客户端。配对与客户端操作见
[常驻运行指南](PRIVATE-RUNTIME.md)。本包尚未签名，单元校验和文件摘要都不能证明发布者身份。

## 构建和传输

在仓库根目录用 PowerShell 7.3+、Go 1.27.4、Node.js 24 和 npm 执行。默认组合为 Linux amd64 与
Windows amd64。Linux ARM64 需在构建和校验命令上均追加 `-LinuxArch arm64`。

```powershell
./scripts/build-private-runtime.ps1
./scripts/test-private-runtime.ps1
(Get-FileHash -LiteralPath ./build/observer-private-runtime.zip -Algorithm SHA256).Hash
```

构建时按 `web/package-lock.json` 重新安装前端依赖并测试、类型检查和打包。
首次构建需要 npm 仓库或完整缓存。按 ADR-0012，只有 Linux 程序包含面板与前端许可，
使用 `ts_omit_logtail,observer_web` 标签。服务器不需要 Node.js 或独立静态文件服务。
构建输出位于 `build/private-runtime/` 和 `build/observer-private-runtime.zip`。
打包程序在 Windows 和 Linux 上均将归档内的 `observer-server` 标记为普通文件 0755，
其余文件为 0644。解压后的权限还会受 `umask` 限制。校验脚本只读比对归档成员、
权限、摘要、Go 构建信息和受限服务指令。私钥、机器凭据、
状态目录、数据库和 Talus 配置均不应进入构建目录。每次构建只包含一个 Linux 架构。

## Linux 首装

适用于启用 systemd 的 Linux，使用 GNU coreutils、`getent`、`useradd`、
`nologin`、`runuser` 和 `unzip`。主机需能连接 Tailscale 控制面。只需按 Tailnet
访问策略允许预期采集端访问专用节点的 TCP 8080。无需更改公网入站规则、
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

每步都必须成功。仅验证三个 Linux 安装文件及 ELF 架构标识可用 `--verify`。
`--check` 还检查本机 CPU、服务管理器、父目录权限、重名账号、单元和状态目录，
不创建文件或账号。遇到已有安装或部分安装时，先按下文核对，切勿清空现有目录重试。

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

## 首次配对与运行

配对必须使用可信、无录制的交互终端。方案 A 可按[常驻运行指南](PRIVATE-RUNTIME.md)
在 Windows 执行 `start-lite-auto.ps1`，由 Talus 专用适配器以服务账号自动初始化。
使用自动配对时跳过下方命令。仅在手工首次配对时才切换到专用账号执行以下命令。

```sh
runuser -u observer-server -- /usr/local/bin/observer-server server-init /var/lib/observer-server
```

若需要方案 C，**申请证书前请注意自有域名和 SAN 可能永久留在证书透明度（CT）公共日志中**。
先按常驻运行指南准备专用证书和私钥，再在两端显式选择相同的 `--https DOMAIN` 和地址族。
不要用临时测试节点的状态或凭据。令牌、登录链接、配对消息和原始状态不得写入日志、
shell 历史或工单。

在两端配对成功后启动服务，再检查实际读写。服务启动时校验已入网的独立身份，
只在专用 tsnet 内监听，退出时保留状态。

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

## 更新、停止和恢复

- 按 [ADR-0016](adr/0016-private-collectors.md)，已有固定目标的常驻服务升级时自动创建
  `collectors.sqlite` 版本 3，保存新增采集器的授权绑定、凭据摘要、决定和撤销时刻，
  以及 [Embedded 一次性邀请](adr/0036-embedded-enrollment.md)的摘要、期限和使用结果。
  该库必须由服务账号私有，目录 0700，数据库 0600。它与 `private.sqlite` 版本 4、
  私网 `web.sqlite` 版本 2 分开保存，恢复时一起核对。升级本身不授权任何新设备。
  [只写 Lite 单元](PRIVATE-RUNTIME.md#linux-追加采集器常驻)是独立选项，不随服务自动安装。
- 备份和恢复期间暂停本机授权命令。恢复旧授权库可能重新启用已撤销的凭据。
  隔离监听并核对所有授权，先补齐撤销记录，再开放服务。回退到只支持单来源的版本前，
  停止附加 Lite、Full 与 Embedded，保留当前状态，并恢复对应的单来源监控库和配套状态。旧版的节点查询
  无法按新增授权过滤多来源数据，不能直接用它读取已接入新采集器的库。

- 本分支支持 [Linux Full 只写采集器](PHASE3A-FULL.md)。监控库为 v4，采集授权库为 v3，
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
  在旧库目录创建 0600 的恢复点。`private.sqlite` 按起始版本 v1、v2、v3 分别生成
  `private.sqlite.before-v2-*.sqlite`、`private.sqlite.before-v3-*.sqlite` 或
  `private.sqlite.before-v4-*.sqlite`。`collectors.sqlite` 从 v1 升级时另存为 `collectors.sqlite.before-v2-*.sqlite`，
  从 v2 升级时另存为 `collectors.sqlite.before-v3-*.sqlite`。回退前停用新版 Embedded 上报，
  恢复后在隔离环境逐项复核已撤销的采集器及已使用、已取消的邀请，避免重新生效。
  各库分别核对应用标识、版本、结构和 `quick_check` 后再执行迁移。管理命令不升级旧授权库。
  任一库失败停止启动，保留原始备份。各库事务独立，前一个库可能已经升级。
  必须保留停服时完整一致的备份，含 `web.sqlite`、节点状态和配置。禁止将备份放入安装包或诊断导出。
- 启动后核对服务专用账号、原绑定身份、`lite-status` 和 `lite-web`。使用新版客户端的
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
