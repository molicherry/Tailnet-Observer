[English](README.en.md) | [简体中文](README.md) · [项目首页](../../docs/zh-CN/README.md)

# 用 Docker Compose 部署 Tailnet Observer

默认使用 **Server 和 DERP 两个镜像**。一台主机启动五个容器，只需为 `core` 登录一次。`server`、`derp` 复用 Full 的网络身份，各自保存应用状态。`manager` 和 `runner` 只使用本机套接字。面板随 Server 提供，所有容器均不发布宿主端口。

> **开发预览** · 首次配对还需要同一 Tailnet 上一台可信的 **Windows x64** 设备作为面板读取端。暂时没有发布镜像时直接[本地构建](#本地构建)。推送代码不会自动发布镜像。

[准备镜像](#准备镜像) · [默认合装](#默认合装) · [首次配对](#配对-windows-读取端) · [打开面板](#打开面板) · [排查问题](#排查问题) · [更新与回退](#更新与回退)

## 选一种部署方式

| 目标 | Compose 配置 | 会发生什么 |
| --- | --- | --- |
| [合装 VPN、面板和私有中继](#默认合装) | [compose.yml](compose.yml) | 面板可开启本机采集，管理员可查看中继和提交管理申请 |
| [只要独立接收端](#独立-server) | [compose.server.yml](compose.server.yml) | `server` 以独立身份入网，无需 TUN 或宿主 VPN |
| [为已有接收端增加 Full 节点](#增加-full-采集器) | [compose.full.yml](compose.full.yml) | 新建 VPN 节点，用 `collector` 向另一台 Server 上报 |
| [采集已有容器的状态](#增加-lite-采集器) | [compose.lite.yml](compose.lite.yml) | `lite` 复用指定 Tailscale 容器的网络和 LocalAPI 目录卷 |

容器内的 VPN 仅服务该组合。已有 [Linux Full 开发 ZIP](../full/README.md) 的用户按包内说明操作，该包仅含 amd64 程序。如果要让 Linux 宿主机上其他程序也能使用 VPN，或复用宿主机原有的节点，请选[原生安装](../../docs/SYSTEMD.md)。不要挂载宿主机的 VPN 状态、Docker 管理套接字或使用宿主网络。`compose.example.yml` 仅用于架构说明。

## 开始前

- 在 Linux amd64 或 arm64 上使用 Docker Engine 和 Compose v2。合装要求 `/dev/net/tun`、`NET_ADMIN`、`NET_RAW` 以及支持 `pid: service:core` 的 Compose。只有核心容器获得这些设备与能力。
- 准备 Git 和一份包含所选 Compose 文件的可信源码。以下 Shell 命令从仓库根目录、同一个私密终端分段执行。先检查目标 Docker 环境，使用空闲的项目名和新卷。遇到错误先停下。
- Windows 读取端需已登录官方 Tailscale。按网络访问策略允许该节点和计划上报的设备连接接收端的 Tailnet IPv4 TCP `8080`。无需发布宿主机端口。这里使用默认私网 HTTP，若需[自有证书 HTTPS](../../docs/PRIVATE-RUNTIME.md)，须在首次配对前另行准备。
- 登录链接、配对行和令牌只在可信交互终端内处理，不写进日志、工单、环境文件或 CI。不要提供 `TS_AUTHKEY` 等隐式登录变量。

若还没有源码，把 `COMMIT_SHA` 换成已核验、包含这些 Compose 文件的 40 位提交号。已有对应源码可跳过这段。

```sh
git clone --no-checkout https://github.com/molicherry/Tailnet-Observer.git
cd Tailnet-Observer
git switch --detach COMMIT_SHA
```

在仓库根目录核对当前版本和 Docker 目标环境。

```sh
docker compose version
docker context show
git rev-parse HEAD
```

## 准备镜像

选择下列一种来源。两条路径最后都会设置 `images` 变量。开发镜像仅用于隔离验证。生产使用前应从独立可信渠道核对发布公钥，验证清单签名、`IMAGES.json` 摘要和对应平台的实机验收结果。切换终端后，按原路径恢复该变量和下文的 Compose 函数。

### 使用 GHCR 镜像

1. 找到与所选提交匹配、已成功运行的 [GHCR development images 工作流](../../.github/workflows/ghcr.yml)。下载 `ghcr-<40 位提交号>-<运行尝试号>`，将 `images.env` 和 `IMAGES.json` 放在仓库的 `build/ghcr/` 内。核实运行来源和提交，确认使用同一提交的 Compose 文件。
2. 对照 `IMAGES.json` 逐项核对 `images.env` 的两个 `ghcr.io/molicherry/tailnet-observer/...@sha256:...` 引用。使用多平台父索引摘要。私有包需要读取权限，凭据交给 Docker 凭据存储。没有 `latest` 标签。
3. 在本机执行下面两行，然后跳到[准备 Windows 读取端](#准备-windows-读取端)。没有经过核验的产物时，使用下面的源码方案。

```sh
images=./build/ghcr/images.env
test -r "$images"
```

### 本地构建

准备 Git、Go **1.27.5**、Node.js **24**、npm 和 Docker Buildx。首次构建需要访问 npm、Go 模块源、基础镜像和 Debian 软件源。选用干净的工作区，确保 `build/image-input` 和 `build/local-images.env` 尚不存在。

```sh
npm --prefix web ci --ignore-scripts --no-audit
npm --prefix web run build
go run -mod=readonly ./scripts/build-linux-full -docker-dir image-input
```

上一步重放固定的上游补丁，检查 Linux 两个架构的静态程序，生成仅含白名单程序、摘要和许可文件的构建目录。下面只为本机架构[构建并加载](https://docs.docker.com/reference/cli/docker/buildx/build/)两个本地镜像，不向仓库推送。不要把源码根目录作为 Docker 构建上下文。

```sh
(
  set -euC
  case "$(uname -m)" in
    x86_64) platform=linux/amd64 ;;
    aarch64|arm64) platform=linux/arm64 ;;
    *) exit 1 ;;
  esac
  revision=$(git rev-parse --short=12 HEAD)
  tag="local-$revision"
  observer_build_image() {
    docker buildx build --load --platform "$platform" \
      --file deploy/docker/Dockerfile --target "$1" \
      --tag "tailnet-observer/$2:$tag" build/image-input
  }
  observer_build_image server observer-server
  observer_build_image derp observer-derp
  cat > ./build/local-images.env <<EOF
OBSERVER_SERVER_IMAGE=tailnet-observer/observer-server:$tag
OBSERVER_DERP_IMAGE=tailnet-observer/observer-derp:$tag
EOF
)
images=./build/local-images.env
```

### 准备 Windows 读取端

已有同一构建的可信 `observer-lite.exe` 可直接使用。否则在同一份源码的 Linux 终端交叉编译。需要 Go 1.27.5、GNU `sha256sum` 和未占用的输出路径。

```sh
(
  set -eu
  mkdir -p build
  test ! -e build/observer-lite.exe
  cd integrations/tsnetserver
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOAMD64=v1 \
    go build -mod=readonly -trimpath -buildvcs=false -tags=ts_omit_logtail \
    -ldflags='-s -w' -o ../../build/observer-lite.exe .
  sha256sum ../../build/observer-lite.exe
)
```

通过可信通道把程序传到 Windows 本地专用目录。在该目录用日常 Windows 账号打开 PowerShell，比对两端摘要，保留窗口用于配对。请勿复制已有配对目录。

```powershell
Get-FileHash -Algorithm SHA256 .\observer-lite.exe
```

## 选择并检查配置

在 Linux 终端定义以下函数，随后仅执行一种部署方式。它使用当前选择的 `images`、`project` 和 `stack`。按 [Compose 变量优先级](https://docs.docker.com/compose/how-tos/environment-variables/variable-interpolation/)，已导出的同名变量会覆盖镜像文件。函数仅在子 Shell 中清除这两个变量，不改变当前终端的设置。

```sh
observer_compose() (
  set -eu
  unset OBSERVER_SERVER_IMAGE OBSERVER_DERP_IMAGE
  docker compose --env-file "$images" -p "$project" -f "$stack" "$@"
)
```

### 默认合装

```sh
test -c /dev/net/tun
project=observer-combined
stack=deploy/docker/compose.yml
observer_compose config --images
```

确认 TUN 存在，输出中只有预期的 `observer-derp` 和 `observer-server`。GHCR 部署需先拉取，本地构建跳过此命令。

```sh
observer_compose pull
```

启动核心，根据终端提示在 Tailscale 官方页面登录，与读取端选择同一 Tailnet。确认最后一行返回该容器节点的私网 IPv4。如需密钥入网，仅将第二行换成 `observer_compose exec core tailnet-observer login-key`。在无回显提示里输入专属 Tailscale Auth Key，保持交互终端，勿在命令、环境或文件中附带密钥。

```sh
observer_compose up -d --pull never core
observer_compose exec core tailscale up
observer_compose exec core tailscale ip -4
```

首次部署时运行下条命令，看到等待 Windows 配对请求的提示后，跳到[配对 Windows 读取端](#配对-windows-读取端)。这里的 `host` 指组合内的 Full 核心。已配对的实例直接[启动服务](#启动服务)，无需重新初始化。

```sh
observer_compose run --rm --pull never server \
  server-init /var/lib/observer-server --mode host
```

### 独立 Server

仅当选择独立节点时使用。此配置只需要 `observer-server`，无需启动 `core`。

```sh
project=observer-server
stack=deploy/docker/compose.server.yml
observer_compose config --images
```

确认镜像引用，使用 GHCR 时执行 `observer_compose pull`。首次部署时运行下条命令，再按下一节配对。已配对时直接[启动服务](#启动服务)。如需用新节点密钥，在下一条命令末尾追加 `--auth-key`，等待无回显输入提示。此选项只适用于首次初始化独立节点。

```sh
observer_compose run --rm --pull never server \
  server-init /var/lib/observer-server --mode standalone
```

## 配对 Windows 读取端

在 Linux 端保持 `server-init` 前台运行。使用交互终端，勿加 `-T` 或重定向输入输出。在 Windows PowerShell 里执行以下命令。目录由程序创建，已有配对请先查看[重新绑定指南](../../docs/SERVER-MODES.md#4-保持原客户端目录并更换接收端)。

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\observer-lite.exe lite-init $dir
```

| 顺序 | 操作 |
| --- | --- |
| 1 | Windows → Linux，传递 `TOP1W.` 整行 |
| 2 | 独立模式按提示在同一网络批准新节点或在终端输入密钥。默认合装的接收端和中继都复用 Full 的登录 |
| 3 | Linux → Windows，传递 `TOP1L.` 整行，保留空格后的校验值 |
| 4 | Windows → Linux，传递 `TOP1OK.` 整行，等两边都显示成功后再继续 |

首次配对限时 20 分钟，其中入网授权最多等待 10 分钟。若中断，先核对[已有状态](../../docs/PRIVATE-RUNTIME.md#双终端首次绑定)，不要反复初始化或删卷。

## 启动服务

在刚才的 Linux 终端执行。合装应看到 `selected=host`，独立应看到 `selected=standalone`。确认 `pending=none`、`failed=none`。

```sh
observer_compose up -d --pull never
observer_compose ps
observer_compose exec server observer-server server-mode /var/lib/observer-server status
```
**仅默认合装**。等待约两个拉取周期（20 秒），核对 `primary` 的 `state` 为 `running`，`seen` 和 `checked` 持续更新。无需给中继再次登录。

```sh
observer_compose exec manager observer-derp-manager status
```

已有独立中继身份时，请保留原项目名和卷，选择 [compose.independent.yml](compose.independent.yml) 代替默认文件，先核对绑定。两种模式不能互换身份目录。第二台机器只需一个中继节点，见[多机操作](../../docs/zh-CN/PRIVATE-DERP.md#增加一台受管中继)。

部署中继后，现有流量仍走原有路径。要让指定连接使用中继，需在[两端 Full 上单独选择](../../docs/zh-CN/PRIVATE-PATH.md)。观察比较结果，并确认所选中继的收发包数随通信增长。

中继只在已验证的 Tailnet 地址上接受 TCP 33433。按最小范围在网络内允许测试设备访问。管理端无网络端口。不要使用公网映射、Tunnel、外部 STUN 或修改官方 DERP Map。面板操作见[私有中继指南](../../docs/zh-CN/PRIVATE-DERP.md)。

在 Windows 配对窗口中执行，保持前台采集运行。重新打开终端时须先按配对时的路径恢复 `$dir`。

```powershell
.\observer-lite.exe lite-check $dir
if ($LASTEXITCODE -eq 0) { .\observer-lite.exe lite-run $dir }
```

## 打开面板

看到 `Lite snapshot acknowledged` 后，在同一用户、同一程序目录另开一个 PowerShell 窗口。核对浏览器直连私网地址，避免代理改变请求来源。

```powershell
$dir = Join-Path $env:LOCALAPPDATA 'TailnetObserverLite'
.\observer-lite.exe lite-status $dir
$url = .\observer-lite.exe lite-web $dir
if ($LASTEXITCODE -eq 0 -and $url) { Start-Process -FilePath $url }
```

首次建号时，查看自己打开的浏览器页面。把下面的 `BROWSER_FINGERPRINT` 替换为页面显示的 **32 位十六进制指纹**，在 Linux 终端运行。容器默认已经使用服务账号，无需 `sudo`、`runuser` 或切换到 root。

```sh
observer_compose exec server observer-server \
  web-approve /var/lib/observer-server BROWSER_FINGERPRINT
```

1. 回到原浏览器创建管理员账号。浏览器申请和管理授权均有时限，重启 Server 后原会话会失效。
2. 在「网络概览」看采集状态。等一个上报周期后再次执行 `.\observer-lite.exe lite-status $dir`，核对采样与接收时间均已推进。默认周期 30 秒。
3. **合装**可在「设置 → 接收端本机采集」中选择 Full 并用管理员密码确认，等两个连续样本后再看流量。不要再启动向自身上报的采集容器。独立 Server 在「采集器」中接入其他节点。

## 向已有接收端增加设备

下面两种方式部署在**另一个节点**上。使用新的终端和独立项目，准备同版本镜像，重新设置 `images` 并定义[上面的函数](#选择并检查配置)。从接收端「采集器 → 添加采集器」核对地址、接收端节点 ID 和 Tailnet ID，替换相应占位符。每台采集器只获得上报权限。

### 增加 Full 采集器

```sh
project=observer-full
stack=deploy/docker/compose.full.yml
observer_compose --profile monitor config --images
```

核对 `core` 和 `collector` 均使用 `observer-server`。GHCR 部署先执行 `observer_compose --profile monitor pull`。启动核心并登录相同的 Tailnet。

```sh
observer_compose up -d --pull never core
observer_compose exec core tailscale up
observer_compose exec core tailscale ip -4
```

把 `COLLECTOR_NODE_ID` 替换为**新 Full 节点**的稳定 ID。若已有采集器能看到该设备，可在「节点列表」中核对。先检查本机身份、网卡和核心。

```sh
observer_compose --profile monitor run --rm --pull never collector \
  full-inspect COLLECTOR_NODE_ID TAILNET_ID
```

检查通过后向**接收端**提交申请，`SERVER_NODE_ID` 填写接收端的节点 ID。

```sh
observer_compose --profile monitor run --rm --pull never collector \
  full-join /var/lib/observer-writer/profile SERVER_IP SERVER_NODE_ID TAILNET_ID
```

在面板核对申请 ID、节点与模式，10 分钟内批准。随后启动采集器，确认首报。仅停采可执行 `observer_compose --profile monitor stop collector`，核心继续运行。

```sh
observer_compose --profile monitor up -d --pull never collector
observer_compose --profile monitor ps
```

### 增加 Lite 采集器

目标容器需运行内核模式 Tailscale 并拥有 `tailscale0`。下方两个变量分别填写现有容器名和它挂载在 `/run/tailscale` 的**命名卷**。确认 UID 10003 可以执行所需的只读 LocalAPI 请求。只读挂载本身不能限制套接字可调用的方法。

```sh
project=observer-lite
stack=deploy/docker/compose.lite.yml
export TAILSCALE_CONTAINER=EXISTING_CONTAINER
export TAILSCALE_API_VOLUME=EXISTING_SOCKET_VOLUME
observer_compose config --images
```

核对 `observer-server`。GHCR 部署先执行 `observer_compose pull`，然后提交申请。

```sh
observer_compose run --rm --pull never lite \
  lite-join /var/lib/observer-lite SERVER_IP SERVER_NODE_ID TAILNET_ID
```

核对并批准申请后启动 Lite，确认上报时间推进。

```sh
observer_compose up -d --pull never lite
observer_compose ps
```

## 排查问题

| 现象 | 先检查 |
| --- | --- |
| 镜像拉不到或提示变量缺失 | 检查工作流是否成功、包读取权限、`images` 的路径和 `config --images` 输出。无交付时走本地构建 |
| `core` 启动失败或无私网地址 | 检查 Linux TUN、核心容器权限、登录和设备批准。不能提供 TUN 时可选独立 Server |
| 初始化提示需要可信终端 | 使用支持 TTY 的私密终端运行 `docker compose run --rm`，不通过管道或后台任务配对 |
| 宿主身份校验失败 | 确认 `core` 在线，使用同版 Compose，共享其网络、PID 和 LocalAPI 目录，保留 `init: true`。不要改成特权模式 |
| `peer rejected` 或浏览器打不开 | 用原配对的 Windows 节点运行 `lite-web`，核对网络策略和浏览器代理。不要访问 `localhost:8080`、主机公网 IP 或映射端口 |
| 浏览器授权失败 | 确认项目和模式正确、Server 已启动，使用当前页面指纹和容器默认账号。已建号时直接登录 |
| 看见设备却没有收发计数 | Lite 不提供流量计数。检查 Full 是否已授权并收到连续样本，以及「按用途查看流量」的混合链路筛选 |
| 中继未就绪 | 核对 `core` 已上线、`derp` 可以核实本机身份、`manager` 和 `runner` 正在运行。使用独立模式时另查中继登记。接收端可继续监控 |

### 监控库空间（开发版）

私网管理员可在「设置 → 监控库空间」查看监控库、写入日志和待回写量。在 Compose 的 `server.environment` 中可分别设置 `OBSERVER_SERVER_DB_MIB` 和 `OBSERVER_SERVER_WAL_MIB`，重建接收端容器后生效。默认不设置。范围、长读和写满时的处理见[空间保护](../../docs/SYSTEMD.md#监控库空间和写入保护)。请另留账号库、备份和临时文件空间。

## 更新与回退

| 卷 | 保存的内容 | 所属账号 |
| --- | --- | --- |
| `server-state` | 接收端身份、配对信息、授权、账户和历史 | UID 10002 |
| `vpn-state` | 容器内 Full 的 VPN 身份 | root，仅 `core` |
| `writer-state` / `lite-state` | 向其他接收端上报的配置和队列 | 分别为 UID 10001 / 10003 |
| `local-api` | 套接字目录，Lite 组合使用外部卷 | 由对应核心管理 |
| `derp-state` | 中继的网络绑定和回退记录。仅独立入网时包含 VPN 身份 | UID 10006 |
| `manager-state` | 审批记录和状态 | UID 10004 |
| `manager-ipc` / `relay-ipc` | 两个只包含套接字的目录，不作为身份备份 | 分别为 UID 10004 / 10006 |

各私有状态目录归对应服务账号所有，权限保持为 `0700`。套接字目录单独管理。

1. 先确认中继没有待确认、回退或待核实的操作。保留原提交、镜像引用、Compose 文件和项目名。暂停写入并停止对应服务，为持久卷做一致备份，保留属主和权限。`observer_compose stop` 也会停止合装节点的 VPN。独立 Full 采集器项目用 `observer_compose --profile monitor stop`。需预留独立管理通道。切勿用 `down -v` 清理数据。
2. 用新配置核对摘要和目标项目。合装时核心与 Server 必须同版。重建核心后同步重建共享其命名空间的服务。已配对的实例不要再次运行 `server-init`。
3. 复查接收端身份、面板登录、原历史和两批连续样本。失败时先停新实例，恢复成套的旧程序及匹配的状态备份。不要同时启动同一身份的两个副本。
4. 若要**更换接收端身份**，另按[切换与重新绑定](../../docs/SERVER-MODES.md)操作。历史、账号和队列按身份隔离，切回原身份后可查原历史。

## GitHub Container Registry 开发镜像

以下供维护者使用。依据 [PRD](../../PRD.md) 第 11.3 节、D02、D04、D06、D10、T27、T40、T55–T57、A05 及 [ADR-0063](../../docs/adr/0063-container-platforms.md)、[ADR-0072](../../docs/adr/0072-local-collection-and-rebind.md)。

- 受保护的 `main` 当前提交最近一次主干推送 CI 全部通过后，维护者可手动运行 **GHCR development images**。建议为 `ghcr-development` 环境设置主干限制及独立审批。核对 [GHCR 访问权限](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)，仅发布作业需要包写权限。
- `observer-server` 与 `observer-derp` 各发布一份 Linux amd64 和 arm64 索引，路径为 `ghcr.io/molicherry/tailnet-observer/<镜像名>:sha-<40位提交号>`。独立 Full 与 Lite 配置复用 Server 镜像，保留各自入口、运行账号和状态目录。没有 Docker Hub 副本。
- 两个镜像共用的构建阶段将[项目许可证](../../LICENSE)、[版权声明](../../NOTICE)及随附的第三方许可复制到 `/usr/share/doc/tailnet-observer/licenses/`。CI 在构建前核对 `LICENSE` 和 `NOTICE` 与目标提交的文件逐字节一致。
- 构建和发布作业分别复核主干 CI 回执与 OCI 目录，再通过 [Skopeo](https://github.com/containers/skopeo/blob/main/docs/skopeo-copy.1.md) 保留多架构摘要并逐一回读。相同标签只允许相同摘要。两次推送分别执行，部分成功时优先使用原产物重试失败作业，勿覆盖原标签。
- Git 标签不触发开发镜像发布。正式候选需核实签名、许可证、对应源码、物料清单和实机测试。Manager 的本机审批入口随 DERP 镜像交付。详见[完整发布矩阵](../../docs/RELEASING.md#docker-怎么计数)。

### GitHub CI 中的实际镜像验收

镜像清单按架构核对八个程序。Runner 当前只链接主模块与 Go 标准库。CI 和 GHCR 在受信任的源码根目录用 `phase3-bom -runner-rebuild "$arch"` 离线核对依赖并重建 Runner，要求程序字节完全一致。复核清单时会再次重建，普通模式仍拒绝空模块表。这些开发清单不替代签名及许可核对。见 [ADR-0109](../../docs/adr/0109-runner-build-inventory.md)。

[Linux 任务](../../.github/workflows/ci.yml)使用双架构 Buildx 构建器、GNU tar 和 Compose v2，在隔离运行器上使用[本地构建](#本地构建)第一步生成的目录。下面的示例命名空间无法拉取，仅演示如何导出并回读 [OCI 目录](https://docs.docker.com/build/exporters/oci-docker/)。

```sh
node scripts/ci/docker.mjs build image-input image-output registry.example.invalid/observer v0.0.0-beta.1
node scripts/ci/docker.mjs verify image-input image-output registry.example.invalid/observer v0.0.0-beta.1
```

`build` 校验输入白名单，在新目录 `build/image-output/` 中生成两个双架构索引，不向本机镜像库或注册表写入。`verify` 复核索引、平台清单、配置、层摘要、运行账号、入口参数和程序字节。CI 校验六种 Compose 配置和十六份程序 SBOM。`IMAGES.json` 使用 `observer-images-v1`，记录命名空间、标签、父索引和各平台子摘要。发布前还须按[候选制品流程](../../docs/CI.md#本地核验候选制品)核验真实产物。
