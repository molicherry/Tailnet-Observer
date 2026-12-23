# Docker 多架构构建与私网部署

依据 [PRD v1.4](../../PRD.md) 第 11.3 节、D02、D04、D06、D10、T27、T40、T55–T57、A05 及 [ADR-0063](../../docs/adr/0063-container-platforms.md)。
同机部署依据 [ADR-0072](../../docs/adr/0072-local-collection-and-rebind.md)。先核对目标提交的 [GHCR 工作流](../../.github/workflows/ghcr.yml)是否已成功交付。合入代码或推送分支不会发布镜像，示例地址不可拉取。原有 [Linux Full 开发 ZIP](../full/README.md) 只含 amd64 程序，在解压目录按原说明使用。

## 先选用途

| 要做什么 | 镜像名与 Compose 文件 | 权限和数据 |
|---|---|---|
| 默认在一个节点上使用 Full 与接收端 | `observer-full-core` 和 `observer-server` · [合装](compose.yml) | 一个 Full VPN 身份。Server 仅在组合内共享网络与 PID 命名空间，UID 10002，只读挂载本地接口，独占自己的状态卷 |
| 部署带面板的独立接收端 | `observer-server` · [server](compose.server.yml) | UID 10002，以独立 tsnet 身份入网。私有卷挂在 `/var/lib/observer-server` |
| 保留已有的 Linux 容器版 Tailscale | `observer-agent-lite` · [lite](compose.lite.yml) | UID 10003，复用指定容器的网络和 LocalAPI 目录。独立卷挂在 `/var/lib/observer-lite` |
| 新建隔离 Full 节点 | `observer-full-core` 和 `observer-agent-full` · [full](compose.full.yml) | 只有核心使用 TUN、NET_ADMIN、NET_RAW 和 VPN 状态卷。采集器 UID 10001，独立保存 `/var/lib/observer-writer/profile` |

