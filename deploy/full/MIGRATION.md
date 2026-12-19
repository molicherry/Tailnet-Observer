# 从原版 Linux 客户端迁移到 Full

开发验证版。对应 PRD v1.4 U02、T18–T22、T26、T30、T40、T42、T66、AT01、AT12、AT24 和 ADR-0022。
工具需要本机管理员权限，只适合有独立救援控制台的测试机。**不要通过即将被切换的唯一 VPN 连接操作。**
真实宿主机迁移、断电恢复和业务验收仍待实测。首次使用先看[开发包校验方法](README.md#验证来源)。

Windows 使用[独立预检、离线演练及限时试用流程](WINDOWS-MIGRATION.md)，不使用本文服务单元。

## 适用范围

| 项目 | 运行条件 |
|---|---|
| 目标 | Linux amd64 系统级 Full、systemd、内核 TUN、iproute2、procps、CA 根证书、sha256sum、适用的防火墙工具。原版与 Full 使用各自的私有状态目录 |
| 原版 | 已联网、稳定版 1.x 且不高于 1.106.4。必须能提供稳定节点 ID、稳定 Tailnet ID 和可核对的内核地址。仅支持与固定上游 v1.106.4 模板相同的发行包服务、标准程序路径和默认参数。原版原先可启用或不启用自启 |
| 状态 | 默认的 `/var/lib/tailscale/tailscaled.state`，已注册的普通文件后端，root 所有、目录 0700、文件 0600、单链接、最多 16 MiB。TPM 封存、未知格式、定制后端、定制单元、额外启动参数或目录链接会中止操作 |
| 身份 | **需要重新登录**。原身份只用于恢复原版，不能导入 Full。需要保留原节点 ID、IP 或原访问策略原封不动时请继续使用原版。不得将旧采集器的授权或队列复制到新节点 |
| 业务 | 面向普通终端。工具会核对接受 DNS、路由、Tailscale SSH、屏蔽入站连接和网络的 MagicDNS 开关。接受路由和发布子网是两件事。退出节点、发布路由、标签、委托 operator、自定义防火墙模式、Peer Relay 服务等超出本流程。自定义主机名、Serve、证书、Taildrop、Tailnet Lock 和其他依赖旧身份的功能须另行评估 |
| 排他 | 不接受其他活动核心、自动启动的套接字或冲突采集服务。维护期间冻结软件包更新和手工服务修改。Docker 继续使用[隔离方案](README.md#隔离-docker-验证)，不接入宿主 systemd 或宿主状态 |

本工具不卸载、更新、注销原版，不更改 Tailnet 管理配置，不批准节点。密钥、令牌、登录地址不应作为迁移参数。
状态和恢复记录都需要重启后仍可用的本地私有磁盘。工具会拒绝已知的内存盘和 NFS、CIFS。
请确认挂载方式和可用空间，能存放两份状态和配置。备份含敏感信息，禁止带出本机、加入监控队列、上传工单或提交仓库。

## 1. 核实基线并准备工具

在独立控制台确认原服务在线、稳定身份、版本、自启策略与可用的非 VPN 救援通路。用另一台设备记录
SSH、RDP 或其他常用应用的双向连接、DNS 与路由的实际结果。若任一项无法确认，保留原样。
先通过可信渠道核验完整 ZIP 的 SHA-256。以下操作由 root 逐段运行，只允许在没有既有 Full 部署时执行。
在新解压的可信目录中先运行 `sha256sum -c SHA256SUMS` 和 `./bin/observer-migrate check-original`。
这一步只检查原版，显示版本、启动策略与布尔选项，不要求安装 Full 或启用定时器。
`BUILD.txt` 列出当前支持的原版服务模板 SHA-256。即使版本符合，也必须通过其余本机条件检查。

```sh
set -eu
test ! -e /opt/observer-full && test ! -L /opt/observer-full || exit 1
for d in /var/lib/observer-tailscaled /var/lib/observer-migrate /var/lib/observer-agent-full; do
  test ! -e "$d" && test ! -L "$d" || exit 1
done
for u in observer-tailscaled.service observer-agent-full.service observer-migrate-recover.service observer-migrate-recover.timer; do
  test "$(systemctl show "$u" -p LoadState --value)" = not-found
  test ! -e "/etc/systemd/system/$u" && test ! -L "/etc/systemd/system/$u" || exit 1
done
install -d -o root -g root -m 0755 /opt/observer-full
install -d -o root -g root -m 0700 /var/lib/observer-tailscaled /var/lib/observer-migrate
```

将**同一个已核验的 ZIP** 以 root 身份解压到新建的 `/opt/observer-full`，所有路径仅管理员可写。
只安装单元并启用独立恢复定时器。不要启动 Full，不要运行全新主机的 `preflight.sh start`。

```sh
set -eu
cd /opt/observer-full
sha256sum -c SHA256SUMS
install -m 0644 systemd/observer-tailscaled.service systemd/observer-agent-full.service \
  systemd/observer-migrate-recover.service systemd/observer-migrate-recover.timer /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now observer-migrate-recover.timer
systemctl start observer-migrate-recover.service
./bin/observer-migrate plan
```

`plan` 只读。若被拒绝，检查本机条件，禁止为通过检查而关闭 TPM、放宽权限、删除状态或修改原服务。
使用 `status` 查看当前事务。下文所有 `observer-migrate` 命令均使用 `/opt/observer-full/bin/observer-migrate`。

## 2. 经授权的切换窗口

只有在已经验证独立控制台、原业务并接受新身份时执行。**从此处开始可能断开现有 VPN 连接。**

```sh
cd /opt/observer-full
./bin/observer-migrate begin --recovery-console --baseline-verified --relogin
./bin/observer-migrate status
```

1. 记录输出的 `RUN_ID`。工具先备份并复读比对原版的状态文件、`/etc/default/tailscaled` 和原服务单元，
   再复核原身份、程序和配置。写入恢复记录后才停止并屏蔽原服务。第二份备份来自已停稳的原版。
   两份均留在 `/var/lib/observer-migrate/RUN_ID/` 下的 `before/` 和 `stopped/`，文件名分别为
   `tailscaled.state`、`defaults`、`tailscaled.service`。数据库、证书、传入文件和业务数据不在此备份中。
2. 工具核对原服务已释放 `/run/tailscale` 和 `tailscale0`，使用空的 `/var/lib/observer-tailscaled`
   启动 Full。systemd 管理本次运行目录，服务停止时回收临时套接字。仍处在
   `awaiting-login` 时，及时在私密控制台执行输出的 `tailscale up` 命令，确认其布尔选项与旧基线相符。
   在官方页面选择原 Tailnet 并批准**新节点**。前台登录命令最长等待 10 分钟，独立恢复时限保持不变。
   不要保存或分享授权链接。若已超时或已回滚，禁止执行过期的登录命令。
3. 在有权限的管理端独立核对新节点的稳定 ID。下列大写参数需要替换。不要使用设备名称、IP 或网络名称。

```sh
./bin/observer-migrate verify RUN_ID EXPECTED_NEW_NODE_ID
```

`verify` 核对正在运行的 Full 服务实例、套接字进程、官方控制面、本机内核接口、Full 观测接口、
原网络、预期新身份和独立私有状态文件。文件存在并不保证重启后仍可登录。首次登录尚未完成时仍在计时。
身份错误会触发恢复。进入
`awaiting-business-check` 后，复测基线业务、节点可访问范围、双向通信、路由、名称解析与权限。
新身份可能需要重新批准或调整业务依赖。只有全部通过才执行确认。

```sh
./bin/observer-migrate confirm RUN_ID --business-verified
./bin/observer-migrate status
```

确认前再次检查原版、两份备份和当前 Full 身份。`committed` 表示已复核身份并沿用原自启策略，原服务仍被屏蔽。
原版未启用自启时，重启后 Full 也不会自启。
在独立控制台执行后续重启与业务验收。确需监控时再按[全新主机说明](README.md#新测试机使用-systemd)
单独创建 `observer-full` 账号和采集目录，使用新身份发起独立申请。不要重复安装核心或执行旧的登录命令。

## 3. 自动回退与人工撤回

从首次备份复核完成、准备停旧服务开始，**15 分钟内**必须完成登录、身份验证和业务确认。
独立定时器的首次触发时间设为开机后 15 秒。若启动依赖尚未就绪，首次检查会延后，
例如系统仍在等待网络上线。后续检查从上一次结束起再等约 15 秒。
请保留独立控制台，使用 `systemctl list-timers --all observer-migrate-recover.timer`
核对上一次和下一次触发时间，再用 `/opt/observer-full/bin/observer-migrate status` 确认恢复结果。
定时器同时核对系统时间、包含休眠的开机时钟与启动世代。
切换中断、服务异常、身份或策略不符、超时、跨重启都会进入恢复。终端断开不影响定时器。
检查登录或写入临时记录不会延长窗口。工具在读取状态后、写入未确认记录后和向服务管理器
提交切换操作前再次核对剩余时间。最终提交前须再次通过检查。已经提交的决定不因后来超时而撤销。
检查与文件、服务操作需要时间，不能保证在到期的同一秒完成恢复。
手工撤回可用于试用中，也可在已确认且原程序、配置、旧状态和恢复定时器仍完好的情况下使用。

```sh
cd /opt/observer-full
./bin/observer-migrate rollback RUN_ID --recovery-console
./bin/observer-migrate status
```

- 工具依次停止并取消新采集器和核心的自启。核实进程、套接字和接口已释放后，解除原服务屏蔽并恢复启动策略。
  使用原版的原目录，绝不将 Full 的状态交给旧版。`restored` 只表示已核对原服务、原身份、网络和关键设置。
  仍需从原业务端重复连接测试。触发回滚的命令会返回失败，即使恢复已经成功。
- `switching`、`committing` 或 `recovering` 表示下次检查将尝试继续恢复。连续三次未能恢复会进入 `console-required`。
  如果磁盘、定时器、systemd 或事务文件损坏，自动恢复可能无法运行。不要无限等待或并发启动两个客户端。
- 使用独立控制台检查服务状态、定时器、存储权限、原版文件和备份。修复后重试同一 `rollback`。
  如果工具或事务无法使用，先在独立控制台停用恢复定时器，确认没有活动恢复任务或前台切换。
  停止并禁用新采集器和核心，确认没有其他核心、活动套接字与 `tailscale0`，核实原版安装和状态完整，
  只解除本次为 `tailscaled.service` 设置的屏蔽，恢复记录的原自启策略并启动原版。人工核对原身份和业务。
  只有在原状态确实损坏、两端均停稳、备份和版本已验证且管理员另行授权后，才考虑离线恢复原版备份。
- 保留备份和两套目录。需要重试迁移时，先完成回退、核对原业务、隔离已使用的 Full 目录和采集凭据，
  再准备空目录。仅按授权撤销多余节点与采集权限。保留恢复能力期间不要删除程序、事务文件或停用定时器。
