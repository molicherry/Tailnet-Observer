# Linux Full 私网开发与实机验证

依据 [PRD 第 14 节](../PRD.md) 的 D02、D04、D06、T17–T27、T30、T35、T40、T42、T54、T66–T68、
T77、T78、G01、[ADR-0021](adr/0021-linux-full-telemetry.md) 和 [ADR-0022](adr/0022-linux-full-migration.md)。

**当前为首轮开发验证。** [本地记录](../test/phase3a/LOCAL-2026-12-14.md)覆盖补丁重放、交叉构建、
合成上报、历史计算和看板操作。[隔离 Docker 实测](../test/phase3a/DOCKER-2026-12-14.md)已验证
内核 TUN、重启后的身份保持、方案 A 私网上报和两条链路的独立历史。IPv4 直连和 DERP 的
同层收发增量与原生指标相符。停采后核心仍在运行，采集前后均有探测超时。另在断网容器中
通过 59 项 Linux 原生测试。[迁移工具离线演练](../test/phase3a/MIGRATION-2026-12-15.md)验证了中断和超时后的恢复逻辑。
[隔离虚拟机实测](../test/phase3a/SYSTEMD-2026-12-16.md)验证了真实 systemd 在未确认重启后
恢复原服务和启动策略。原版身份使用合成样本。开机时的网络等待会延后第一次检查。
[已登录 Ubuntu 客机复测](../test/phase3a/UNCONFIRMED-2026-12-20.md)另验证了待确认时重启，
以及在同一启动周期内自然到期后恢复。后一项在补齐第四轮独立双向检查后通过。
下一次定时检查未重复启动原版。时间测量从迁移事务起点或客机启动起点计算，详见实测记录。
[断网对照与故障恢复](../test/phase3a/RECOVERY-2026-12-15.md)另验证并行补传、丢失应答、
队列满、采集暂停及用户态回环传输。[真实接收端停机](../test/phase3a/RECOVERY-FIELD-2026-12-15.md)
验证了三批补传和两条连续历史。重启后首次双栈 ICMP 有未确认包。
仍需验证 IPv6 直连、Peer Relay、独立主机迁移回退、
实际业务恢复和 PRD 12.1 的完整性能门槛。
[持续传输](../test/phase3a/STREAM-2026-12-15.md)另测了原版、停读、高频与 30 秒周期快照。
周期组相对原版的平均吞吐损失为 1.03%，一次配对略超 3%。
高频组的平均损失区间跨过了 3%，AT25 仍需验证。
[Phase 2 原验收项](PHASE2-EXIT-REVIEW.md)保留，不需要为本地开发改动任何现网开关。

## 组件和适用范围

