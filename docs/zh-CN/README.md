[English](../../README.md) | [简体中文](README.md)

<p align="center">
  <img src="../../web/public/observer.svg" width="72" height="72" alt="">
</p>
<h1 align="center">Tailnet Observer</h1>
<p align="center">自托管的 Tailscale 监控面板，查看设备连接、中继路径和流量历史。</p>
<p align="center">
  <a href="https://github.com/molicherry/Tailnet-Observer/actions/workflows/ci.yml"><img src="https://github.com/molicherry/Tailnet-Observer/actions/workflows/ci.yml/badge.svg?branch=main&amp;event=push" alt="主干 CI"></a>
</p>
<p align="center">
  <a href="../../deploy/docker/README.md"><strong>Docker 部署</strong></a> ·
  <a href="../SYSTEMD.md">Linux 原生安装</a> ·
  <a href="../../desktop/README.md">Windows 客户端</a> ·
  <a href="COMPATIBILITY.md">兼容范围</a> ·
  <a href="UPGRADE.md">升级与回退</a> ·
  <a href="CHANGELOG.md">更新日志</a> ·
  <a href="CONTRIBUTING.md">参与贡献</a> ·
  <a href="../../LICENSE">MIT 许可证</a>
</p>

哪些设备正在通信？连接何时从直连切到了 DERP？上一个采样区间里，对端收发了多少数据？Tailnet Observer 把多台设备实际观测到的链路汇总在一张私网拓扑图上。选择节点即可对比收发两个方向，打开详情还能回看路径变化。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../images/topology-zh-dark.png">
  <img src="../images/topology-zh-light.png" alt="选中拓扑中的设备，连接卡片展示去程的中继观测和回程的 IPv4 直连。">
</picture>

*截图使用合成数据。[查看网络概览](../images/overview-zh-light.png) · [深色主题](../images/overview-zh-dark.png)*

> **开发预览** · 当前面向官方 Tailscale。首次部署需准备 Linux 接收端，以及同一 Tailnet 中一台运行 Observer Lite 的可信 Windows x64 设备。变更现有 VPN 前，请先查看[各平台验收进度](../PHASE3-EXIT-REVIEW.md)。

## 快速开始

