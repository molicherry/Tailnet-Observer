# 从版本号到交付清单

依据 [PRD v1.4](../PRD.md) 第 11.3、11.4、14 节，T27、T30、T40、T41、T55–T57、AT01–AT35、A05。
版本兼容和撤回规则见 [VERSIONING.md](VERSIONING.md)，工作流的权限和证据边界见 [ADR-0062](adr/0062-ci-release-acceptance.md)。

## 打一个标签会得到什么

**一个标签对应一个项目版本、一个渠道。** 同一版的 Linux、Windows 和 Android 文件共用该标签。
例如 `v0.8.0-beta.1`、`v0.8.0-beta.2`、`v0.8.0` 分别是三个版本。每个都需要独立的标签和变更记录。
项目版本独立于打包的 Tailscale、Mihomo 等上游版本。发版前同步更新[兼容矩阵](../COMPATIBILITY.md)、[升级与恢复](../UPGRADE.md)和两份中文版本。CI 对照源码检查 Full 的上游版本、提交、遥测配置与数据版本。发行附件须按标签和实际证据限定支持范围，不能直接把开发预览写成已验收版本。

| 操作 | 推送时 | 需要手动复查时 | 每次预检成功的结果 |
|---|---|---|---|
| 新建并推送 `vX.Y.Z-beta.N` | 自动运行 [Beta pre-release CI](../.github/workflows/release-beta.yml) | 在 `main` 选该工作流，输入已存在的完整标签 | 1 份 `beta-plan-<run>-<attempt>`，计划标为 Pre-release，不设为 Latest |
| 新建并推送 `vX.Y.Z` | 不自动运行发布预检 | 在 `main` 选择 [Stable release CI](../.github/workflows/release-stable.yml)，输入已存在的完整标签 | 1 份 `stable-plan-<run>-<attempt>`，计划为正式渠道并请求 Latest |
| Alpha、RC、带 `+build` 的标签或分支名 | 没有可用的发布渠道 | 两个入口都不接受 | 0 份有效计划 |

每份计划只有 `release-plan.json`，在 Actions 保留 14 天。预检未通过就没有可用计划。
当前两条流程只读，**自动创建 0 个 GitHub Release、0 个客户安装包、0 个镜像**，也不部署或签名。
主干和 PR 的 Linux 任务另行验证本地 OCI 镜像，不向镜像仓库上传，也不作为客户附件保存。

