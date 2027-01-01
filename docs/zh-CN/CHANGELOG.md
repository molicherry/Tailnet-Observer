[English](../../CHANGELOG.md) | [简体中文](CHANGELOG.md)

# 变更日志（CHANGELOG）

本文档记录 Tailnet Observer 的所有重要版本与基线变更。  
格式遵循 [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)，版本号遵循 [docs/VERSIONING.md](../VERSIONING.md)。

---

## [Unreleased]

### 安装与监控同步

- 管理员可以移除任一采集器，包括首次配对的 Lite 和最后一项。面板访问、其他采集器和历史记录保留。默认视图优先显示有新鲜样本的来源。请同时备份 `collectors.sqlite` 和 `collectors.bound`。见[升级说明](../adr/0139-peer-collector-grants.md)。
- Linux Full 新增独立的 [ARM64 BusyBox 离线包](../../deploy/full/busybox/README.md)。管理员可以在保留现有 VPN 的情况下安装并核验程序，不会触发登录或开始采集。
- 新增适用于已核对 ARM64 固件的 [BusyBox 管理包](../../deploy/full/busybox/BUSYBOX.md)。可复用匹配的离线安装，提供限时试用、开机恢复和专用账号后台上报。准备阶段保留当前 VPN 和启动项。
- BusyBox 管理包支持从[指定 ARM64 原版 1.106.4](../adr/0137-busybox-preserve-1064.md)保留原节点试用 Full 1.106.6。可先用 `plan --preserve` 检查。试用期间出现登录要求或身份变化会触发回退。新建节点仍须主动选择。
- 在较旧的 ARM64 内核上，BusyBox 看护可为低权限采集器[建立通向指定接收端的连接](../adr/0138-busybox-collector-socket.md)。已接管且尚未注册的设备可以先验证连接，再更新监控组件，VPN 保持运行。

- Windows Full 25j 私有试用版识别已签发的 25i 桌面组件。[原地更新](../adr/0134-windows-update-readiness.md)时，同一已核实服务持续报告正在启动，向导会等待最多 60 秒。切换失败后，向导单独复核旧版程序和连接，分开说明更新停止的原因和当前连接状态。
- [25i 私有试用包](../adr/0133-windows-25i-inventory.md)分别识别 25h 和 25h R4 桌面文件，保留原有恢复程序与记录，沿用原网络核心。
- [Windows 安装向导](../adr/0132-guided-setup-sync.md)根据现有安装推荐下一步。桌面安装、网络切换和可选的监控同步独立处理，需要时可查看诊断日志。
- Windows 客户端只显示一份同步状态，说明上次何时收到确认、退出后是否继续。首次打开和进入同步页都不会自动提交申请。
- 对于同一设备和模式，管理员可在批准新申请时[替换原授权](../adr/0131-collector-replacement.md)。操作保留历史，任一步失败都会回退。旧版服务端仍保留原来的两步操作。

以上改动只在源码中。25h R4 安装包未改变，Windows 实机验收待完成。

### 私网告警中心（25m 开发版）

- 管理员可在[告警中心](ALERTS.md)查看实测依据、确认或定时静默。浏览器关闭后仍持续判断。可选的外部 HTTPS 通知仅发送汇总数量，需要在主机设置目标并由管理员明确启用。

### 本机选路预设（25l 开发中）