每个镜像使用同一项目标签，包含 `linux/amd64` 和 `linux/arm64`。[Docker 根据主机架构选择平台](https://docs.docker.com/build/building/multi-platform/)。Full 的两个镜像分别承担 VPN 和采集，必须同版配对。Lite 与 Full 采集器共用私网运行程序，默认命令、账户和卷独立。
DERP Manager 尚未实现，不提供占位镜像。正式首版仍需通过包含它的[完整矩阵检查](../../docs/RELEASING.md#docker-怎么计数)。

## GitHub Container Registry 开发镜像

在受保护的 `main` 上，先等待该提交最近一次主干推送 CI 完整成功。仓库维护者可在 Actions 手动运行 **GHCR development images**。发布环境名为 `ghcr-development`，建议限制到受保护的 `main` 并设置独立审批。按 [GitHub 的 GHCR 权限说明](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)确认工作流对各包有写权限、部署账号有读取权限。凭据只交给平台或本机凭据存储，勿放在 Compose 文件和环境文件中。

- 交付位置统一为 `ghcr.io/molicherry/tailnet-observer/<镜像名>:sha-<40位提交号>`。共四个索引，每个都包含 Linux amd64 和 arm64。没有 `latest`、版本标签或 Docker Hub 副本。
- 构建作业核对最新主干和 CI 回执，生成并回读 OCI 目录及程序 SBOM。独立发布作业再次核对回执、布局与摘要，通过 [Skopeo](https://github.com/containers/skopeo/blob/main/docs/skopeo-copy.1.md) 保留多平台摘要并逐个回读。已存在且摘要一致时跳过，不一致或无法确定时中止。四次推送并非原子操作。中断后优先重跑使用原构建产物的失败作业，勿用新摘要覆盖同名标签。
- 成功结果 `ghcr-<提交号>-<运行尝试号>` 内的 `IMAGES.json` 与 `images.env` 提供四个已回读的父索引摘要。后者只含镜像引用。核对工作流、提交与摘要后下载到独立验证目录。仅供开发验证，正式版另需签名、合规及实机证据。

## 在一个容器网络内使用 Full 和 Server

使用支持 TUN 的 Linux Docker 主机和支持 `pid: service:core` 的 [Compose v2](https://docs.docker.com/reference/compose-file/services/)。仅用于新的独立项目。先核对项目名、同名卷和路由。以下在仓库根目录的私密终端执行，`images.env` 来自上述同一次验收，避免已有环境变量覆盖文件中的引用。先检查 `config --images` 只出现预期的两个固定摘要。

```sh
observer_compose() { docker compose -p observer-combined --env-file ./images.env -f deploy/docker/compose.yml "$@"; }
observer_compose config --images
observer_compose up -d core
observer_compose exec core tailscale up
```

通过官方页面登录一次。确认这个容器里的 VPN 节点在线，再在相同终端执行下一步。配合另一台可信 Windows Lite 完成[首次绑定](../../docs/PRIVATE-RUNTIME.md#双终端首次绑定)。已配对的安装直接启动服务，无需重复初始化。

```sh
observer_compose run --rm server server-init /var/lib/observer-server --mode host
observer_compose up -d server
observer_compose ps
```

在读取端核对私网面板的「设置 → 接收端身份」。需要采集这个节点时，在「接收端本机采集」选择 Full 并确认，检查最近样本和下一批的流量。不要再启动一个向自身上报的 `observer-agent-full`。这里的 `host` 指组合内的核心，VPN 只服务该网络命名空间。要让物理主机本身也使用 VPN，请用[原生安装](../../docs/SYSTEMD.md)。

只有核心容器获得 TUN、NET_ADMIN、NET_RAW 和 VPN 状态卷。核心使用 init，让 Server 能核验 Unix 对端的非 1 进程号。Server 不读取 VPN 状态，不能请求安装宿主服务。更新前暂停写入，备份独立的 `vpn-state` 和 `server-state` 并保存原摘要。重建核心后同步重建 Server，核对配对、历史及首报。回退时使用相互匹配的程序与状态备份。切勿执行带 `-v` 的销毁命令或将相同身份同时挂给两个核心。

## 构建前检查

从仓库根目录执行。使用 `integrations/tsnetserver/go.mod` 对应的 Go 工具链和 Node.js 24。先构建面板，再准备仅含两套静态程序、校验文件和许可证的目录。目录参数是 `build/` 下未占用的名称。不要把源码根目录、用户目录、已登录身份或真实配置交给构建器。

```sh
npm --prefix web ci --ignore-scripts --no-audit
npm --prefix web run build
go run -mod=readonly ./scripts/build-linux-full -docker-dir image-input
```

脚本重放固定版本的上游补丁，验证 ELF 平台、静态链接、程序入口、工具链和构建选项。每个架构的 `SHA256SUMS` 覆盖 `tailscale`、`tailscaled`、`observer-agent-full`、`observer-server`。程序编译成功不能替代镜像或实机验证。

## GitHub CI 中的实际镜像验收

[Linux 任务](../../.github/workflows/ci.yml)使用支持两种架构的独立 Buildx 构建器、GNU tar 和 Compose v2。基础系统按多架构索引摘要固定，安装系统软件包仍需访问受信任的上游源。只允许在已获授权的隔离构建环境执行这一步。下列命令展示 CI 如何在运行器内导出和回读 [OCI 目录](https://docs.docker.com/build/exporters/oci-docker/)。

```sh
node scripts/ci/docker.mjs build image-input image-output registry.example.invalid/observer v0.0.0-beta.1
node scripts/ci/docker.mjs verify image-input image-output registry.example.invalid/observer v0.0.0-beta.1
```

- `build` 检查白名单和输入摘要，针对四个角色分别生成双架构镜像。输出到新的 `build/image-output/`。不会登录、推送或加载到本地 Docker 镜像库。
- `verify` 不重建镜像。核对标签、Buildx 返回的索引摘要、平台清单和配置、层摘要、运行身份、入口参数，以及应用层内每个程序与原始输入的字节。构建证明与平台镜像分开检查。CI 还逐个生成并回读 8 份程序 SBOM，校验四份 Compose 配置。
- `IMAGES.json` 使用 `observer-images-v1` 格式。顶层包括 `schema`、`namespace`、`tag`、`images`。每项记录 `name`、父索引 `digest` 和 `platforms` 下两个平台的清单摘要。CI 使用示例仓库和示例标签，这份结果只用于检查。
- 正式候选需要用实际命名空间和标签构建，核实基础系统及依赖、各平台启动与断报恢复、镜像仓库回读和构建来源。按[候选制品流程](../../docs/CI.md#本地核验候选制品)核对真实文件并独立签发。任何一项缺失都不能将 CI 结果当作可部署版本。

## 有已核验镜像后如何选配置

1. 从独立可信渠道确认发布公钥，复核发布清单签名和 `IMAGES.json` 文件摘要。仅使用同一版本清单中的 `<namespace>/<name>@<digest>`，其中 `digest` 是带 `sha256:` 前缀的父索引摘要。不要将索引文件摘要或平台子摘要当作父索引。
2. 根据所选角色设置下表变量。在独立项目中使用新的私有卷，状态目录权限为 0700，所有者与容器 UID 一致。始终用同一项目名和配置文件管理该角色，避免把另一个环境的卷接进来。
3. 配置检查不会启动服务。以下命令按需选一条。生产操作前核对现有服务与网络、恢复路径和授权窗口，禁止直接复用现有 VPN 状态。

| 配置 | 所需变量 |
|---|---|
| 合装 | `OBSERVER_FULL_CORE_IMAGE` 和 `OBSERVER_SERVER_IMAGE` |
| Server | `OBSERVER_SERVER_IMAGE` |
| Full | `OBSERVER_FULL_CORE_IMAGE` 和 `OBSERVER_FULL_IMAGE` |
| Lite | `OBSERVER_LITE_IMAGE`、已有容器名 `TAILSCALE_CONTAINER` 和对应的 LocalAPI 目录卷名 `TAILSCALE_API_VOLUME` |

```sh
docker compose -p observer-server -f deploy/docker/compose.server.yml config --quiet
docker compose -p observer-full -f deploy/docker/compose.full.yml --profile monitor config --quiet
docker compose -p observer-lite -f deploy/docker/compose.lite.yml config --quiet
```

**Server** 首次配对沿用[私有运行指南](../../docs/PRIVATE-RUNTIME.md)。仅在不录制的可信交互终端执行 `docker compose -p observer-server -f deploy/docker/compose.server.yml run --rm server server-init /var/lib/observer-server --mode standalone`，完成同网配对后用相同配置启动 `server`。勿把登录链接、配对行或令牌写进参数、日志、环境文件和 CI。请勿为复用宿主机而挂载守护进程套接字或使用 host 网络，需要复用时用[原生 Linux 方案](../../docs/SERVER-MODES.md)。

**Full** 先单独启动 `core`，在私密终端完成入网。按 [Full 隔离验证](../full/README.md#隔离-docker-验证)进行 `full-inspect` 和 `full-join`，命令使用上表中的项目名和本目录的 `compose.full.yml`，略过旧开发包的本地 build 步骤。确认授权后启动 `monitor` 配置下的 `collector`。单独停止采集应保留核心通信。重建核心容器后需同步重建采集容器。

**Lite** 需要已获授权、带 `tailscale0` 的内核模式客户端和对应的 LocalAPI 目录卷。使用 `lite-join` 将独立采集身份登记在 `/var/lib/observer-lite`，审批通过后运行 `lite-run`。只读挂载只限制文件系统写入，LocalAPI 仍依赖独立 UID 和上游授权。更换目标或客户端须重新核实身份与隔离数据。

四个配置均不映射宿主端口，不挂载 Docker 管理套接字，不接入公网 Tunnel 或共享控制平面。首次配对、管理审批和真实网络验证独立于上述 CI。
