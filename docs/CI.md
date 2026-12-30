# CI 验收与发布预检

依据 [PRD v1.4](../PRD.md) 第 11.3、11.4、13、14、15.3 节，T27、T40、T41、T55–T57、AT01–AT35、A05。
设计见 [ADR-0062](adr/0062-ci-release-acceptance.md)，测试条件见[测试规范](TESTING.md)，版本规则见[发布规范](VERSIONING.md)。

**主干和 PR 输出验收回执，两个版本入口输出发布计划。** 常规 CI 的 Linux 任务在运行器内构建并复核本地 OCI 镜像。这三条流程没有发布写权限，不创建标签或 Release，不登录镜像仓库、推送镜像或部署。开发镜像仅通过下表第四条流程交付。
CI 不持有发布私钥、Android 发布证书、服务器或 Tailnet 凭据。开发构建不作为客户安装包交付。
准备发版时见[版本数量、平台分工与附注标签示例](RELEASING.md)。两条入口共用一份产品清单，预检不会组装产品文件。

## 工作流入口

| 工作流 | 触发条件 | 结果 |
|---|---|---|
| [CI](../.github/workflows/ci.yml) | 主干推送、目标为主干的 PR、手动运行 | 七项必需任务和一项汇总。成功后保存 `acceptance.json` 30 天 |
| [Beta 预发布](../.github/workflows/release-beta.yml) | 新建 `vX.Y.Z-beta.N` 标签，或在 `main` 手动选择已有标签 | `prerelease: true`，`make_latest: "false"`。列出未完成的 P0 和待复核的扫描组 |
| [正式版](../.github/workflows/release-stable.yml) | 仅在 `main` 手动选择已有 `vX.Y.Z` 标签 | `prerelease: false`，`make_latest: "true"`。扫描有发现、缺少签名或缺少必需证据都会失败 |
| [GHCR 开发镜像](../.github/workflows/ghcr.yml) | 仓库维护者手动运行，限原仓库受保护的 `main` 当前提交，须通过对应推送 CI | 构建并回读两个双架构索引，发布作业仅推送 GHCR 提交标签，保存 `IMAGES.json` 与 `images.env` 30 天 |

