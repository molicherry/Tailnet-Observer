# VERSIONING.md — 版本、兼容性与发布规范

[独立 Android Full 开发预览](ANDROID-FULL.md) 依据 [ADR-0083](adr/0083-android-full-parity.md) 单独验收。
接收端应先支持 `full-android-2` 与旧的 `full-android-1`。开发包使用 `org.tailnetobserver.full.dev`，默认一次性签名。
需要连续升级时使用同一台 Windows 电脑、同一用户的独立开发签名，并为每个测试包递增 `-VersionCode`。
回退时用更高安装序号重建兼容的旧代码，先验数据格式与身份边界。签名不一致时禁止覆盖，不可用清数据或卸载冒充升级。
开发签名不得用于正式发布或替换其他应用。
发行前依 T30、T41、T55、T56 和 AT28 另验发布签名、升级回退、依赖及来源。

依据 [ADR-0071](adr/0071-server-full-install.md)，私有 x86_64 套件内含同一源码构建的 Full 包和本机安装单元，ARM64 套件仅含原有接收端与 Lite 组件。面板加装必须匹配已部署的程序和单元。私有开发包没有发行签名，不得替代公开发行制品。此变更不改遥测协议、存储版本或已有配对。

[Phase 3A 早期构建](PHASE3A-FULL.md) 采用 v1 私网封装和 [ADR-0021](adr/0021-linux-full-telemetry.md) 的 `full-1` Linux 写入配置。
按 [ADR-0122](adr/0122-linux-full-upgrade.md)，新 Linux Full 使用 `full-linux-2`。先升级接收端。新旧配置各自绑定[对应提交](zh-CN/COMPATIBILITY.md)，不转换旧记录。旧 Lite 可继续上报。
监控库 v5、采集授权库 v3 和私网 Web 账户库 v2（独立公网仍为 v1）的[停服备份与回退](SYSTEMD.md#更新停止和恢复)须一起核对。

按 [ADR-0075](adr/0075-passive-link-quality.md)，先升级接收端，再升级 Full 内核、桌面和采集器。v1 私网回执可选 `passive_v1`，旧服务端未声明时使用旧上报格式，旧核心不会产生新指标。已入队的批次不会为回退重写。回退前暂停写入、备份新库与队列，核对未确认的扩展批次，再恢复同一时点的旧程序、数据库与授权。旧安装包只更新桌面无法增加核心观测能力。

[ADR-0056](adr/0056-private-settings-and-client.md) 的私网回执可选 `report_seconds`，缺失时维持原有间隔。
[ADR-0057](adr/0057-linux-observer-client.md) 的 Linux 保留身份事务为 v3。重登沿用 v1，不会转换未完成的事务。
该 ZIP 附构建信息和文件摘要，不提供发布签名。系统联网、迁移、性能和分发审查仍为发布前置项。

[Linux 迁移工具](../deploy/full/MIGRATION.md)使用独立的本机恢复记录 v1。
遇到未知结构或损坏时拒绝切换。T22、T30、T42 的兼容边界见 [ADR-0022](adr/0022-linux-full-migration.md)。
原版状态只由原版打开，Full 重新登录。保留原二进制和原配置才可自动撤回。禁止使用新状态降级。

> 版本规范基线含 Phase 3A 开发兼容说明。
>
> 权威依据：[PRD.md](../PRD.md)（`T27`、`T30`、`T41`、`T55–T57`；第 11.3、11.4 节）

---

## 1. 语义化版本规则（SemVer 2.0.0）

本项目主仓库对外发布的组件统一采用 `vMAJOR.MINOR.PATCH` 语义化版本：

| 阶段 | 版本形态 | 含义与准入条件 |
|---|---|---|
| **Phase 0–5 内部/预发布迭代** | `v0.MINOR.PATCH[-alpha.N \| -beta.N \| -rc.N]` | `0.x` 允许在架构冻结前经 ADR 调整未稳定接口；不得将 `0.x` 标称为满足全部 P0 的 v1.0 GA |
| **v1.0.0 正式发布（GA）** | `v1.0.0` | **必须全部满足 [PRD.md](../PRD.md) 的 P0 需求与 `AT01–AT35`（P1 项除外）并留存验证证据** |
| **后续特性迭代（v1.x）** | `v1.MINOR.0` | 向后兼容的新增能力（如 P1 Headscale、P1 告警/导出等），不得破坏既有协议与状态格式 |
| **缺陷与安全补丁** | `v1.MINOR.PATCH` | 仅包含向后兼容的缺陷修复或安全补丁，禁止包含破坏性结构迁移 |

### Git Tag 与发布分支规则

- [打标签与交付清单](RELEASING.md)列出两个入口的触发条件、每种文件的用途、双语日志示例和两份附注模板。一个标签只代表一个项目版本。当前 CI 成功后只有预检计划，没有自动发布的安装包。
- 表中的 Alpha、RC 是可用的内部版本形式。当前发布预检只接受 `vX.Y.Z-beta.N`（N 从 1 开始）和 `vX.Y.Z`。前者新建时触发，后者仅手动启动。两个渠道都支持从 `main` 手动选择已有标签。
- [CI 验收与发布预检](CI.md)将 Beta 和正式版分开处理。Beta 预览标为 Pre-release，正式版需独立签名的验收清单。
  两条工作流都只读，输出计划供复核。归档要求见 [ADR-0062](adr/0062-ci-release-acceptance.md)。
- 正式与预发布 Tag（`vX.Y.Z*`）必须为 **annotated tag**（`git tag -a vX.Y.Z`），且**只能打在经过完整 CI 与验收验证的 `main` 分支提交上**。
- 每次发版前必须同步更新 [CHANGELOG.md](../CHANGELOG.md) 与 [docs/zh-CN/CHANGELOG.md](zh-CN/CHANGELOG.md)，将 `[Unreleased]` 归档至对应版本号及日期。

---

## 2. 多组件、协议与数据库兼容矩阵

### Observer 版本及中继名称

按 [ADR-0080](adr/0080-observer-versions.md) 和 [ADR-0081](adr/0081-observed-relays.md) 核对 T11、T30、T37、T40、T67。

- 构建前统一更新 [Observer 版本](../internal/buildversion/version.go)。私有迭代使用短编号，例如 `24e`。发行时应与项目标签完全一致。桌面、采集器和接收端均从这里取值。上游核心号、安装清单格式、协议配置标识各自保留。
- 先更新服务端，旧采集器可继续上报，列表显示「未上报」。再成套更新 Full 核心、采集器和桌面。仅更新桌面无法获得实际转发服务器的证据。Linux 还须同步更新套件内和系统安装的采集服务单元，重新加载后按原配置重启采集器。
- Windows 含新核心的包必须按 [ADR-0076](adr/0076-windows-full-core-refresh.md) 与 [ADR-0077](adr/0077-windows-managed-refresh.md) 独立签发，核对新旧清单与回退目录。[ADR-0090](adr/0090-windows-full-successive-updates.md) 和 [ADR-0107](adr/0107-windows-release-history.md) 区分已确认的旧核心、桌面和待签发目标。25h 的[后台采集服务](adr/0120-windows-background-collector.md)与[更新渠道](adr/0121-windows-signed-update-channel.md)仍需独立验签和对应实机复核。发版前同步[兼容矩阵](zh-CN/COMPATIBILITY.md)与[升级说明](zh-CN/UPGRADE.md)。
- 版本从有效私网回执和最新快照取得。新版 Full 在协商成功后的新采样中才发送名称。旧记录不回填。监控库仍为 v5。回退前核对队列中是否已有携带扩展字段的批次，保留新程序、队列和数据库的配套备份，禁止改写已入队内容。

### 2.1 组件版本协同与协议窗口（`PROTOCOL.md`, `T30`）

- **同一主版本对齐**：同一套发布的 `observer-server`、`observer-agent-lite`、`observer-agent-full`、`observer-derp-manager`、`observer-derp-runner`、`observer-cli` 共享同一主版本号与版本兼容矩阵（`T57`）。
- **遥测协议窗口（`schema_version`）**：
  - `schema_version` 为整数，向后兼容的字段扩充**不升主版本号**；服务端忽略可安全忽略的新增可选字段，客户端不得依赖未协商的新必选字段。
  - 若未来引入破坏性 `schema_version`，`Server` 必须在至少 **1 个 MINOR 发布周期**内同时兼容上一版本 `schema_version`，或对明确不支持的旧版返回可诊断的版本不兼容响应（`8.5`）。
- **DERP Runner 与 `derper` 绑定**：受管 `derper` 与同机成员验证用 `tailscaled` 必须锁定到经验证的**同一上游 git revision**（`PRD 9.3`, `9.6`），禁止混合发布不匹配版本。

### 2.2 SQLite 迁移与禁止不安全降级（`T30`, `8.7`）

- `Server` 与 `Manager` 各自维护独立版本化迁移脚本（向前递增，禁止修改已发布迁移文件的历史语义）。
- 升级前必须通过 SQLite 原生在线备份接口（`VACUUM INTO` / Backup API）保存一致快照。
- 若旧版本程序检测到更高版本的本地状态或数据库 schema，**必须拒绝启动并给出明确的升级/恢复指引，严禁静默降级覆盖状态目录**。

---

使用 [Windows Full 核心更新](../deploy/full/WINDOWS-MIGRATION.md#已确认的-full-更新) 时，核对上一代已批准清单、目标 Full 清单、新恢复程序及安装入口。
必须在接收端 v5 完成验收后切换。保留已签名的旧目录和备份。独立 MSI 的包标识与文件时间戳会变化，
两轮构建须复核内嵌文件内容、安装条件和最终签发清单。不得以一次构建的签名替代另一次构建的签名。

按 [ADR-0077](adr/0077-windows-managed-refresh.md)，兼容独立接管和全新安装的单文件包另含已签名的
`Maintenance`。此组件绑定本次目标 Full，与原有 `Recovery` 分开校验。首次安装的 MSI 和已接管的
保留身份程序各有独立的文件清单及更新来源，不得互换。版本说明分别列出可接受的旧清单、
已验证的安装来源、是否需要中断 VPN、业务确认窗口和现场实测边界。上游显示版本不能代替完整包摘要。

## 3. 发布产物清单、签名与上游合规（`PRD 11.3`, `11.4`, `T56`）

每次正式发布（`v0.x` 里程碑制品及 `v1.0.0+`）统一使用 [.github/release-template.md](../.github/release-template.md) 模板，按统一命名规范（`<component>_vX.Y.Z_<os>_<arch>.tar.gz`/`.zip`、`Observer-Setup-vX.Y.Z-x64.exe`、`FlClash-Observer-vX.Y.Z-arm64-v8a.apk`）配套发布以下校验与合规文件：

| 产物 / 清单 | 发布与校验要求 |
|---|---|
| 原生程序 | `observer-server`、`observer-agent-lite`、`observer-agent-full`、`observer-derp-manager`、`observer-derp-runner`（附同 revision `derper` 及验证 `tailscaled`）、`observer-cli`（覆盖支持平台矩阵） |
| 多架构镜像 | 按 [ADR-0086](adr/0086-derp-product-boundary.md) 与[镜像计数规则](RELEASING.md#docker-怎么计数)发布 Server 与 DERP 两个产品，分别锁定 Linux amd64、arm64 和父索引摘要。同版核心与采集器由 Server 镜像交付，Manager 和 Runner 由 DERP 镜像交付 |
| 开发镜像 | 按 [ADR-0072](adr/0072-local-collection-and-rebind.md) 使用独立的 [GHCR 入口](CI.md#开发镜像的发布隔离)，标签仅为 `sha-<40位提交号>`。同名标签与目标摘要不符时拒绝发布。开发标识不能作为产品版本或版本清单标签 |
| Windows 客户端 | `Observer-Setup-vX.Y.Z-x64.exe` / MSI（应用层允许未签名；**驱动层复用合规上游微软 WHQL 签名 `wintun.dll`**；不得要求关闭安全防护） |
| Android 客户端 | `FlClash-Observer-vX.Y.Z-arm64-v8a.apk`（使用项目独立 Release Keystore 签名；签名密钥与普通 CI 凭据物理隔离） |
| 校验与签名清单 | 全部制品的 `SHA256SUMS` + **独立签名发布清单（`RELEASE_MANIFEST.txt.sig`）+ 可信验证公钥** + 构建溯源（不得将 SHA-256 哈希宣称为发布者身份认证） |
| 合规文档与源码 | `SBOM`、`LICENSE`、`NOTICE`、第三方声明、版本兼容矩阵（`T57`）、对应上游补丁与 **GPL 衍生制品（`mihomo-observer` / `FlClash-Observer`）完整对应源码及构建脚本** |

---

## Windows Full 更新渠道

[ADR-0121](adr/0121-windows-signed-update-channel.md) 对应 T30、T56、T63。以下约定适用于开发中的可选渠道。两条 GitHub 发布工作流不自动建立站点，不保管私钥或发布渠道清单。

1. 组装同时包含首次安装与迁移的安装入口时，可额外传入 `-updates-root`（结尾带斜杠的 HTTPS 目录）、`-updates-channel`、`-updates-pub`（单个 Ed25519 公钥 PEM）。渠道身份须与安装入口、首次安装和迁移身份各自独立。未指定这组三个参数时不联网。签署前核对两次构建的内嵌内容、桌面构建标记、渠道信息及 `BUILD.txt` 中的版本。打包阶段沿用原有 `-pack-signed` 流程。
2. 仅对已独立验签的 `Observer-Setup-x64.exe` 使用 `go run ./scripts/prepare-windows-channel -setup <成品> -setup-pub <安装入口公钥> -channel <渠道> -version <版本> -sequence <递增正整数> -issued <UTC秒> -expires <UTC秒> -out <新文件>`。工具核对成品内签署版本、长度和摘要，只写未签名的规范 JSON，保留末尾换行。有效期不超过 30 天。旧版未记录精确版本的文件只能按原方式离线使用。
3. `preview` 仅使用内部迭代名，`beta` 使用 `vX.Y.Z-beta.N`，`stable` 使用 `vX.Y.Z`。渠道内版本不得降低，替换记录必须提高序号。同版本的修订必须另发新版本才会收到升级提示。撤回时先停止提供对应成品，撤回信息和恢复步骤仍按下节执行，不能把旧版本标成新版本。
4. 复核发布日期、过期时间及上一条记录后，独立渠道签名机对原始 JSON 字节签名。由发布者将成品放到根目录下 `sha256/<64位小写摘要>/Observer-Setup-x64.exe`，再原子发布 `windows-amd64/<渠道>.json` 及同名加 `.sig` 的 64 字节原始签名。不得使用重定向、内容改写、自动压缩或登录跳转。客户端在下载及打开前重新验签，仍由向导执行备份、确认及回退。

## 4. 安全热修复与发布撤回（Yank / Rollback）

- **安全修复 SLA（[SECURITY.md](../SECURITY.md)）**：高危漏洞确认后 24 小时内完成评估与临时缓解公告，目标 7 天内发布修复补丁版本（依赖上游修复时同步披露上游进度）。
- **缺陷版本撤回**：若已发布版本出现导致数据损坏、安全边界失效或安装不可逆故障的回归：
  1. 立即在 GitHub Release 与发布清单中标记为撤回（Yanked/Deprecated），保留历史 Tag 但停止推荐；
  2. 发布说明中给出明确的客户端/DERP 回滚步骤（参考 `T30` / `T80`）与受影响状态目录恢复方法。