[GHCR 开发镜像](../deploy/docker/README.md#github-container-registry-开发镜像)使用独立手动入口，限受保护主干已通过推送 CI 的当前提交。镜像标签固定为 `sha-<40位提交号>`。一次完整交付包含两个多平台索引，按回读摘要部署。不得把开发索引改名当作 Beta 或正式版，Git 标签不会触发这个入口。
主干 CI 的 `acceptance.json` 是测试回执。它和发布计划都不能交给客户安装。
标签已经公开时，即使预检失败也不会自动撤回标签。

## 选版本号

- 预览同一目标版本，从 `-beta.1` 开始递增。所有数字段使用十进制且不带前导零，标签以小写 `v` 开始。最长 64 个字符。
- 修复兼容性缺陷递增 PATCH，新增向后兼容功能递增 MINOR。破坏性调整先做 ADR 和兼容、迁移评审，遵循[协议窗口](VERSIONING.md)。
- `v0.x.y` 走正式渠道时仍是里程碑。发布说明明确本次实际覆盖的系统和功能。`v1.0.0` 才是首个 GA 目标。
- Beta 转正式版时，另写正式版日志，重新取得该提交的主干回执和该版本的独立签名。不要移动 Beta 标签或改包名当作正式版。

## 哪些文件给谁用

下表描述[交付清单校验器](../scripts/ci/manifest.mjs)的 **v1 及以上正式版目标**。
这里只列可分发的产品文件，未验收的模块不能据此宣称已经可用。Beta 和里程碑按当次已核验的文件列出。

| 产品 | Linux amd64、arm64 各一份 | Windows x64 | Android arm64-v8a | 文件数 | 用途 |
|---|---|---|---|---|---|
| `observer-server` | ✓ | — | — | 2 | 私网接收、存储、网页概览与拓扑。部署监控时先选它 |
| `observer-agent-lite` | ✓ | ZIP | — | 3 | 保留已有 Tailscale，读取本机可用状态 |
| `observer-agent-full` | ✓ | — | — | 2 | Linux 增强核心与逐对端计数，使用前核对新装或迁移条件 |
| `Observer-Setup` | — | EXE 或 MSI | — | 1 或 2 | Windows Full。统一向导支持新装与迁移，独立 MSI 只用于干净安装 |
| `mihomo-observer` | ✓ | ZIP | — | 3 | 需要独立 Mihomo 增强内核的环境 |
| `FlClash-Observer` | — | — | APK | 1 | Android 应用，复用原有出站，保留原 Flutter 界面 |
| `observer-derp-manager` | ✓ | — | — | 2 | 受管 DERP 的独立管理端，权限与 Server 分开 |
| `observer-derp-runner` | ✓ | — | — | 2 | 仅用于受管 DERP 主机，核对配套的中继和验证组件版本 |
| `observer-cli` | ✓ | ZIP | — | 3 | 命令行查询、自检、诊断 |

**9 类产品，19 或 20 个产品文件。** Linux 7 × 2 = 14，Windows 3 个 ZIP 加 1 或 2 个安装入口，Android 1 个 APK。
Windows EXE 和 MSI 属于同一版本，用户按场景选一个。已有原版时按[迁移说明](../deploy/full/WINDOWS-MIGRATION.md)使用 EXE。
兼容矩阵单列支持的系统，交叉编译成功不代表新增受支持平台。

| 交付目录内容 | GA 数量 | 命名或用途 |
|---|---|---|
| Linux 归档 | 14 | `<component>_<tag>_linux_<arch>.tar.gz`，架构为 `amd64` 或 `arm64` |
| Windows 归档 | 3 | `<component>_<tag>_windows_amd64.zip` |
| Windows Full | 1 或 2 | `Observer-Setup-<tag>-x64.exe`、`Observer-Setup-<tag>-x64.msi`，至少一种 |
| Android | 1 | `FlClash-Observer-<tag>-arm64-v8a.apk` |
| 源码与镜像索引 | 2 | `gpl-source-<tag>.tar.gz` 含完整对应源码和构建脚本。`IMAGES.json` 列出镜像引用和摘要，镜像本身另计 |
| 文档、溯源及公钥 | 11 | 下列固定文件 |

`<tag>` 始终含 `v` 和适用的 Beta 后缀。11 个固定文件为
`CHANGELOG.md`、`COMPATIBILITY.md`、`CONTRIBUTING.md`、`LICENSE`、`NOTICE`、`PROVENANCE.json`、
`RELEASE_PUBLIC_KEY.pem`、`SBOM.cdx.json`、`SECURITY.md`、`THIRD_PARTY_NOTICES.txt`、`UPGRADE.md`。

从目标提交原样取出 [LICENSE](../LICENSE) 和 [NOTICE](../NOTICE)。单独分发 SDK 时附上同一份 MIT 正文。按[上游与分发说明](UPSTREAM.md)核对本次实际包含的组件，另行准备 `THIRD_PARTY_NOTICES.txt`、适用许可及完整对应源码。项目署名文件只列出主要上游来源。

GA 交付目录合计 **32 或 33 个文件**。另在元数据目录保留 `RELEASE_MANIFEST.txt`、`RELEASE_MANIFEST.txt.sig` 和 `SHA256SUMS` 共 3 个文件。
若一起分发，合计 35 或 36 个文件。这个口径不含 Git 托管平台的仓库快照、测试回执和容器仓库里的镜像。
含 Mihomo 或 FlClash 就必须有对应 GPL 源码。Beta 或 `0.x` 有签名归档时，至少需要 11 个固定文件和 1 个实际产品，不能只交源码或镜像索引。

## 如何检查发布页

有已验签的归档时，打开 Actions 任务摘要中的「发布页草稿」，或查看 `release-plan.json` 的 `releaseNotesMarkdown`。无归档 Beta 的这个字段为 `null`。人工复核后才能把草稿放入 Release 正文。

1. 常用下载按 Windows Full、Linux Full、Android、Observer Server 排列。同一行只显示清单中存在的平台。只有 MSI 时提示仅限干净安装，缺少常用产品时明确显示「本次未提供」。
2. 展开高级下载，按需选 Lite、MSI、Mihomo、DERP 或 CLI。无附件的可选项会隐藏。校验、对应源码与合规文件在另一个折叠区。
3. 下载区从清单提取文件名，另列签发时生成的 3 份元数据。清单本身不能证明文件已经上传。逐项复核下载链接、摘要、支持矩阵、更新顺序、已知问题和恢复说明。不要复制签名链接、内部地址或登录信息。
4. 页面分组只涉及 Release 正文。托管平台自动列出的附件、源码快照仍然独立显示。

### Docker 怎么计数

同一项目标签可对应多个镜像仓库。每个镜像名只有一个同版标签，由[多平台索引](https://docs.docker.com/build/building/multi-platform/)指向 `linux/amd64` 和 `linux/arm64`。实际部署首选签名清单中的索引摘要。

| 用途 | 镜像名 | 索引数 | 可运行的平台镜像数 |
|---|---|---|---|
| 接收端、面板、Full 核心和采集命令 | `observer-server` | 1 | 2 |
| 私有中继、独立审批和任务拉取 | `observer-derp` | 1 | 2 |

按 [ADR-0086](adr/0086-derp-product-boundary.md)，[构建与发布](../deploy/docker/README.md)共 **2 个索引、4 份平台镜像**。Manager 和 Runner 随 DERP 镜像交付，运行时分别授权。构建证明不计入可运行平台数。交付目录仍计 1 个 `IMAGES.json`。原生程序的下载矩阵与 Docker 分开计数。缺少实机验收仍不能正式发布。

## 标签说明怎么写

三种文本面向不同读者。将实际发布内容写在同一份变更记录里，再分别提炼。

1. **变更日志**给升级者。先在 [英文日志](../CHANGELOG.md) 和 [中文日志](zh-CN/CHANGELOG.md) 的 `[Unreleased]` 下方各归档一个非空版本节，保留未交付的条目。两份标题用相同版本和有效日期。下例只演示格式。
2. **附注标签**给查看 Git 历史的人。第一行写项目名、完整标签和一句变化。空一行后概括适用人群、可见变化、兼容与恢复、已验证范围及限制。Beta 要写希望验证的场景，正式版要写与上一正式版相比的变化和升级顺序。
3. **Release 页面**给下载者。按[发布页模板](../.github/release-template.md)核对上面的草稿，补上本版变化、已验证的升级路径及限制。将来有发布授权才使用。当前预检核对附注标签对象、提交和双语日志，不校验标签正文，不会将正文自动复制到发布页。

```markdown
## [0.8.0-beta.1] - 2026-12-23

### Added

- Windows Full shows bytes and packets sent to and received from each peer over the last measured interval.
```

```markdown
## [0.8.0-beta.1] - 2026-12-23

### 新增

- Windows Full 展示本机在最近采样区间与每个对端的收发字节和包数。
```

可直接复制[预发布标签模板](release/beta-tag.txt)或[正式渠道标签模板](release/stable-tag.txt)，替换所有尖括号字段。下面是一个 Beta 附注示例，仅演示写法。

```text
Tailnet Observer v0.8.0-beta.1 · Windows Full 对端收发统计

适用范围为 Windows Full 测试用户。请在「对端连接」核对本机合计和单个设备的收发量。
首次打开需等待两次连续采样。缺测显示横线，收发包数不能用于推算丢包率。
本轮验证覆盖合成数据和桌面浏览器，真实跨设备流量仍待核对。
升级前保留原程序和匹配的恢复材料。需要退出试用时按 Windows 迁移指南操作。
完整变更见 CHANGELOG.md 和 docs/zh-CN/CHANGELOG.md。
```

## 发版人操作顺序

1. 先合入双语日志、兼容与升级说明。记录主干 **push** 到该提交的最新成功运行、重试次数和完整提交号。维护者应检查 `CI acceptance` 和扫描结果。目标提交必须位于 `main` 的第一父链。PR、手动运行或不同提交的绿灯无法替代这次回执。
2. 先检查本地 Git 标签作者信息，避免把私人邮箱、地址、日志或凭据公开。将填好的附注保存为仓库外的 UTF-8 纯文本。发布前先确认版本号未被使用。
3. 若准备签名归档，根据[候选制品核验步骤](CI.md#本地核验候选制品)在 CI 外独立签发并对实际文件执行 `verify`。只将上述三份元数据放入 `release-evidence/<tag>/`，经后续 PR 合入 `main`。标签仍指向原被测提交。这样可以绑定提交号，也避免把签名清单写回它所签的提交。无归档 Beta 可先预览，归档后在 `main` 手动复查同一标签。
4. 仅在准备公开标签时，按下列命令分步执行。用被测主干提交的完整 SHA，不能在合入证据后直接取新的 `HEAD`。推送前核实标签对象、目标和附注内容。

```sh
git fetch origin main --tags
git rev-list --first-parent origin/main
git ls-remote --tags origin "refs/tags/<tag>"
git tag -a -F "<notes.txt>" "<tag>" "<tested-main-sha>"
git cat-file -t "refs/tags/<tag>"
git rev-parse "refs/tags/<tag>^{commit}"
git tag -l "<tag>" --format="%(contents)"
```

确认远端没有同名标签、对象类型为 `tag`、解析出的提交与 CI 一致、附注已复核，才单独推送该标签。遇到命令报错或同名标签就停下核对，不强推、不批量推送。命令参数见 [git tag](https://git-scm.com/docs/git-tag) 和 [git push](https://git-scm.com/docs/git-push)。

```sh
git push origin "refs/tags/<tag>:refs/tags/<tag>"
```

5. 按上表检查对应工作流。下载计划并核对 `release.tag_name`、`release.target_commitish`、`ci.run`、`ci.attempt`、`securityReviewRequired`、`pendingP0` 和 `signedManifestSHA256`。在 `signedInventory` 查看清单声明的分平台数量、产品数和总数，无签名归档时值为 `null`。`publishes` 与 `payloadBytesCheckedInCI` 均为 `false`。
6. 两个渠道均须另行核对真实文件、代码签名、GPL 义务、平台实测、回滚方案及发布授权。预检通过后到此停止，当前没有自动公开发布步骤。

## 哪些情况必须停下

- 主干回执保留 30 天。回执过期、重试次数变化或摘要变化时，核对该提交的最新成功主干推送记录和对应回执，重新准备受影响的证据。不要复用旧签名。
- Beta 无归档时只预览，待办项将在计划中列出。只要提供归档就要完整验签。正式渠道包括 `v0.x.y`，要求五组扫描均无发现、独立可信的 `RELEASE_VERIFY_KEY` 公钥和签名归档。35 项验收索引须齐全，正式渠道仅 AT19 可暂缺报告摘要，AT34 的 P0 部分必须有证据。
- 自动检查只证明所核对的记录满足规则。Windows 复核 Wintun 与安装组件，Android 必须使用独立发行密钥。不要把任何私钥放入仓库或 CI。
- 已推标签有误时先停止分发，保留历史并按[撤回规范](VERSIONING.md)说明影响、恢复和替代版本。需要改动发布内容时递增版本号。
