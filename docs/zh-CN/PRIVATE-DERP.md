[English](../PRIVATE-DERP.md) | [简体中文](PRIVATE-DERP.md)

# 在同一 Tailnet 内运行私有中继

适用范围为 [PRD](../../PRD.md) D06、D10、T26、T40、T46、T52、T53、T69、T70、T76、T80 及 [ADR-0086](../adr/0086-derp-product-boundary.md)。当前为开发预览。

**先看能做什么。** 当设备已能通过 Tailnet 互相访问时，Observer 可以在这条加密连接上传递 DERP 帧。中继只接受通过本地身份核对的成员，拒绝共享给本网络的外部设备。浏览器可查看状态、连接数和转发量、提交操作申请。批准和确认由另一进程的本机管理员完成。

**使用限制。** 这项服务不能在底层 Tailnet 断开时帮设备首次入网。它不会修改 Tailscale Policy 或 DERP Map，普通 Tailscale、Windows Full 和 Android Full 的业务连接也不会因为部署而改道。路径质量择优和用户手动切换暂未实现。转发测试只证明这条私有服务可以工作，不能证明某段业务流量已走这里或性能更好。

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

1. 在「私有中继」确认 `primary` 最新的进程状态。Runner 约每 10 秒拉取一次。超过 45 秒的旧报告只作参考。Runner 无法联系转发进程时显示不可用。Manager 失联时转发可继续运行。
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

### 验证实际转发

从同一 Tailnet 上**另一台**运行内核模式 Tailscale 的 Linux 设备，以能读取本机 LocalAPI 的普通用户运行已核验的同版本 `observer-derp`。把 `relay_ipv4` 设为面板里核对过的中继私网 IPv4。探测命令读取宿主机 LocalAPI 并限定到宿主机 Tailscale 接口，不能直接在只有独立用户态身份的中继容器里替代对端。

```sh
observer-derp probe "$relay_ipv4:33433"
```

通过时返回 `sessions=2`、`packets=2`、`bytes=2048` 及 `round_trip_ns` 字段。核对中继两侧字节和包数都有增长。两条独立会话都由同一台测试设备发起，各传一个 1 KiB 的随机帧。接收和转发计数分别增加 2048 字节。连接数可能在下次采样前回落为零。每次重新开启监听都会重新计数，比较前后增量时请先核对本轮监听的启动时间。

`round_trip_ns` 表示两个会话建立后，依次向对方发送并校验两帧的合计耗时，单位为纳秒。它包含两次经中继的收发和应用处理时间。业务连接的延迟、丢包率及实际路径需要从该连接的观测记录中查看。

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

## 退出和恢复

先让正在试用的操作完成确认或回退。停用第二台时执行 `site stop pull derp`。若要撤掉桥，在第一台执行 `hub stop bridge`，再用原始默认 Compose 恢复原 Manager 配置。保留状态和历史记录。备份时停止对应写入进程，分别保留 manager-state、derp-state 和两个专用绑定目录的所有者与 0700 权限。不要恢复旧的 Unix 套接字。撤销设备和删除状态是单独的操作，退役前先核对服务依赖。