| 你的目标 | 推荐入口 |
| --- | --- |
| 在容器中运行面板、VPN 和私有中继 | [Docker Compose 指南](../../deploy/docker/README.md) · Linux amd64 和 arm64，两个镜像，五个独立角色 |
| 在第二台主机运行中继 | [私有中继指南](PRIVATE-DERP.md) · 面板统一查看，管理操作独立审批 |
| 为一对 Full 客户端选择路径 | [手动指定与自动择优](PRIVATE-PATH.md) · 双方同意后使用内网中继，直连恢复后自动模式可回切 |
| 使用 Linux 宿主机的 VPN | [原生安装](../SYSTEMD.md) · 复用运行中的客户端，干净的 x86_64 systemd 主机默认同时安装 Full |
| 让接收端拥有独立的设备身份 | [独立 Server](../../deploy/docker/README.md#独立-server) · 使用用户态网络，无需 TUN 设备 |
| 增加 Windows 或 Linux 设备 | [接入采集器](../PRIVATE-RUNTIME.md#多采集器接入) · 在面板中逐台审批 |
| 试用独立 Android 应用 | [Android Full 开发预览](../ANDROID-FULL.md) · ARM64，Android 8 及以上。与 Windows Full 同用 Tailscale 1.106.6 核心修订。系统 VPN 授权和账号登录分开进行。 |
| 升级 Windows Full | [原地更新指南](../../deploy/full/WINDOWS-MIGRATION.md#已确认的-full-更新) · 签名安装包可识别受支持的全新安装与迁移设备，核心更新有 15 分钟确认窗口 |
| 已注册的采集器要换接收端 | [切换与回退](../SERVER-MODES.md) · 各目标的凭据、待发队列和历史分开保存 |

### 第一次用 Docker 部署

1. **准备镜像。** 可以从当前源码[本地构建](../../deploy/docker/README.md#本地构建)，也可以使用 [GHCR 成功交付](../../deploy/docker/README.md#使用-ghcr-镜像)的 `images.env` 锁定镜像摘要。推送代码不会自动发布镜像，项目不提供 `latest` 标签。
2. **登录 Full。** [默认 Compose](../../deploy/docker/compose.yml) 让 Server 复用 Full 的节点和地址。可用浏览器登录，也可在终端隐藏提示里输入专属 Tailscale Auth Key。宿主机 VPN 保持原状。
3. **配对并打开面板。** 按[双终端操作步骤](../../deploy/docker/README.md#配对-windows-读取端)完成首次绑定。在配对的 Windows 设备上打开已核实的私网地址，到服务器上批准首个浏览器。
4. **核对首报。** 要观察接收端本身，在「设置 → 接收端本机采集」中开启采集，确认下一批样本时间更新。其他设备从「采集器」页面接入。
5. **检查中继。** 默认组合复用 Full 的网络身份。先[核对 `primary` 的状态](PRIVATE-DERP.md#一台机器)，再用管理员账号打开「私有中继」。转发需要已有的 Tailnet 通路，单独部署中继不会改变业务路径或 DERP Map。

Server 已内置 Web 面板。默认通过经验证的 Tailscale 链路使用 HTTP 和 TCP `8080`，请保持端口仅在私网可达。[可选 HTTPS](../SCHEME-C-FIELD-TEST.md) 需要自己的域名和受公共 CA 信任的证书。

## 能看到什么

- **拓扑与状态**　按设备名、IP 或稳定 ID 查找节点，分别显示在线状态、密钥过期、采集器上报和链路活跃情况。
- **路径历史**　按方向对比 IPv4 直连、IPv6 直连、Peer Relay 和 DERP。没有反向观测时保留未知，不同采集器的结论冲突时可以逐项核对。
- **流量与质量**　分别统计业务、监控专用和混合链路的收发字节与包数。新版 Full 核心默认利用隧道序号缺口估算入站丢包，利用现有心跳统计延迟和抖动。客户端和私网面板都能查看，采集时不额外发探测包。[可选主动探测](../PROTOCOL.md#full-被动连接质量)单列超时比例。私网面板还会在[收发统计](../PRIVATE-RUNTIME.md#用途统计)旁标出同一时段内已上报的探测回应和超时，与小时比例分开展示。这些数据均不能确定具体应用的丢包率。
- **链路诊断**　选择 Full 查看多条直连先后转中继、对端停报后本机仍有收包的[时间与依据](../PRIVATE-RUNTIME.md#按业务链路排查t8t10t37t46t77)，也可对比选定时间前后的链路质量。查看时不发起探测。
- **本机底层网络（开发版）**　Windows Full 的「诊断与版本」和 Linux Full 的 `tailnet-observer status` 可查看[最近的 UDP 回应和映射特征](../PRIVATE-RUNTIME.md#本机底层网络)。只读取已有记录，不发起新探测，不向服务端发送路由器信息。
- **私有中继测量（开发版）**　在 Windows 或 Linux 上[用两台 Full 对照测量](PRIVATE-DERP.md#在两台-full-上对比私有中继)。两端选择相同站点，在浏览器内对照记录。测量不会更改选路策略。
- **按需体检（开发版）**　Windows Full 采集获批并运行后，进入「诊断与版本 → 对端体检」。Linux Full 可用 `sudo /opt/observer-full/bin/tailnet-observer diagnose --confirm PEER_IPV4`。[对照两次小包和一次大包](../PRIVATE-RUNTIME.md#本机单次体检)，也可单独选择系统 DNS 检查。结果留在本机，不能由此判断物理 MTU 或业务丢包。
- **私有中继状态**　查看活跃会话、接收和转发量、拒绝的连接与上次报告时间。面板可以提交操作申请，由管理员在独立的 Manager 本机批准。

<details>
<summary>展开查看网络概览</summary>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../images/overview-zh-dark.png">
  <img src="../images/overview-zh-light.png" alt="网络概览中的可见节点、活跃方向、路径分布和采集器上报状态。">
</picture>

</details>

## 如何选择采集器

| 模式 | 适用场景 | 可观测信息 |
| --- | --- | --- |
| [Lite](../PRIVATE-RUNTIME.md) | 保留 Windows 或 Linux 上已有的 Tailscale | 只读采集可见节点和选定路径，不提供分路径流量计数 |
| [Full](../../deploy/full/README.md) | [Windows 桌面](../../desktop/README.md) 或 Linux 增强 VPN 核心 | 路径变化、对端收发字节及包数、可选测量 |
| [Android Full](../ANDROID-FULL.md) | 独立 Android 开发预览 | 查看设备路径、流量和质量，可选私网上报与 ICMP 测量。[Android 10 实测](../../test/android/FULL-24F.md)覆盖临时入网及 Taildrop 双向传输。 |
| [Embedded](../PHASE3B-EMBEDDED.md) | 既有 Mihomo 集成，FlClash 工作已暂停 | 复用配置中的 Tailscale 出站，采集状态并在限额内探测 |

首次安装的 [Windows 桌面](../../desktop/README.md)、[Linux Full](../../deploy/full/README.md) 和 [Android Full](../ANDROID-FULL.md) 可用 Tailscale Auth Key 入网。Lite 复用已有 VPN。设备入网和监控上报分别授权。

全网拓扑的范围取决于各采集器能看到哪些对端。同一条连接可能被两端同时观测，面板保留各自的计数，避免流量重复相加。

## 本地开发

根模块最低要求为 Go `1.26.1`。要复现 CI，请使用 `1.26.12`。私网套件和镜像构建固定使用 Go `1.27.5`，面板使用 Node.js 24 和 npm。以下命令在仓库根目录执行，竞态检测需要受支持的 C 工具链。

```sh
go vet ./...
go test ./...
go test -race ./...
npm --prefix web ci --ignore-scripts --no-audit
npm --prefix web test
npm --prefix web run build
```

- **开发与测试** · [系统架构](../ARCHITECTURE.md) · [数据协议](../PROTOCOL.md) · [测试指南](../TESTING.md) · [CI](../CI.md)
- **部署与运维** · [部署选型](../DEPLOYMENT.md) · [私网面板](../PRIVATE-RUNTIME.md) · [告警中心](ALERTS.md) · [DERP 设计](../DERP.md)
- **规划与发布** · [产品需求](../../PRD.md) · [路线图](../ROADMAP.md) · [架构决策](../adr/README.md) · [版本规则](../VERSIONING.md) · [发版指南](../RELEASING.md)
- **参与贡献** · [提交 PR](CONTRIBUTING.md) · [仓库规范](../../AGENTS.md) · [文档规范](../DOCS.md) · [反馈问题](https://github.com/molicherry/Tailnet-Observer/issues) · [安全政策](SECURITY.md)

反馈问题时，请注明系统、构建版本、采集模式和复现步骤，移除设备标识、配对信息和凭据。安全漏洞请按[安全政策](SECURITY.md)私下报告。

## 许可证

Tailnet Observer 的原创代码和文档（含 SDK）采用 [MIT 许可证](../../LICENSE)。复制或分发软件的全部或实质性部分时，请保留版权和许可声明。

第三方组件和补丁中的上游代码保留各自的许可。详见[版权声明](../../NOTICE)和[依赖与分发说明](../UPSTREAM.md)。