| 组件 | 职责 | 约束 |
|---|---|---|
| `bin/tailscaled` 与 `bin/tailscale` | 固定官方上游 v1.106.4 加固定补丁链，提供系统级核心和匹配的 CLI | Linux amd64，内核 TUN。部署时不得与既有客户端争用接口、套接字或节点状态 |
| `bin/observer-agent-full` | 读取本机 LocalAPI，将筛选后的被动快照、选路事件和累计计数写入独立队列 | 专用非 root 身份，无控制平面写权限。停止采集时保留核心 |
| `bin/tailnet-observer` | [统一入口](../deploy/full/README.md#打开客户端)，本机 CLI、GTK 3 窗口与托盘、审批后采集和可撤回的回显选择 | 有界的本机设置。无图形界面的服务器可用 CLI，GUI 以普通用户运行 |
| `bin/observer-migrate` | [原版迁移和自动回退](../deploy/full/MIGRATION.md)，检查、备份、切换、限时确认和人工撤回 | 仅 Linux amd64 systemd 本机管理员。保留原状态，同版可试用保留身份，显式重登另选，不复用采集授权。容器镜像不包含此工具 |
| 新版 `observer-server` | 私网方案 A 或 C 的独立审批、持久化、方向历史与 Web | 监控库 v5，授权库 v3，私网 Web 账户库 v2。先做[完整备份](SYSTEMD.md#更新停止和恢复) |
| 新版 `observer-lite.exe` 和私网 Web | 原读取节点查看已批准来源，按方向比较并查询历史 | 旧 Lite 可以继续上报。Full 只写，不继承原读取权限 |

Linux Full 采集程序来自 [独立模块](../integrations/tsnetserver/README.md)，
主机上的迁移工具来自[独立命令](../cmd/observer-migrate)。
根目录的 `cmd/observer-agent-full` 是另一条平台验证入口。两个开发包分开构建。生成 ZIP 不会安装程序、
登录 Tailscale、批准设备或启用公网。Full 不参加公网备用上报或只读 Web 投影。

## 在开发机重建

准备 Git、Go 1.27.5、主机构建环境可用的竞态检测编译器，以及独立模块和上游的依赖缓存或可信下载源。
配套服务包还需 PowerShell 7.3 以上、Node.js 24 和 npm。以下命令从仓库根目录执行。

```sh
go run -mod=readonly ./scripts/build-linux-full -race
go test -mod=readonly -count=1 -tags=integration ./scripts/build-linux-full
pwsh -NoProfile -File scripts/build-private-runtime.ps1
```

1. `build/observer-full-linux-amd64.zip` 包含开发核心、Observer 命令行和 GTK 桌面、上游 CLI、私网写入端、安装脚本、迁移工具、部署模板、说明及许可。
   构建器从下载的 Go 模块 ZIP 重算 `h1`，按[固定顺序](UPSTREAM.md)应用核心 0001 至 0003、0006 和独立的传输观测补丁，
   执行补丁测试，用 `-trimpath`、`-buildvcs=false` 和 `CGO_ENABLED=0` 构建目标。
   `-race` 验证的是构建机原生测试。目标二进制不含竞态运行时。
2. `build/observer-private-runtime.zip` 包含配套私网 Server、Web 和 Windows Lite。用项目脚本验证
   内容和平台。在测试网络部署这份 Server，旧版 Server 不提供 Full 申请入口。
3. 通过可信渠道独立核对 ZIP 的整体 SHA-256。分别解压至全新目录，Linux 端执行
   `sha256sum -c SHA256SUMS`。包内的 `BUILD.txt` 可核对固定 commit、补丁链摘要和组件版本。
   ZIP 未签名，正式发行需要完成 [T55/T56 审核](UPSTREAM.md)。

对全新的 x86_64 systemd 主机，使用[包内的首次安装入口](../deploy/full/README.md#新测试机使用-systemd)。
`sh ./setup.sh` 默认为只读检查。明确执行 `sh ./setup.sh prepare` 才会安装到固定目录、
创建专用采集账号和两个私有状态目录，并加载两个未启动且未设自启的单元。该步骤不登录、不安排定时任务，
也不批准上报。已有原版、恢复记录、目录、账号或单元冲突时停止。用户确认维护条件后才单独启动 VPN。
检测到已有原版时，`check` 分别说明是否可以保留身份或重新登录。按 [ADR-0057](adr/0057-linux-observer-client.md)
显式选择 [迁移准备方式](../deploy/full/MIGRATION.md)，新的窗口和 CLI 与新装相同。准备阶段不会自动停服。
Linux 保留固定核心，不能把 Windows 的原版版本范围和保留身份策略用于 Linux。
完整 ZIP 的复现方法、只读检查、重复准备保护、采集权限及两轮启停结果见
[首次安装与隔离核验记录](../test/phase3a/SETUP-2026-12-21.md)。

### 慢链路分包传输

若传输工具在回读整个 ZIP 时超时，先检查远端正式文件、大小和摘要。不要执行临时文件、
覆盖目标或把已发送的字节数当成写入成功。也可以在构建时指定 `-transfer-dir` 和一个新目录名。
此模式将整包、2 MiB 分卷和 `TRANSFER.sha256` 一起写到 `build/` 下的该目录，不替换默认整包。

```sh
go run -mod=readonly ./scripts/build-linux-full -race -transfer-dir full-check
go test -mod=readonly -count=1 -tags=integration ./scripts/build-linux-full -args -full-transfer-dir full-check
```

1. 从可信构建机记录整包 SHA-256，通过独立渠道核对 `TRANSFER.sha256` 的内容。将清单与同一次
   构建的 `full.zip.001` 起所有编号分卷传至专用空目录，每卷分别验证成功回执、大小和 SHA-256。
   分卷是原始 ZIP 的连续字节段，只有最后一卷可能短于 2 MiB。无需同时上传整包。
2. 在 Linux 目标目录用 `EXPECTED_SHA256` 指定构建机给出的整包摘要。确认目录中没有额外的分卷。
   先按序重组到新文件，原始 ZIP 的整体摘要和解压后的 `SHA256SUMS` 均通过才使用套件。

```sh
set -eu
: "${EXPECTED_SHA256:?set the trusted whole ZIP SHA-256}"
export LC_ALL=C
sha256sum -c TRANSFER.sha256
set -C
cat full.zip.[0-9][0-9][0-9] > observer-full-linux-amd64.zip
printf '%s  observer-full-linux-amd64.zip\n' "$EXPECTED_SHA256" | sha256sum -c -
mkdir -m 0700 kit
unzip -nq observer-full-linux-amd64.zip -d kit
cd kit
sha256sum -c SHA256SUMS
test -x bin/tailscaled
test -x bin/tailscale
test -x bin/observer-agent-full
test -x bin/observer-migrate
./bin/observer-migrate --help
```

## 迁移原版系统客户端

只在有独立控制台、已获准中断 VPN 的测试机按[包内指南](../deploy/full/MIGRATION.md)操作。
`plan` 只读。`begin` 先备份并记录原启动策略，停稳后再次备份，随后启动独立的 Full。
按 [ADR-0057](adr/0057-linux-observer-client.md)，保留身份的 `--preserve` 路线使用 `verify RUN_ID --same-node`，
禁止重新登录。只有选择 `--relogin` 才在官方页面登录并核对新身份。两种路线都要复测原应用后再 `confirm`。定时器独立于前台命令，
超时、未确认重启、身份错误或切换失败会触发回退。`status` 可恢复查看事务号和阶段。
已确认的切换仍可按条件用 `rollback` 撤回。保留身份的实网业务恢复和密钥轮换仍需在授权环境独立验收。

## 接入和读取

按[包内说明](../deploy/full/README.md)选择空白 Linux 测试机或专用 Compose 项目。先确认独立救援通路、
TUN、测试账号、允许的访问范围和回退基线。宿主已有业务 VPN 时优先选隔离环境。不要在生产主机
自动停旧服务、改路由或复制身份。通过官方审批进入同一测试网络后，再批准采集权限。

1. 在有权限的管理端核对本机与 Server 的稳定 ID 和 Tailnet ID。`full-inspect` 只验证本机身份、
   接口和对应核心，不会申请授权。检查通过后，在原读取端的「采集器」选择「Linux Full」。
2. 前台试用时以独立非 root 用户从 Full 包的 `bin` 目录执行导出的命令。专用 systemd 用户与
   Compose 卷按包内说明执行。三种方式不要共享同一目录。方案 C 还需自己的域名和有效公共 CA 证书。
   `full-join` 只申请写入，核对完整申请 ID 和节点后在 10 分钟内批准。`full-check` 仅检查本机配置。
3. `full-run` 开始持续上报。等待至少两个连续采样，在看板选择对应 Full 视角，展开一个业务对端。
   也可在[原读取端](PRIVATE-RUNTIME.md#多采集器接入)使用 `lite-collectors` 确认 `fc-` 来源，
   用 `lite-links` 与 `lite-history` 的 `--source` 读取同一方向。未经批准不得写入，撤销后该来源退出视图。
4. 同一节点可另行批准一份 Linux Lite，使用独立目录和 `lite-run ABSOLUTE_DIR --match-core`。
   只有显式核对了同一核心、同一方向和有效时间的观测才参与模式比较。新鲜度优先，冲突保留证据。
   未核对时仍可独立查看。设备覆盖率按节点去重。历史始终按选定来源读取。

## 只读检查底层网络（开发版）

配套核心和普通用户客户端可从首页或 `tailnet-observer status` 查看[已有检查](PRIVATE-RUNTIME.md#本机底层网络)。同一次本机读请求同时取得路径及网络证据，读完再核对当前身份。旧版核心缺少摘要时仍可查看对端和已有计数。这项只读检查无需启动采集器，也不消费探测预算。

## 单设备大小包对照（开发版）

宿主机已安装并确认 Linux Full、配置采集器后，按[本机单次体检](PRIVATE-RUNTIME.md#本机单次体检)核对目标，使用 `tailnet-observer diagnose --confirm`。需要管理员明确授权。系统无法绑定受限 ICMP 套接字或拒绝设置 DF 时报告未完成。无需启用原始套接字、放宽整机权限或修改 DNS。仅对已授权区域的转发进行评估时，使用[私有中继 Survey](PRIVATE-DERP.md#compare-private-relays-from-two-full-clients)，两项操作互不授权。

## 如何判读

- **当前选路**源自核心选择。在活跃且证据有效时显示，不能据此推算流量。配置中的 Home DERP、
  空闲节点和反方向路径均不能用来填空。本轮未新增主动探测、连续 RTT 或切换原因推断。
- **事件**区分首次选定、选路变化、直连退化与恢复。首次接入只建立基线，之前的日志不跨授权导入。
  记录发生在窗口内而在下一次采样才上报时，按发生时间计入。日志缺口单列，不补算切换。
- **流量**按采集器看到的各对端加密传输层收发字节与包数计算。IPv4 直连、IPv6 直连、Peer Relay 和
  DERP 分列，同一区间可有多条路径实际收发。监控服务对端另列，统计包含该方向实际观测到的流量。
  不代表应用有效载荷，也不把两端或两种采集模式相加。
- **区间与缺口**仅使用连续、同启动、同会话、同一计数器实例和对端世代的完整区间。
  首样本、缺帧、计数回退、窗口外的部分区间均不分摊。空序列显示未知，测得零才显示零。
  原始历史保留最多 7 天。跨入归档期的时长报表不附流量。详见[协议 8.7](PROTOCOL.md)。

## 实机验收清单

| PRD 项目 | 操作与通过条件 |
|---|---|
| T18–T21、AT01 | 分别在独立 Linux 主机和隔离容器中登录、重启，确认身份持久化、路由与名称解析符合原配置。用普通应用与原版客户端双向通信。容器仅验证自身网络命名空间。A、C 和关闭官方两项功能的独立环境各自记录 |
| T23、T24、AT02–AT05 | 两端使用已批准的合成业务对照。分别核对四类路径和首次协商、退化、恢复及混合窗口。用独立的同层计数核对字节和包数，记录测试时段、可解释差异和未覆盖能力。缺少独立对照的项保留待验 |
| T22、T30、T42、AT12 | 在可恢复副本验证冲突中止、两次备份、停稳后独立重登、超时与跨启动恢复、手工撤回和正常确认。核对原启动策略、原身份及业务，测试异常时不并行启动核心 |
| T17、T25、T26、AT06、AT14、AT30 | 先停采不停 VPN，再分别验收服务不可达、持久队列满、超时、补传、重启与重复批次。验证业务仍通、旧样本不污染当前视图、重置不重复累计。核对同节点双模式和不同节点的两侧观测 |
| T40、T66、AT24 | 核对单独批准、撤销、换目标的队列隔离及日志脱敏。仅记录匿名结果，禁止导出真实节点、网络标识、凭据、原始状态或业务内容 |
| PRD 12.1、T26 | 执行[同版本性能对照](TESTING.md)，保持节点数、路径、负载与时间窗一致。记录吞吐、时延、CPU、内存与丢弃。系统核心和独立采集进程的新增开销合并计算，含采集关闭、开启和故障场景 |

任何实机替换须先确认有独立恢复通路和可用备份。测试后停止临时采集，核对核心与业务状态，
按授权撤销测试写入和临时节点。保护所有状态、队列与备份，保持原私网和既有客户端不变。