- Windows、Android 和 Linux Full 可保存本轮设置，重启后填入并核对，不自动切换。自动模式在有足够同期探测时对比已选中继与直连。见[使用指南](PRIVATE-PATH.md#保存本机预设)。

### Android Full 查找接收端（25k 开发中）

- 首次开启采集可从同网候选中查找接收端，最多匿名核验四台，用户确认后才申请。已获批的连接在短时故障后仅重试原接收端，重新核实授权后恢复。仍待真机验收。见 [Android 指南](../ANDROID-FULL.md#可选私网上报)。

### Linux Full 原地升级（25j 开发中）

- Linux Full 与 Windows 和 Android 共用 1.106.6 固定源码。先升级接收端。在使用 systemd 的 Linux amd64 上可凭配对签名准备试用，核对现有身份，未确认时恢复旧程序。仍待实机切换和重启验证。见[操作指南](../../deploy/full/README.md#试用升级)。

### Windows Full 更新检查（25i 开发中）

- 「诊断与版本」支持手动检查或自选每日检查。下载、打开安装向导分别确认，使用前核对渠道与安装包签名、精确版本和文件摘要。未预置发布源的安装包继续离线使用。生产渠道尚未发布。见[发布规范](../VERSIONING.md#windows-full-更新渠道)。

### Windows Full 后台采集（25h 开发中）

- 桌面采集申请待批时短暂断网，恢复后可继续核对原申请，不重复申请或延长审批期限。桌面端和后台服务在申请时都遵守接收端指定的重试等待时间。

- 私网面板管理员可在「上报详情」对照最近四份保留快照的采样和接收时间，结合 [Windows 服务检查](../../test/phase3c/BACKGROUND-25H.md)区分新上报和队列补传。记录本身无法证明设备重启，也不能当作网络延迟。
- 可选服务支持退出桌面后持续上报。须更新 Windows Full 核心、启用无人值守并单独申请授权。服务通过独立的只读通道采集，使用自己的受保护队列，不能选择或修改 VPN 账号。客户端显示审批、重试和回执时间。[开机及异常恢复实测](../../test/phase3c/BACKGROUND-25H.md)待完成。

### Windows Full 转为独立安装（25g）

- 已确认迁移的用户可以在维护页[转为独立安装](../../deploy/full/WINDOWS-MIGRATION.md)。新迁移可在试用前选择，确认业务正常后才进入交接。原版由向导在交接时移除。
- Windows 尚有待重启文件操作时，向导在停止 VPN 前中止转换。事务回退成功后复查原服务，必要时恢复启动。详见 [Server 2025 验证范围](../../test/phase3c/OWNERSHIP-25G.md)。

### Full 按对端选择路径

- Windows、Linux 与独立 Android Full 新增[手动指定与自动择优](PRIVATE-PATH.md)。两端本机同意后，自动模式按 RTT、探测丢包和抖动判断，直连稳定恢复后优先回切。
- 客户端展示候选质量和内网中继收发包数。面板不能远程设置路径。实机与发行验收待完成。

### 私有中继与设备入网

- [默认 Compose](../../deploy/docker/README.md) 使用两个多架构镜像。Server 提供 VPN 和采集命令，DERP 提供私有中继、独立 Manager 和 Runner。
- 新增[私有中继管理](PRIVATE-DERP.md)、本机审批及限时启停试用。仅管理中继不会改变现有选路、公网监听和控制面策略。
- 默认 Docker 组合每台主机只登录一次。主中继和管理桥复用 Full，远端 Runner 不持有 VPN 身份，仍独立签名。保留已独立入网的兼容配置。
- Windows、Linux、Android Full、容器内的 Full、首次独立初始化的 Server 和私有中继可交互输入节点 Auth Key。上报授权依旧单独申请。

### Android 独立预览

- [Android Full](../ANDROID-FULL.md) 与 Windows Full 统一到固定的 Tailscale 1.106.6。ARM64 预览新增按账号保存网络偏好、连接历史、可选探测、通知、账号切换、Taildrop、Taildrive 和同签名升级。接收端兼容两代 Android 写入端。
- 接收端撤销采集权限后，Android Full 会停止采集和探测，保持 VPN 连接。只有用户主动重新申请才会产生新授权，旧队列不会随新申请重发。详见 [Android 10 验收记录](../../test/android/FULL-24F.md)。
- Android 10 真机已验证启动、切页和系统 VPN 授权。上报使用内存网络验证，实际登录与隧道流量仍待验收。FlClash 开发暂停。

### Full 连接质量

- Windows「对端连接」可按当前路径或中继名搜索。当心跳样本来自多类路径或与当前路径不同时，桌面端和面板会标明样本的路径类型。
- Windows「连接质量」在区间指标旁显示每个对端的当前路径。Windows 和 Linux Full 在有依据时显示 DERP 节点名或中继设备名。私网面板按方向和观测时间分别展示，流量仍按路径类型合计。详见[中继名称依据](../adr/0081-observed-relays.md)。
- 私网采集器列表显示各客户端上报的 Observer 版本。客户端显示本机版本和已核实的私网回执所带的服务端版本。旧客户端及缺少版本的记录不补填。详见[升级顺序](../VERSIONING.md)。
- Windows 和 Linux Full 在本机显示入站隧道估算丢包、心跳 RTT 和抖动。私网面板单列被动统计和主动探测结果，缺少依据时留空。
- 先升级接收端，监控库会在备份后升级到 v5。新版 Full 核心和采集器与接收端协商启用被动上报，详见[兼容与回退](../VERSIONING.md)。
- Windows 签名安装包新增[独立安装与全新安装的原地更新](../adr/0077-windows-managed-refresh.md)，保留[同机迁移更新](../adr/0076-windows-full-core-refresh.md)。向导显示安装来源，保持 VPN 在线完成准备，单独确认后才切换。请在 15 分钟内核实业务并确认保留，取消或未确认超时会触发回退。核心已匹配时直接维护桌面组件。

### 许可证

- 主项目及 SDK 的原创代码和文档采用 [MIT 许可证](../../LICENSE)。补充了[版权声明](../../NOTICE)和[上游许可原文](../../upstream/README.md)。

### Linux 接收端

- 加强 Linux 监听与守护进程身份核验。管理员可单独授权[接收端本机采集](../PRIVATE-RUNTIME.md#接收端本机采集)。面板区分业务、监控专用和混合流量。采集客户端更换目标时先核验新注册，保留旧配置与队列以供回退。

- 原生 Linux x86_64 新机默认[合装 Server 和 Full](../SYSTEMD.md)，可显式仅装 Server。私网设置支持由本机管理员一次授权后加装 Full。已准备但尚未启动的 Full 在首次初始化时仍按宿主模式处理。

- 原生新装优先复用通过验证的宿主节点，保留独立 tsnet 部署。支持重启时[切换已配对的身份](../SERVER-MODES.md)并在启动检查失败时保留上次选择。私网面板显示当前模式，标明宿主混合流量。

### CI 与发布检查

- 新增 Full 与 Server 合装 Compose 和[手动 GHCR 开发镜像流程](../../.github/workflows/ghcr.yml)。只有该流程的发布作业可推送两个已核对索引的提交标签。

- 发布页草稿按用途分组，根据验签清单生成平台链接和可选下载项。尚未归档的 Beta 不生成下载草稿。
- 新增 Server、Lite 和 Full 两个组件的 [Linux 多架构镜像流程](../../deploy/docker/README.md)。CI 在运行器内核对 amd64 和 arm64，不推送镜像。正式首版仍需补齐 DERP Manager。
- 整理[发版流程](../RELEASING.md)、交付文件的用途及数量，为 Beta 和正式渠道分别提供附注标签模板。
- 增加 [CI 验收回执](../CI.md)，将必需任务、指定 Go 测试、依赖扫描和验收矩阵关联到被测提交。任务摘要单列各包覆盖率，实机验收另行核对。
- 分开设置只读的 Beta 与正式版工作流。Beta 计划标记为预发布，不争用最新版。正式版计划要求扫描无发现、独立签名和 P0 证据。两条工作流都不创建标签、不上传发布制品、不执行部署。

### Full 客户端与私网面板

- Windows Full 隐藏到托盘后继续在内存中记录[近 15 分钟的路径变化](../adr/0078-windows-path-timeline.md)。点击时间格可查看一分钟内的多次切换。客户端区分首次建立直连和恢复直连，早期证据不足时只显示「转为直连」。
- Windows 向导在原地升级前核对 24a 的全部十个桌面文件，并保留旧版以便回退。打包检查会拒绝缺少路径时间条的旧前端资源。

- Windows Full 在本机概览和对应设备旁显示[连接质量](../adr/0074-windows-link-health.md)。按需测量可查看延迟、抖动、探测丢包率和有效样本数。收发计数无法推算业务丢包。向导支持升级已验签的 23d 桌面组件及失败回退，并在桌面构建记录中附带项目许可和署名。

- Windows [设备清单](../adr/0067-inline-device-directory.md)直接显示在「网络设备」页，可筛选活跃设备和查看当前路径。搜索、筛选和地址复制都在本机原生控件内完成。刷新时按设备身份保留选中行，设备消失时取消选择。安装向导可验签并归档完整的 23c 桌面组件。

- Windows Full 可对[两台已确认的对端](../adr/0068-paired-focus-and-quality.md)轮换测量，共用每小时的探测额度。客户端和私网面板分方向显示 RTT、抖动与探测丢包率趋势，缺测时保留空档。默认仍为被动采集。

- 私网[事件中心](../adr/0069-private-event-evidence.md)按来源和方向列出近一小时收到的路径变化和已确认发出的探测超时。Windows Full 点击本机路径记录即可在同一窗口查看对端连接详情。历史事件不能单独证明业务中断。

- Windows Full 可以按用户、Tailscale 账号、接收端和授权记录[记住采集开关](../adr/0066-windows-monitor-startup.md)。客户端启动时核实授权后才恢复被动采集。停止本次任务会保留开关选择。安装向导可识别已签发的 23b 桌面。

- Windows 侧栏显示核实后的本机 Tailscale 设备名，诊断导出不包含该名称。[新版安装向导](../adr/0065-windows-independent-install.md)支持请求已核验的旧桌面正常退出并更新，包括 23a。已确认迁移的官方 1.106.6 x64 MSI 可单独检查独立安装条件。真实转换与恢复仍需在一次性系统验收。

- Windows Full 的侧栏改为独立页面。概览可直达近期收发和设备状态，关闭窗口、退出和诊断说明集中放在帮助页。安装向导支持核验并更新完整的 22e 桌面组件。

- [Windows Full](../../desktop/README.md) 可查看同一采样区间内每个近期对端和本机合计的收发字节、包数。筛选列表不改变合计，缺测时显示横线。
- 「对端连接」可按权限直接打开完整设备清单。无法核实连接时仍保留侧栏入口，显示说明及本机诊断入口，不显示旧对端信息。
- [私网首页](../adr/0058-overview-and-local-ui.md)汇总所有采集器的观测，另设单机概览。选中拓扑节点即可查看连接，再从卡片进入详情。
- [Windows Full](../adr/0061-windows-connections-and-sharing.md) 展示活跃及近期对端、已观测的路径变化、收发速率与可选的 ICMP 结果。侧栏可以折叠，自动刷新保留焦点与展开项。测量对端选择窗支持搜索，分别提示取消与错误。
- Windows Full 新增个人设备间的 Taildrop 文件收发、当前会话内的 Taildrive 目录共享，以及同一 Windows 用户已登录账号之间的切换。切换时停止本窗口的采集和共享。跨设备实网验收仍待完成。
- [单文件安装向导](../adr/0060-windows-setup-launch.md)会说明启动核验失败的原因。已安装 Full 的设备可更新受支持的旧版桌面组件，无须重新迁移 VPN。
- 各平台新装与迁移统一使用 Observer 客户端。Windows 增加托盘操作与可撤销的登录启动项。Linux 提供命令行与 GTK 3 桌面，兼容的 1.106.4 安装可试用同机保留身份。
- 增加可点击的全网预览、保留筛选的节点卡片、中英界面、主题、刷新周期、私网上报周期与只读账号。私网 Web 账户库由 v1 升至 v2，更新前务必备份。独立公网库保持 v1。
- 增加分方向的加密收发增量、Full 本地可选回显、服务端超时比例、RTT 分位数和抖动。无样本和不可用请求不计入丢包。见 [ADR-0056](../adr/0056-private-settings-and-client.md) 与 [ADR-0057](../adr/0057-linux-observer-client.md)。

### 修复（Fixed）

- [全网拓扑](../adr/0050-private-network-topology.md)按采集器分别展示观测和历史链接。拖动画面不会打开节点。
- [Windows Full 安装向导](../adr/0051-windows-setup-steps.md)首次进入安装方式页或从诊断返回时，等待用户自己选择。修复原生单选框接收焦点时可能自动选中并启用「下一步」的问题。
- [Windows Full 安装和恢复](../adr/0054-windows-stock-revision.md)支持已核实的 x64 原版 `1.106.6-1` 构建。仅有受支持的准备组件、没有迁移记录时，向导可在单独确认后更新空闲恢复服务。此步骤保持 Tailscale 运行并保留新旧程序。
- [Windows Full 安装向导](../../deploy/full/WINDOWS-MIGRATION.md#只读诊断窗口)把安装和诊断合并到同一个 EXE。三个页面均可查看并复制脱敏结果，单独说明 `1.106.6-1` 等额外构建修订号和身份核对失败。安装程序自带签名清单、构建记录与许可说明，旧恢复程序的兼容范围保持不变。
- [Windows Full 安装向导](../../deploy/full/WINDOWS-MIGRATION.md#上次检查失败或连接中断)区分已准备组件与已有迁移记录，部署前检查无人值守，并说明各选项的适用条件。新版恢复程序已通过 [14 个原版](../adr/0052-windows-prepared-retry.md)的隔离状态读写与回退测试。已部署的恢复程序保留原来的版本限制。

- 修复 [Mihomo 和 FlClash 重载配置](../adr/0043-ephemeral-outbound-reload.md)时，旧配置释放导致已交接的临时 Tailscale 出站被注销的问题。未配置入站规则时也能保留该节点。[Android 方案 A 实测](../../test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md#0009-常规-apk-方案-a-实网复测)中，两次 HTTP 503 后重试成功，3 个样本全部入库且无重复。
- [Embedded 探测和链路历史](../adr/0040-embedded-sample-clock.md)使用同一采样时刻为探测和选路变化排序，避免采集过程中的延迟导致有效探测被遗漏。服务端和仪表盘保留查询边界的小数毫秒精度，使样本数与流量统计一致。
- [Windows Full 驱动检查](../../test/phase3c/MSI-READBACK-2026-12-16.md)现在分别提示文件缺失或摘要不符、签名不受信任、缺少吊销信息等情况。仍须同时通过文件摘要与本机缓存签名验证。

### 变更（Changed）

- [Windows Full](../adr/0049-windows-full-1066-setup.md) 升级至 Tailscale 1.106.6。接收端兼容新旧两个 Windows 版本，Linux 与 Embedded 仍使用各自固定版本。部署时先更新接收端。[x64 安装流程](../../deploy/full/WINDOWS-MIGRATION.md#图形安装与恢复)提供只读预检和须独立验签的安装入口，支持干净安装、同机试用和恢复。[隔离验证](../../test/phase3c/SETUP-2026-12-21.md)覆盖三个原版。修复 Windows 快照版本校验后，一台 [Server 2025 实机](../../test/phase3c/SETUP-2026-12-21.md#server-2025-正式确认)保留原身份，通过远程登录和业务核对后正式确认。各平台完整验收仍待完成。
- [Windows Full](../adr/0046-windows-server-full.md) 的安装器、迁移检查和桌面控制可识别 Windows Server 2022/2025 x64 桌面体验版。域控制器和 Server Core 仍在范围外。已有客户端仍会阻止全新安装。

- [Android 真机验收](../adr/0042-android-device-eligibility.md)可使用已 root 或未 root 的设备。原版和增强版均须在同一台设备上以普通应用权限运行，报告分别记录安装方式和运行权限。
- [Mihomo 和 FlClash 重载配置](../adr/0035-inbound-profile-handoff.md)时，身份、网络设置和受信根证书相同的直连 Tailscale 出站可保留已就绪的节点和未变更的 TCP 监听。更改规则会关闭原有转发。完全重启仍需重新建立连接。

### 新增（Added）

- [Windows Full](../adr/0055-windows-full-enrollment.md) 在安装完成或确认迁移后提供监控配置。已有 Full 可以用同一安装包补齐桌面客户端，无须切换 VPN 服务。填写接收端私网地址，在面板核对两项标识并批准，客户端会自动开始采集。隐藏到托盘时继续，退出客户端时停止。
- [Linux Full 安装包](../../deploy/full/README.md)为全新 x86_64 systemd 主机提供默认只读检查和显式 `setup.sh prepare`。准备程序和服务单元后保留停用状态，由管理员另行启动网络并注册采集器。

- 私网[全网拓扑](../adr/0050-private-network-topology.md)在一张图中展示全部已授权采集器上报的方向。每份观测保留自己的时效、路径和历史入口，缺少反向上报时保持未观测。
- [Windows Full x64 分步向导](../adr/0051-windows-setup-steps.md)支持首次直接安装。已有原版或恢复记录时可按本机检查结果选择同机迁移或继续恢复。只读预览不会执行安装。

- [Windows 同机迁移候选](../adr/0048-windows-preserve-identity.md)新增 `--preserve-identity`，适用于符合条件、已启用无人值守的 1.104.7 和 1.106.4 客户端。[Server 2025 签名实测](../../test/phase3c/PRESERVE-SERVER-2026-12-20.md)无需重新登录，保留原节点、地址、名称、账号、标签和设置。显式回退首次返回 `recovering`，独立恢复服务后续完成回退。首次 RDP 端口检查双栈均超时，后续五轮均通过。
- Windows 迁移工具可识别原版目录的四条等价权限记录。后续命令行改动会报告恢复失败次数，原版就绪检查超时后可只读复查同一事务，最多等待 30 秒。该改动只在本地验证，未替换现场签名包。

- [Embedded 注册与测量](../PHASE3B-EMBEDDED.md)支持一次性邀请、本机凭据引用、有界自适应探测和独立的探测历史。备用上报需要宿主保护和独立授权。升级 Server 前请备份完整私有状态。
- 单独构建的 [Windows x64 迁移工具](../../deploy/full/WINDOWS-MIGRATION.md)校验独立发行签名、保留原安装，通过恢复服务约束 15 分钟试用。[Server 2025 实测](../../test/phase3c/SERVER-2026-12-20.md#真实切换与显式回退)已验证重新登录、RDP 端口连通和显式回退。跨重启和实际超时恢复仍待验证。当前源码允许状态查询和身份核验在独占锁忙时等待最多 2 秒。

- Linux amd64 Full 开发包新增 [observer-migrate](../../deploy/full/MIGRATION.md)，适用于受支持的 systemd 安装。工具保留原客户端，在本机备份状态和配置，使用独立目录重登，检查失败或试用超时自动恢复原服务。实际主机切换仍待验证。
- 新增 [Linux amd64 Full 开发包](../PHASE3A-FULL.md)，包含固定核心补丁、systemd 和隔离 Compose 示例、本机只读检查与独立的私网采集器。私网 Web 和 CLI 支持分路径流量和切换记录。Full 和 Lite 独立授权。升级监控库和采集授权库前请备份完整服务状态。系统级 VPN 联网和迁移仍待实测。
- 新增分别授权的[只读面板和备用批次 Tunnel 入口](../TUNNEL.md)，默认关闭。已注册的 Lite 在收到私网 ACK 后可申请独立授权，连续三次确认连接不可达才切换到 HTTPS 备用上报。参见[隔离验证](../../test/phase2/TUNNEL-2026-12-14.md)与[私网套件升级记录](../../test/phase2/PRIVATE-UPGRADE-2026-12-14.md)。
- 新增[被动诊断](../adr/0017-lite-diagnostics.md)、不发送凭据的私网通路检查和本机 CLI。[监控库 v3](../adr/0018-history-rollups.md)支持 7 天和自选时段、分层保留及迟到重算。升级前请备份完整服务状态。[方案 C 实测](../adr/0019-transient-field-identity.md)可使用 Linux 临时专用身份。
- 在 Windows 上构建的[私网试用包](../SYSTEMD.md)保留 Linux 程序的执行权限。离线校验同时检查归档内的 Unix 文件权限和内容摘要。
- [私网 Linux 服务](../adr/0016-private-collectors.md)可接入多台 Windows 或 Linux 只写 Lite。原管理面板和服务账号可逐台批准、拒绝或撤销。读取端可以切换采集视角，对照正反向各自的观测。请将新增的 `collectors.sqlite` 授权库纳入私有状态备份。
- 新增[单采集端拓扑和方向矩阵](../adr/0015-lite-link-views.md)、私网只读接口和 Windows `lite-links` 命令。监控与业务链路单独展示。升级 Server 后原采集端可继续上报。
- 私网面板优先显示 [Tailscale 机器名](../adr/0014-lite-node-presence.md)。在线、离线、状态未知与链路活动分开显示，密钥已过期可独立标记和筛选。先升级 Server，再升级 Lite。旧快照保留原名称或 ID，在线状态显示未知。
- 新增 [Lite 24 小时单向历史](../adr/0013-lite-link-history.md)、小时与分钟视图、覆盖率、路径切换记录及只读 `lite-history` 命令。[Server 数据库版本 2](../SYSTEMD.md) 迁移前备份版本 1，回退旧程序需要配套备份。Web 账户库不变。
- Linux 试用包内嵌[私网监控面板](../../web/README.md)。配对读取节点通过限时浏览器授权创建独立账户，查看最新 Lite 快照、节点列表与单向观测证据。过期路径与采集器联系状态分开判断。
- 新增一个 Windows Lite 采集端与 [Linux systemd 服务](../SYSTEMD.md)配对的[常驻试用包](../PRIVATE-RUNTIME.md)。Lite 默认每 30 秒采样一次，用有界 SQLite 队列缓存待发送批次，补传时保留原始采样时间。[手动配对与服务重启](../../test/phase2/PRIVATE-RUNTIME-2026-12-13.md)已通过实测。新增可选的 Talus Connect 0.5.0 方案 A 配对脚本。
- 新增[方案 C 跨主机测试](../SCHEME-C-FIELD-TEST.md)，支持 Linux 证书预检、显式 HTTPS 配对和指定 Tailnet IPv4 或 IPv6 直拨。使用 HTTP-01 签发的证书已通过[双栈公共 CA 实测](../../test/phase2/SCHEME-C-2026-12-14.md)。DNS-01 续期待验证。
- 新增[方案 A 测试命令 `field-auto`](../SCHEME-A-FIELD-TEST.md)，使用可选的 Talus Connect SSH 适配器。[Windows Lite 到 Linux 的跨主机实测](../../test/phase0/SCHEME-A-CROSS-HOST-2026-12-12.md)通过注册、快照上报与读回、权限隔离、重放及清理检查。服务端重开监听和 SQLite 数据库后，原快照仍可读。
- 新增[私有 tsnet 服务原型](../../integrations/tsnetserver/README.md)、显式启用的本机 WhoIs 验证与 [Windows 服务宿主和自检](../../test/phase0/g04-windows-full/LOCAL-SERVICE.md)。Windows 的 `live-check` 命令可用临时 Server 节点和当前 Lite 客户端验证方案 A。Full VPN 后端仍待完成。
- 启动 Phase 2，支持 [Lite 被动快照、本地 SQLite 导入与节点查询](../PHASE2-LOCAL.md)，并用模拟对端验证私有 HTTP 接口。新增 [Android 与 Windows 构建条件只读清点](../../test/phase0/LOCAL-CHECK.md)。
- Windows SDK 缓存文件创建时设置仅当前用户可访问的 ACL，写入前读回核验。Unix 保留 `0600`。
- 将 Phase 0 重复基础件（`T40` 敏感凭据脱敏、`T77` 单调/双向估计时钟、Tailnet IP / FakeIP 校验）收敛至纯标准库 `pkg/protocol`，并记录 [ADR-0003](../adr/0003-phase1-protocol-sdk-freeze.md)。
- 在 `pkg/protocol` 中冻结协议 v1 数据模型、幂等批次帧格式、单 Tailnet 绑定契约，以及 `observer` 与 `proxies[].inbounds`（`T81`）解耦配置模型。
- 实现只读非阻塞 `pkg/sdk`（`CoreObserverAdapter`、`SystemDial` 包装器、持锁零 I/O 的有界内存/磁盘缓冲队列、Fail-Closed 方案 A/C 校验拨号器、`HTTPUploader`、`ProbeGovernance` `T79`、`TargetIsolatedClient` `T73`），并扩展 [test/arch/boundary_test.go](../../test/arch/boundary_test.go) 禁止 `pkg/sdk` 非测试代码耦合 `(*tsnet.Server).Sys()`。
- 确立根目录唯一权威产品需求基线 [PRD.md](../../PRD.md)（`v1.4`，稳定编号 `D01–D10`、`T1–T81`、`AT01–AT35`、`G01–G08`、`A01–A14`），新增 [ADR-0002](../adr/0002-tailscale-inbound-forwarding.md) Embedded Tailscale TCP 回环入站转发（`T81`、`AT35`）及补丁 `upstream/mihomo/0002-tailscale-inbound-forwarding.patch`。
- 建立开发红线 [AGENTS.md](../../AGENTS.md) 及自动化 Go AST 包边界与生产 TLS 校验守卫 [test/arch/boundary_test.go](../../test/arch/boundary_test.go)。
- 搭建工程规范体系：[ARCHITECTURE.md](../ARCHITECTURE.md)、[PROTOCOL.md](../PROTOCOL.md)、[DERP.md](../DERP.md)、[DEPLOYMENT.md](../DEPLOYMENT.md)、[UPSTREAM.md](../UPSTREAM.md)、[TESTING.md](../TESTING.md)、[ROADMAP.md](../ROADMAP.md)、[VERSIONING.md](../VERSIONING.md)、[DOCS.md](../DOCS.md) 与 [adr/](../adr/README.md)。
- 建立根目录英文关键文档与 `docs/zh-CN/` 中文关键文档双向互链（`README.md`、`CONTRIBUTING.md`、`SECURITY.md`、`CHANGELOG.md`）。
- 搭建 Phase 0 Go 模块骨架（`cmd/`、`pkg/`、`internal/`）、`test/phase0/` 报告模板、`.golangci.yml`、`scripts/check-docs.ps1` 与 GitHub Actions CI 工作流。