两个版本入口分别生成 `beta-plan-<run>-<attempt>` 或 `stable-plan-<run>-<attempt>`，保留 14 天。
其中 `release-plan.json` 明确标记 `mode: "ci-only"`、`publishes: false` 和 `payloadBytesCheckedInCI: false`。
`signedInventory` 只统计通过验签的清单条目，`products` 为三个平台的产品文件之和，`total` 另含合规文件、源码归档和镜像索引。无归档的 Beta 为 `null`，工作流摘要也会提示数量未知。
`releaseNotesMarkdown` 保存按相同清单生成的[发布页草稿](RELEASING.md#如何检查发布页)。无归档的 Beta 为 `null`。候选链接尚需实际交付与回读核验。
`make_latest` 只是计划参数。`0.x` 仍是里程碑版本，不能宣称达到 v1.0 GA。Alpha、RC 和带构建后缀的版本暂不走这两个入口。

### 开发镜像的发布隔离

按 [ADR-0072](adr/0072-local-collection-and-rebind.md)，仅 `ghcr-development` 环境的发布作业授予 `packages: write`。构建作业校验主干推送回执，单独保存输入与 OCI 布局 1 天，发布作业按制品 ID 回读，核对程序、索引、主干指向和 CI 尝试号。权限、摘要、分支或回执异常时停止。依赖扫描发现会提示复核，开发镜像不能作为正式发布验收。审批配置、镜像名、重试与部署见 [GHCR 操作指南](../deploy/docker/README.md#github-container-registry-开发镜像)。

## 怎样读一次 CI 结果

| 必需任务 | 自动核对内容 |
|---|---|
| `go-scaffold` | Go 格式、模块完整性、静态检查、普通与竞态测试、架构守卫、编译和语句覆盖率。单独运行 G08 的 SQLite 并发读写、在线备份、保留清理和磁盘预算 |
| `private-dashboard` | Web 依赖、单测、构建和浏览器验证。检查私有中继的角色权限、三节点隔离收发、管理签名和丢回执恢复。用重放的 Full 补丁做[本机路径切换实验](TESTING.md#full-私有路径切换)，逐项核对选择器、本机接口和传输层的测试结果，包括双中继择优、直连回切条件改变时重新计数、权限、服务撤销和会话失效。核对容器入网命令、面板资源和软件物料清单（SBOM） |
| `linux-full` | 固定上游补丁、amd64 开发包、[原生合装和 ARM64 仅接收端套件](SYSTEMD.md)的构建与只读校验、断网容器对照、迁移故障恢复、包摘要与部署示例。核对 Full 压缩包内全部五个程序、两套原生包各自的接收端和 Windows x64 Lite，逐个生成并回读清单、扫描依赖。接收端还核对面板资源与 npm 锁文件。另核对[私有中继进程权限与无 VPN 拒绝](../test/phase4/roles.sh)、[双架构程序、SBOM、两个本地 OCI 索引、默认与分机 Compose 配置](../deploy/docker/README.md) |
| `embedded` | Mihomo 和 FlClash 补丁与适配器、三种目标产物、SBOM、断网容器里的入站重载与首连。未验证实机 Android 生命周期 |
| `windows-full` | 原生安装条件与受限 MSI 会话、模拟迁移与恢复、采集短测、[Full 回执与 HTTP 流量](../test/phase5/FULL-FEEDBACK.md)、Lite 和 Full 接收端重新绑定、GUI 和客户端接口、x64 与 ARM64 开发包及 SBOM。在同一作业[无签名构建独立 Android Full](adr/0113-android-ci-review.md)，核对 APK、13 种异常输入及包内原生库扫描。未对现网执行安装 |
| `docs-check` | PRD 稳定编号、文档链接、格式、公开文档双语互链 |
| `supply-chain` | 工作流静态检查、CI 与发布规则测试、Go 根模块源码与两份 npm 锁文件扫描 |

[指定测试检查](../scripts/ci/go-test.mjs)核对 Go 实际通过的测试名和包结果。缺项、跳过必需测试或空匹配都失败。
Windows 作业会将只读预览作为资源加载，检查安装向导、诊断窗口、旧桌面正常退出和独立转换保护。
在受限 Windows Installer 会话核对维护条件和安装表，使用模拟事务核对中断恢复。桌面测试覆盖共享管道在连接过程中关闭。
桌面必检项包括[设备清单](adr/0067-inline-device-directory.md)的首屏滚动范围、同名设备关联、活跃选路、并发刷新、切页释放、退出顺序和原生选择，以及[双对端测量](adr/0068-paired-focus-and-quality.md)的授权与结果隔离。采集程序另验单目标兼容、排除本机与接收端、状态帧优先级。实际 WebView2 叠放和真实设备收发需单独验收。
[独立安装](adr/0065-windows-independent-install.md)的真实切换、重启、驱动和回滚仍需可恢复的专用系统验收。
Web 作业逐项核对主面板、偏好设置、本机 Full、同机采集器和私网告警 5 组浏览器测试。历史数据准备和 Playwright 执行分别计时。
前四组共用一次测试进程，本机 npm 限时 210 秒，CI 竞态运行限时 300 秒，限流恢复必须真实等待服务端返回的 60 秒。私网告警另起进程，限时 90 秒。采集器详情须核对按需读取、窄屏、刷新和折叠清除。私网接口另验采样与接收顺序、重复提交、鉴权和撤权。

Linux 构建会打开实际生成的 Full 压缩包，核对载荷、服务单元和更新清单。兼容旧单元的验证另用固定旧清单。原生迁移测试在一次性断网容器内运行，逐项核对 34 个具名结果。仅交叉编译、解析合成回执或通过部分用例均不满足该作业。见[开发验证](../test/phase3/DEVELOPMENT-25H.md)。

25h 开发线新增后台服务、签名渠道、Linux 升级、Android 发现和告警必测项。Windows 覆盖实际用户的 DPAPI、单实例进程异常退出、重开和拒绝同名服务，使用合成配置。桌面注册必须覆盖首次待批、匿名复核时暂不可用、服务端要求延后重试、原时限内获批及首次快照。遇到身份不符、拒绝或撤销则停止，不能把混合错误视为临时故障。单独的 90 秒用例使用正常时钟、接收端和 SQLite，核对四次新回执、三个连续区间及逐路径收发量。另一个用例在接收端已提交而客户端尚未收到回执时中断进程，核对重放去重、停报和重连。两个独立测试进程还通过 Windows 命名管道逐一检查后台状态、本机、接收端、对端和 Full 快照。桌面必测项还核对旧核心识别、后台开关、更新渠道选择与路径预设。自动启动、无人登录上报和真实 SCM 恢复必须另按[验证机清单](../test/phase3c/BACKGROUND-25H.md)记录。普通构建、CI 或合成恢复不能代替实机证据。
[覆盖率摘要](../scripts/ci/coverage.mjs)按语句数统计并展示测试规范第 5.3 节的建议值。低于建议值单列提醒。
只有声明且没有可测语句的包标为未测。该摘要不提供性能、控制面或联网验收结论。

[扫描脚本](../scripts/ci/scan.mjs)还在各平台任务中核对服务端、Linux Full、Mihomo、Windows 开发程序。
Go 按组内不同的公告编号计数，npm 按各锁文件的审计总数计数，组间可能重叠。
工具故障、无效报告或漏扫会使 CI 失败。有效报告中的发现保留计数并阻止正式版预检，Beta 预览会标明待复核。
实际运行会使用 Go 漏洞库和 npm 官方审计服务。二进制命中需要结合源码、平台和使用路径复核。
结果对应当次扫描时间，旧回执不代表当前仍安全。

最后的 `CI acceptance` 即使前置任务失败也会尝试生成摘要。只有七项都成功、五组扫描都有结果、
[验收矩阵](TESTING.md)与 PRD 的 35 个编号和约定优先级相符时，才生成 `ci-acceptance-<run>-<attempt>`。
回执只含允许的字段，不包含日志、业务内容或签名私钥。`fieldAcceptance: "separate"` 表示实机证据另审。
需要现场授权的 VPN 迁移、设备登录、DNS 与证书、真实 Tunnel、Android、长时间压测和独立签发都不在普通 CI 执行。

## 保护主干与核对 PR

主干首次通过后，在仓库 `Settings → Rules → Rulesets` 新建分支规则集，目标指定 `main`。
建议启用 `Require a pull request before merging`、`Require status checks to pass`、
`Require branches to be up to date before merging`、`Restrict deletions` 和 `Block force pushes`。
把 **`CI acceptance`** 选为必需检查，来源选 GitHub Actions。保持绕过列表为空，保存时选择 `Active`。
个人独立维护时可先设置为 0 人批准，另有审阅者时再要求至少 1 人批准。

沿用经典保护规则的仓库可在 `Settings → Branches` 编辑 `main`，同样选择 `CI acceptance`。
只选 `Dependencies and release policy` 会漏掉其他六项检查。要将要求同时应用于管理员，勾选 `Do not allow bypassing the above settings`。

目标为 `main` 的 PR 创建、重开或更新时，检查页应出现七项前置任务和汇总任务。
汇总必须对应当前合并测试提交，旧提交、手动执行和发版预检的结果不能代替它。
Beta 与正式版工作流均不在 PR 触发，不要把它们设为必需检查。
当前工作流不监听 `merge_group`，启用合并队列前要另行适配并验证。
若找不到检查名，先确认该仓库最近七天内成功运行过对应检查。
详见 GitHub 的[规则集配置](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/creating-rulesets-for-a-repository)
和[必需检查故障排查](https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/troubleshooting-required-status-checks)。

## 版本预检如何绑定主干

1. 负责人按[版本规范](VERSIONING.md)同步更新两份变更日志。标签所在提交须各有一个非空的
   `## [X.Y.Z] - YYYY-MM-DD` 或 `## [X.Y.Z-beta.N] - YYYY-MM-DD` 小节，允许版本前有 `v`，两边日期必须相同。
2. 只接受同名且直接指向 `main` 第一父链提交的带注释标签。版本数字不能有多余前导零，Beta 的序号从 1 开始。
   轻量、嵌套、重命名标签和仅在合入前侧支出现的提交都会被拒绝。预检从主干检出检查程序，不执行标签中的构建脚本。
3. [共用预检步骤](../.github/actions/release-preflight/action.yml)按仓库、完整提交和主干 `push` 查找最近一次 `ci.yml`。
   必须已成功结束。只下载与该次运行编号和重试次数一致的回执，校验归档摘要，并在生成计划前重查运行和回执。
   PR、手动 CI、过期产物或上一次重试均不能顶替。旧流程没有新回执时，应先让被测主干提交通过新流程。
4. Beta 没有签名档案时仅做预览。存在档案就必须整套验证。正式版必须配置独立核实的仓库变量
   `RELEASE_VERIFY_KEY`（Ed25519 SPKI PEM 公钥），且已有以下签名证据。不要向变量或仓库写入私钥。

## 本地核验候选制品

本节的 `observer-release-v1` 是跨平台交付清单。Windows Full 包内的[组件清单](../internal/release/windows.go)
即使同名也有独立格式和签名用途。保留包内原有验证，不用私有测试包的密钥代替发布信任根。

发布负责人准备独立的交付目录、空的元数据目录、下载的主干回执和证据索引。
`proofs.json` 是恰含 `AT01` 到 `AT35` 的对象，值为脱敏验收报告的 64 位小写 SHA-256。
Beta 未完成项填写 `null`。正式版只有 AT19 可填 `null`，AT34 仍须提供 P0 部分的证据。
保留原报告并核实来源、版本和测试范围。签名只能证明签署人确认过这些摘要，不能证明报告内容真实。
不得把节点标识、凭据、真实地址、原始记录或压测数据写入索引。

[制品检查程序](../scripts/ci/manifest.mjs)只接受明确列出的普通非空文件。所有候选目录都需要
`CHANGELOG.md`、`COMPATIBILITY.md`、`CONTRIBUTING.md`、`LICENSE`、`NOTICE`、`PROVENANCE.json`、
`RELEASE_PUBLIC_KEY.pem`、`SBOM.cdx.json`、`SECURITY.md`、`THIRD_PARTY_NOTICES.txt`、`UPGRADE.md`
和至少一项实际产品。公钥用标准 SPKI PEM、LF 换行。产品命名见[发布模板](../.github/release-template.md)。
包含 Mihomo 或 FlClash 就必须提供 `gpl-source-<tag>.tar.gz` 和对应的构建脚本。
正式 v1 及以上还要齐备平台矩阵、Windows EXE 或 MSI、Android APK、镜像摘要清单 `IMAGES.json`。
在实际交付目录执行 `prepare` 和 `verify` 时，按 [ADR-0063](adr/0063-container-platforms.md) 检查索引格式、同版标签、双平台摘要和 Full 组件配对。正式 v1 及以上缺少 DERP Manager 时阻止交付。只读发布工作流只看到清单内的文件名、长度和摘要，无法替代实际文件检查。
程序检查名称、尺寸、摘要与签名。许可证、SBOM 内容、镜像溯源、GPL 源码完备性、驱动和 APK 的平台签名由负责人另审。

以下命令只读候选目录。示例版本用于说明参数，不代表已存在发行版。使用 Node.js 24，在仓库根目录执行。

```sh
node scripts/ci/manifest.mjs prepare ./payload ./metadata ./acceptance.json v1.2.3 ./proofs.json
```

此步只生成无签名的 `RELEASE_MANIFEST.txt` 和 `SHA256SUMS`。独立签发人先复核交付字节、来源和报告，
再于 CI 之外签署清单原始字节，返回 64 字节的 Ed25519 分离签名 `RELEASE_MANIFEST.txt.sig`。
验证时从独立可信渠道取得公钥，不能使用交付目录自带的副本作为信任来源。

```sh
node scripts/ci/manifest.mjs verify ./payload ./metadata ./acceptance.json v1.2.3 ./trusted-release-public.pem
```

验证通过后，仅将上述三份元数据作为后续主干提交归档在 `release-evidence/<tag>/`。
清单绑定仓库、版本、标签所指提交、回执摘要、文件名、尺寸、文件摘要、校验和文件摘要和验收报告摘要。
CI 只读取这些元数据。最终发布前还须对实际待分发字节再次运行 `verify`，核对原始证据并获得发布授权。

## 修改流程时的本地回归

在干净副本中按 [AGENTS.md](../AGENTS.md) 执行 Go、竞态和文档检查，并运行下列检查。
测试中的标签位于临时 Git 仓库，签名私钥只在测试进程内存中生成。

```sh
node --test scripts/ci/*.test.mjs
go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12 -color
```

需要复核某个指定测试时，在工作流规定的目录中重跑对应的 `node …/go-test.mjs` 命令。
如需查看失败细节，在隔离环境中运行相同参数的 `go test -race -count=1 -mod=readonly`，不要上传原始输出。
