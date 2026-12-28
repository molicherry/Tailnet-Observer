[English](../PRIVATE-DERP.md) | [简体中文](PRIVATE-DERP.md)

# 在同一 Tailnet 内运行私有中继

适用范围为 [PRD](../../PRD.md) D06、D10、T26、T40、T46、T52、T53、T69、T70、T76、T80 及 [ADR-0086](../adr/0086-derp-product-boundary.md)。当前为开发预览。

**先看能做什么。** 当设备已能通过 Tailnet 互相访问时，Observer 可以在这条加密连接上传递 DERP 帧。中继只接受通过本地身份核对的成员，拒绝共享给本网络的外部设备。浏览器可查看状态、连接数和转发量、提交操作申请。批准和确认由另一进程的本机管理员完成。

**使用限制。** 这项服务不能在底层 Tailnet 断开时帮设备首次入网。它不会修改 Tailscale Policy 或 DERP Map，单独部署中继不会让已有连接改道。要使指定连接使用内网中继，请在[两端 Full 单独开启手动指定或自动择优](PRIVATE-PATH.md)。转发测试只证明这条私有服务可以工作，不能证明某段业务流量已走这里或性能更好。

## 一台机器

按 [Docker 指南](../../deploy/docker/README.md#默认合装)设置 `images`、`project` 和 `observer_compose`，完成首次配对并启动组合。只需为 Full 登录一次。接收端、主中继和可选管理桥均使用这个节点。各个角色的权限与状态分开，Manager 和本地 Runner 没有网络接口。详见 [ADR-0088](../adr/0088-shared-relay-identity.md)。

```sh
observer_compose exec manager observer-derp-manager status
```

核对 `primary` 为 `running`，再看下面的接口。Full 从网络退出时，转发和跨机管理也会失去这条通路。停用转发监听时，管理仍可工作。已有独立身份的部署请先看[兼容部署](#兼容部署)。

| 角色 | 可访问的接口 | 核对方法 |
| --- | --- | --- |
| 面板 | 原有接收端地址，管理员可见「私有中继」 | 访问原面板的 `#derp` 页面 |
| 中继 | 仅本机已核实的 Tailnet IPv4，TCP 33433 | 每个连接同时核对源地址和节点公钥。允许列表还应由 Tailnet 访问策略限制 |
| Manager | 管理员、面板、Runner 使用分开的本地 Unix 套接字 | 不给 Server 挂载 Manager 的状态目录或审批凭据 |
| 多机管理桥 | 按需启用，Tailnet IPv4 TCP 33434 | 只允许已绑定的远程 Runner，管理指令与回执都验签 |

无需外部域名、公开证书、外部 STUN 或宿主端口映射。禁止使用 Tunnel、反向代理、Docker Socket 或公网回退。若主机当前有官方或自建 DERP 区域，不要因这个服务上线就删除其容器。

### 先核对，再批准

1. 在「私有中继」确认 `primary` 最新的进程状态。Runner 约每 10 秒拉取一次。请对照「最近心跳」和「最近检查」。任一记录距今达到 45 秒、缺少检查时间或检查时间比收到心跳晚超过 5 秒，均不能授权操作或结束试用核对。若持续如此，请检查两台机器的时钟。计量保留已有总量，从下一份有效读数重新开始。见 [ADR-0115](../adr/0115-relay-check-time.md)。Runner 无法联系转发进程时显示不可用。Manager 失联时转发可继续运行。
2. 先提交预检 `preflight` 和运行检查 `healthcheck`，逐项处理。核对目标名、操作、配置摘要、申请 ID 和计划摘要。两项都属于本机状态检查，不发送业务流量。
3. 在独立的可信管理终端运行下面的命令。先从 `operator status` 核对申请，将核对过的完整申请 ID 和摘要分别赋给 Shell 变量 `id`、`digest`，再按需批准。每个申请单独处理。不接受的申请使用 `operator reject "$id" "$digest"`。

```sh
operator() {
  observer_compose exec manager observer-derp-manager "$@"
}
operator status
operator approve "$id" "$digest"
operator status
```

申请 10 分钟后失效。启停操作从批准起有 5 分钟确认期。停止会断开此中继上的连接。看到 `awaiting_commit` 后，在期限内复查服务状态和业务，再执行 `operator commit "$id" "$digest"`，核实 `completed`。不确认时，中继用自己的持久记录恢复试用前状态，重启不会刷新截止时间。只有状态和回执都核实后才会显示 `rolled_back`。若看到 `rollback_pending` 或 `reconciling`，先恢复通信并核对结果，不要重复批准或删除状态卷。

如果回退记录写入失败，中继先请求恢复试用前的状态，优先重试写入。请先检查专用卷空间和权限，尽量保持进程运行。尚未写入的回退决定仅存于内存。若进程已重启，应核对上次保存的试用、原截止时间及实际服务状态。写入失败不会产生成功回执。详见 [ADR-0114](../adr/0114-runner-rollback-write.md)。

### 验证实际转发

从同一 Tailnet 上**另一台**运行内核模式 Tailscale 的 Linux 设备，以能读取本机 LocalAPI 的普通用户运行已核验的同版本 `observer-derp`。把 `relay_ipv4` 设为面板里核对过的中继私网 IPv4。探测命令读取宿主机 LocalAPI 并限定到宿主机 Tailscale 接口，不能直接在只有独立用户态身份的中继容器里替代对端。

```sh
observer-derp probe "$relay_ipv4:33433"
```

通过时返回 `sessions=2`、`packets=2`、`bytes=2048` 及 `round_trip_ns` 字段。核对中继两侧字节和包数都有增长。两条独立会话都由同一台测试设备发起，各传一个 1 KiB 的随机帧。接收和转发计数分别增加 2048 字节。连接数可能在下次采样前回落为零。每次重新开启监听都会重新计数，比较前后增量时请先核对本轮监听的启动时间。

`round_trip_ns` 表示两个会话建立后，依次向对方发送并校验两帧的合计耗时，单位为纳秒。它包含两次经中继的收发和应用处理时间。业务连接的延迟、丢包率及实际路径需要从该连接的观测记录中查看。

### 在两台 Full 上对比私有中继

这是本地开发功能。Windows 和 Linux 可以任意搭配，两台都需要系统隧道。先独立确认候选设备已部署 Observer DERP。Server 无权远程启动，打开页面不发探测包。

1. 进入「私有中继 → 双端中继对比」，选择「生成本轮指令」。浏览器在本地生成一次性对照码，支持选中文字手动复制或下载 Linux 模板。
2. 两端使用同一码，在 5 分钟内分别测量相同的一到两个站点。不要粘贴密钥或登录链接。
   - **Windows Full** 需要桌面采集器已获批并运行。进入「诊断与版本 → 私有中继测量」，选择站点，勾选「为双端对照生成记录」，填写本轮对照码。点击「开始测量」，在系统提示框核对设备并确认。完成后 5 分钟内展开「查看双端对照记录」。测量中可取消或切换页面，不会停止采集。详见 [Windows 设计说明](../adr/0099-windows-private-survey.md)。
   - **Linux Full** 需要已确认安装并配置采集器。把指令模板里的 `RELAY_IPV4` 替换为已核对的 Tailnet IPv4，第二个地址用空格隔开。由本机管理员运行，按 Ctrl+C 取消。
3. 分别将两份 JSON 粘贴到两个输入框。Linux 使用输出末尾的最后一行。两边的候选顺序可以不同。浏览器仅在本页对比，不上传、不保存。记录可以关联本轮的设备，不能验证来源或时钟。完成后清空，下次重新生成对照码。

只测本机、不导出记录时，Windows 不勾选双端对照，Linux 使用 `sudo /opt/observer-full/bin/tailnet-observer survey --confirm RELAY_IPV4`。不接受本机、采集接收端、特殊地址、域名、自选端口或离线节点。只通过现有系统隧道访问 TCP 33433。本机管理员可放置 `%ProgramData%\Tailnet Observer\no-probes`（Windows）或 `/etc/tailnet-observer.no-probes`（Linux）标记文件，同时禁用 Full 重点链路回显、对端体检和本项测量。探测可能维持 NAT 映射或影响底层路径，不下发选路指令。

每个候选占用一次与回显共用的预算，中断不返还。同时最多两次，每小时最多 12 次，同一目标间隔至少 5 分钟。每站在 9 秒内只建立一对连接，最多 3 轮。每轮由**同一台设备**上的两条连接经中继互发 1024 字节，计时不含握手和身份核验。超时、缺少回应或低于计时精度都不能当成实测业务丢包或 0 毫秒。

只有各端均取得 3 个有效用时才将两端中位数相加后除以二。该估算假设路径对称，忽略排队和重传差异。它不能代表业务实测，也不能证明任一设备实际选用了该中继。具体限制和验收范围见 [ADR-0092](../adr/0092-local-relay-survey.md)。

若 A、B 对同一站点的任务窗口重叠，且两端都在首轮前或都在首轮核验中超时，页面会提示 [R11 线索](../adr/0097-paired-site-timeouts.md)。先复核两端起止时间和时钟，再看另一站点能否在两端都完成三轮。若失败只出现在一个候选，优先检查它的成员验证服务和两侧到站点的线路。若没有可用对照，共用的授权或网络也可能造成超时。该线索仅用于回看，不能证明站点宕机。

### 核对本期用量

登录私网面板的管理员可在「私有中继 → 设置配额」选择统计方向、每月起算日、固定 UTC 时差和 GiB 上限。默认按 UTC 自然月，仅统计转发出站，配额为 0 时不提醒。短月取当月最后一天，次月恢复设定日。更改口径会按保留的数据重算。70%、90% 和 100% 在本页提示，达到上限仍会转发。保存配额不会创建 Manager 申请。

开启私网面板的标准 Linux 服务每 20 秒从本机 Manager 读取一次，关闭浏览器后继续。它只累计同一节点、同一配置修订中连续两次有效读数的增量。监听重启、计数回退、明确中断或超过 90 秒时重新建立基线。跨起算点的区间不拆分，可能漏计新周期最初几秒。覆盖率按本期已经过时间计算。无连续记录时显示「—」，旧记录不能当作当前用量。配置修订变化后请重新检查配额。

- 页面上方的接收和转发计数只覆盖本轮监听。本期用量包含选路探测，双向统计会把接收、转发分别计入。物理网卡开销和供应商计费量未知，请与供应商账单分开核对。
- 接收端私有目录下的 `relay-usage.sqlite` 单独保存配额和最近 35 天的 15 分钟增量。备份或迁移时按同一接收端作用域单独备份。缺少此文件时从新基线开始，无法从监控历史还原站点总量。读数暂不可用时检查 Manager 套接字和该文件权限，现有中继不受影响。

参见 [ADR-0091](../adr/0091-private-relay-usage.md) 和 [PRD](../../PRD.md) T50、AT22。

### 对比调整前后的链路

在私网面板进入节点详情，打开业务链路的路径历史，选择“DERP 前后对比”。按本地时间选择调整发生的那一分钟，再选择前后各 1、3、6、12、24 或 72 小时。两个区间都要落在最近 7 天内。服务端同时读取同一采集器、同一对端的两段历史。

先看覆盖率。计数中断、重置或跨过分界点的增量都不会被拆分计入。选路占比以已知时长为分母，流量占比使用所有 DERP 的实测字节，不能据此认定某台中继实际承载了这些字节或带来了改善。

中继 RTT 只采用明确走 DERP 的 Disco 回应。探测记录不含每次回复的区域，不能用设备的首选区域或相邻时刻的选路补齐。即使多条链路延迟同时升高，也不足以触发 [PRD 第 6.7 节](../../PRD.md) 的 R05。ICMP 和被动心跳单独统计。横线表示证据不足。

## 增加一台受管中继

示例在两台不同的 Linux 主机上运行。第一台保留原有默认组合，第二台只启动中继和主动拉取任务的 Runner。双方先拉取经核验的同一份 DERP 镜像，各自设置 `images`。示例使用普通 Linux Docker 的 UID 映射，采用其他映射时请在宿主机核对有效属主。使用新的专用状态目录，已有同名目录时停止并检查。不要复制、同时打开或跨角色共用入网状态。

### 1. 管理端

保持 `core` 在线并复用第一台的 Compose 项目名。下面只生成管理桥的应用身份和公开绑定信息。临时值 `unpaired` 用于解析配置，不能用它启动桥。这里和下文的目录创建步骤仅适用于新安装。目录已存在时先停下检查。

```sh
export OBSERVER_BRIDGE_STATE=/var/lib/observer-link/bridge
test ! -e "$OBSERVER_BRIDGE_STATE" &&
  sudo install -d -m 0700 -o 10007 -g 10007 "$OBSERVER_BRIDGE_STATE"
hub() (
  unset OBSERVER_SERVER_IMAGE OBSERVER_DERP_IMAGE
  docker compose --env-file "$images" -p "$project" \
    -f deploy/docker/compose.yml -f deploy/docker/compose.bridge.yml "$@"
)
OBSERVER_RUNNER_PIN=unpaired hub run --pull never --rm --no-deps bridge identity host manager
```

把最后一行输出的管理桥公开身份通过可信渠道交给第二台的管理员。格式为 `名称@私网IPv4@设备标识摘要@应用公钥`。若首行名称不是 `manager`，请停下检查。下文的两次 `read` 只填写核对过的公开身份。不要填写 Auth Key、私钥或 OAuth 凭据。

### 2. 第二台只登录一次

在第二台 Linux 主机的私密终端运行。为站点设置唯一的逻辑名，这里用 `west`。不要与 `primary` 或 `manager` 重名。先执行到 `read` 这一行为止，粘贴管理桥的公开身份并回车，再执行其余命令。使用已有节点时跳过最后的登录命令。

```sh
export OBSERVER_RELAY_NAME=west
export OBSERVER_PULL_STATE=/var/lib/observer-link/pull
test ! -e "$OBSERVER_PULL_STATE" &&
  sudo install -d -m 0700 -o 10005 -g 10005 "$OBSERVER_PULL_STATE"
site() (
  unset OBSERVER_DERP_IMAGE
  docker compose --env-file "$images" -p observer-west \
    -f deploy/docker/compose.relay.yml "$@"
)
read -r OBSERVER_MANAGER_PIN
export OBSERVER_MANAGER_PIN
site up -d --pull never derp
site exec derp observer-derp login-web "$OBSERVER_RELAY_NAME"
```

浏览器选择与管理端相同的 Tailnet，批准一个设备。以终端确认登记为准。也可在首次入网时将 `login-web` 换成 `login`，按隐藏提示输入专属的短期单次 Tailscale Auth Key。只选一种方式。私密终端不应录屏或写日志，链接和密钥不要放入命令参数、环境变量、工单或镜像。若已泄露密钥，请在[官方管理页](https://tailscale.com/admin/settings/keys)撤销并复查其登记的设备。

私有中继最多等待一分钟获取并交付首张登录页。这一分钟计入浏览器入网的八分钟总时限。调用方设置了更短的期限时按较早的时间结束。恰好到期才收到的结果也会拒绝。如果终端提示超时，请先核对设备列表和本机登记状态，再决定是否重试。本机登记失败时，浏览器里批准的设备仍可能保留。

等待中继上线，再生成 Runner 独立的应用身份。Runner 只通过本机套接字读取本机公开身份，不能入网或访问 VPN 状态。若中继尚未就绪，先核对它的登记和管理端公开身份，再重试这条只输出公开绑定的命令。

```sh
site run --pull never --rm --no-deps pull identity shared \
  "$OBSERVER_RELAY_NAME" "$OBSERVER_MANAGER_PIN"
```

### 3. 互相绑定

将第二台的公开身份传回管理端，核对逻辑名为 `west`，地址与该中继一致。只需要在 Tailnet 内允许这台中继访问管理端 TCP 33434、指定测试设备访问中继 TCP 33433。管理端确认没有未结束的操作后，在 `read` 提示处填入 Runner 公开身份，然后启动桥。Manager 会短暂重建。

```sh
read -r OBSERVER_RUNNER_PIN
export OBSERVER_RUNNER_PIN
hub up -d --no-deps --pull never manager bridge
hub exec manager observer-derp-manager status
```

最后在第二台执行以下命令。

```sh
site up -d --pull never pull
```

在第一台管理页确认 `primary` 和 `west` 都有新的回执，再复测收发和管理。更换节点、地址或应用身份后，应先核实变化原因，再更新双方的公开绑定。若未完成确认，暂时中断管理也不会取消试用截止时间。

## 兼容部署

已为主中继单独入网时，在原项目中改用 [compose.independent.yml](../../deploy/docker/compose.independent.yml) 代替默认组合。已独立登记管理桥时配套使用 [compose.bridge-independent.yml](../../deploy/docker/compose.bridge-independent.yml)。原来的双节点远端保留 [compose.relay-dual.yml](../../deploy/docker/compose.relay-dual.yml)，维持转发和 Runner 两份网络身份与原有的绑定。独立模式便于分别撤销两个节点。

保留已有的项目名、卷、绑定目录、逻辑名和公开身份，已登记实例无需重新登录。不要将双节点的 Runner 目录挂给单节点版本。若要改部署模式，应先完成或回退当前试用，备份后用全新的状态目录和节点重新绑定，验收成功再决定哪些旧节点可以撤销。

## 单独备份 Manager 历史

在 Linux 上使用 Manager 专用账号和前文定义的 `operator`。先处理完申请、试用和回退核对。下面的命令在本机运行，无需联网。面板和 Runner 都没有这个入口。

```sh
operator control-backup create
```

把回执中 64 位的 `id` 单独保管，核对时将它赋给 `snapshot_id`。在 Manager 状态卷中找到对应的 `history-<id>.json`，另存一份受保护的副本。目录权限为 0700，文件权限为 0600，所有者均为 Manager 账号。ID 用于核对内容完整性，无法防范同时替换文件和 ID 的人。

```sh
operator control-backup verify "$snapshot_id"
operator control-backup restore-copy "$snapshot_id"
```

第二条命令只在 `/var/lib/observer-manager` 下新建 `control-<id>.restore`，不会覆盖 `control.json`。遇到同名文件时停止。若已经成功，请保留原副本和 ID。写入或读回失败时先检查已有文件。

副本保留已结束的计划和有限的审计历史，清除端点、计数和旧健康报告。站点需重新上报，新操作仍需独立批准。若准备启用副本，先停写并分别核对当前 Manager、Runner 和转发服务的记录。仍有试用未结束或状态不明时保留原状。这个快照无法恢复身份、配置、防重放记录、未决回退或 Server 数据库。详见 [ADR-0108](../adr/0108-manager-history-backup.md)。

## 退出和恢复

先让正在试用的操作完成确认或回退。停用第二台时执行 `site stop pull derp`。若要撤掉桥，在第一台执行 `hub stop bridge`，再用原始默认 Compose 恢复原 Manager 配置。保留状态和历史记录。备份时停止对应写入进程，分别保留 manager-state、derp-state 和两个专用绑定目录的所有者与 0700 权限。不要恢复旧的 Unix 套接字。撤销设备和删除状态是单独的操作，退役前先核对服务依赖。
