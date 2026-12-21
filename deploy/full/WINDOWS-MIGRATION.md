# Windows Full 原版迁移与限时恢复

开发验证版。对应 [PRD](../../PRD.md) U02、D03、D04、T22、T28、T30、T40、T42、T56、AT11、AT12、G04。
参见 [ADR-0030](../../docs/adr/0030-windows-migration-preflight.md)、
[ADR-0039](../../docs/adr/0039-windows-migration-trial.md)、
[ADR-0047](../../docs/adr/0047-windows-migration-signing.md)、
[ADR-0048](../../docs/adr/0048-windows-preserve-identity.md)、
[ADR-0049](../../docs/adr/0049-windows-full-1066-setup.md)、[ADR-0051](../../docs/adr/0051-windows-setup-steps.md)
与[中断测试](../../test/phase3c/MIGRATION-2026-12-16.md)。

现有原版无需卸载。只考察兼容性时使用只读预检。检验回退代码时使用离线验证包。
普通 MSI 仅用于干净安装。真实试用需要独立签名、切换前已核验的恢复服务、可恢复快照、
维护窗口和独立于 VPN、远程桌面的控制台。缺少任一项时不要切换。

### 连接和身份

服务仍注册为 `Tailscale`，试用时改由专用的 Full 程序运行。任何模式切换都会停止原版，
已经建立的 VPN 内远程桌面连接可能中断。提前保存工作。恢复后重新检查身份、地址和可达性。

| 试用方式 | 设备与登录 | 已验证范围 |
|---|---|---|
| [重新登录](#限时试用与人工确认) `--relogin` | 原版和 Full 独立保存配置。首次使用 Full 在同一 Tailnet 重新登录，产生新节点，地址和设备授权可能变化 | Server 2025 已验证端口连通及原版恢复 |
| [保留身份](#同机保留原节点身份) `--preserve-identity` | 两个服务程序先后使用同一台机器的原状态。要求稳定节点 ID、地址、名称、账号、标签与策略均一致，不发起新登录 | [Server 2025 实测](../../test/phase3c/PRESERVE-SERVER-2026-12-20.md)保持原节点和双栈地址，显式回退后首次 RDP 端口探测曾超时 |

两种候选独立构建和验签。不要复制原版状态或用地址代替身份核验。以下构建、签发和实机命令以重新登录为例。

## 图形安装与恢复

首次安装无需预装 Tailscale，也无需迁移。使用包含全新安装和迁移组件的已验签 x64 安装包，
从欢迎页点「下一步」，在「选择安装方式」中主动选择可用项，再核对操作和影响。可以返回或取消。
原先的单次确认版不会自动更新，分步向导须使用新签发的安装入口。

| 这台电脑的情况 | 如何选择 | 确认后会发生什么 |
|---|---|---|
| 首次使用，未检测到原程序、服务、状态或恢复材料 | 全新安装 → 安装 | 运行配套 MSI。完成后以普通用户打开 `Observer-Desktop.exe` 登录，按需单独注册采集器 |
| 已有符合条件的原版 | 迁移现有 Tailscale → 准备迁移 | 部署配套组件并检查恢复条件，停服前另行确认，保留原节点身份 |
| 已有配套的恢复目录 | 继续或恢复已有迁移 → 查看迁移 | 校验原记录，继续核对或恢复，保留原截止时间 |

选项不可用时先看本机检测结果。不要删除原状态或备份来启用全新安装。选择页至确认页之间如果本机条件改变，
向导会停止，重新检查后再选择。只读预览的最后一步是「结束预览」，不会运行安装或恢复程序。

本节适用于 [Windows Full 1.106.6 开发版](../../test/phase3c/SETUP-2026-12-21.md)。
上述 Server 2025 现场记录的候选版本为 1.106.4。禁止手工覆盖原版 EXE，也不要用新版接管旧试用记录。
在已经使用 Observer 的环境，先更新接收端并验证旧上报，再切换客户端。同一个 Windows Full 采集器
升级后可向原目标按序补发旧队列。保留 Tailscale 节点身份不等于完成 Observer 注册。首次切换至 Full
须独立注册采集器，不要移用 Lite、其他目标或设备的凭据和队列。接收端若不认识新的上游提交，会拒收
新数据。不要改写版本或删除队列。

### 先做只读检查

可直接双击 `Observer-Preview-x64.exe`。它没有安装载荷，使用当前权限，仅核对平台、服务布局、
运行程序、版本、缓存签名和文件属性。命令行使用 `.\Observer-Preview-x64.exe --check` 得到 JSON。
返回码 0 表示已输出报告，是否满足初步条件看 `action`。`process_access`、`state_access` 分别表示
缺少核对进程或状态文件属性的权限。可用管理员权限重跑同一检查，禁止为此修改原版访问权限。

| 结果 | 对应操作 |
|---|---|
| `clean` | 未发现原版服务、程序或状态。只有包含已签名 MSI 的安装入口能继续，Windows Installer 还会自行检查条件 |
| `preserve` | 原版的基本条件符合。安装入口只准备同机保留身份试用，尚未验证实际状态格式、无人值守等条件 |
| `resume` | 发现已有恢复目录。须核对原配套签名和事务，不能据此推断 Full 正在运行 |
| `blocked` | 暂停并根据 `reasons` 处理。不得自动重登、降级、卸载或覆盖已有文件 |

### 使用私有安装包

1. 将完整交付目录解压到本机固定磁盘的新目录。先用独立渠道取得的校验器和公开指纹核对安装入口。
   执行 `observer-verify.exe -public-key SETUP_PUBLIC_HEX -version v0.0.0-dev.setup -arch amd64 ABSOLUTE_SETUP_DIR`。
   核对退出码为 0。公开指纹为公钥 DER 的 SHA-256，校验器入参是公钥原始 32 字节的十六进制，两者不能互换。
   目录内保留全部七个文件。不要仅复制 EXE、使用包内提供的未知校验器或关闭 Windows 安全防护。
2. 在独立控制台双击 `Observer-Setup-x64.exe`，核实来源并按系统提示使用管理员权限。该入口不接受自动批准参数。
   干净主机只调用已验签的 MSI，禁用自动重启。若 Windows Installer 报告需要重启，请在维护窗口处理。
   干净安装后的登录、连接和卸载沿用[桌面说明](../../desktop/README.md)。
   全新安装至此结束。以下步骤仅用于已有原版或恢复记录的设备。
3. 已有原版时，先确认可以部署配套程序。安装入口只创建新的固定目录。再次确认恢复条件后，向导会
   核对或首次建立 `TailnetObserverRecovery`，检查自动启动、失败恢复配置和实时心跳，随后做迁移预检。
   检查失败或拒绝切换均保留原服务。已准备的文件和恢复服务可能保留，再次打开可继续检查。
4. 仅在满足[真实试用前置条件](#真实试用前置条件)后确认切换。原版会暂停，已建立的远程桌面连接可能断开。
   两次备份、原状态交接、原节点和策略核对均通过后，从另一台设备独立比对节点及地址，验证双向可达。
   接着实际检查远程登录、应用、DNS、路由和无人值守。两次确认都通过才能保留新版。
   选择“否”请求立即回退。未在原有 15 分钟窗口内确认、意外重启或检查失败时由恢复流程处理。
   关闭窗口不会替代确认，不会重置时限。显示恢复结果后仍须独立复测业务。
5. 再次打开同一套程序可继续待确认的事务，或对已保留的 Full 申请恢复原版。若配套 Recovery 仍可信而
   Full 丢失或不匹配，只能走 `windows wizard --restore-only`，仍要人工确认并通过回退检查。
   恢复服务、受保护的备份和记录继续保留。向导打不开时，在独立控制台用原配套
   `observer-migrate.exe windows status` 核对。若显示 `console-required`，按下文处理，不要删除锁或手动改状态。

### 构建和核对安装入口

使用 Go 1.27.4、原生 Windows x64 与 `windres.exe`。从仓库根目录执行，输出位于 `build` 下的新目录。

```powershell
go run -mod=readonly ./scripts/build-windows-setup -preview -out preview01
if ($LASTEXITCODE) { throw 'Preview build failed.' }
```

在完成[同机候选](#同机保留原节点身份)和[干净安装 MSI](../../desktop/README.md)的独立签名及内容核验后，
使用各自信任的 Ed25519 公钥 PEM。以下参数均为公开材料。可以成对省略 `-msi` 与 `-msi-pub`，
或成对省略 `-migration` 与 `-migration-pub`，至少包含一种安装方式。入口、同机迁移和 MSI 使用不同发布身份。

```powershell
go run -mod=readonly ./scripts/build-windows-setup -out setup01 -setup-pub SETUP_PUBLIC_PEM -migration SIGNED_PAIR -migration-pub PRESERVE_PUBLIC_PEM -msi SIGNED_MSI_DIR -msi-pub MSI_PUBLIC_PEM
if ($LASTEXITCODE) { throw 'Installer assembly failed.' }
```

`SIGNED_PAIR` 含签名后的 `Full`、`Recovery` 目录。`SIGNED_MSI_DIR` 是含 MSI、组件清单、构建记录和签名元数据的目录。
构建器复核各自签名、来源和文件，嵌入所选包，核对图形子系统和管理员权限声明。
构建结果还缺外层独立签名，禁止直接运行。私有清单签名与应用的 Authenticode 签名须分别记录。

MSI 和入口的专用签名目录分别为 `windows-msi`、`windows-setup`，两者按下方[发布方](#发布方)
约束另行批准和保管。独立核对实际内容、`BUILD.txt`、内层 SHA-256、所有清单和许可证。
在构建机执行 `bash scripts/sign-windows-setup.sh check ROLE SHA256SUMS_PATH MANIFEST_SHA256`。
其中 `ROLE` 只能是 `msi`（`v0.0.0-dev`）或 `setup`（`v0.0.0-dev.setup`）。先签 MSI，最后签入口。
发布机仅接收对应的清单，每项放在专用目录下新建的 `ROLE-清单摘要前16位/ROLE.manifest`。
在独立断网进程执行下列已核对的[签名工具](../../scripts/sign-windows-setup.sh)，拒绝重用输出目录。

```sh
unshare --net -- env -i PATH=/usr/bin:/bin LC_ALL=C /bin/bash /opt/publisher/sign-windows-setup.sh sign ROLE PUBLIC_DER_SHA256 MANIFEST_SHA256
```

将 `signed/ROLE.sig` 作为同目录清单的 `RELEASE_MANIFEST.txt.sig`，保留 64 字节原始签名。
通过外部校验器分别验证目录，核对建包记录和目标，再交付。没有对应的独立发布身份时只做只读预检与隔离测试。

## Windows Server 可执行的检查

根据 [ADR-0046](../../docs/adr/0046-windows-server-full.md)，Windows Server 2022（20348）及
2025（26100）原生 x64 桌面体验版的独立服务器和成员服务器可以执行平台检查和迁移预检。
Server Core、域控制器、其他版本及无法确认的系统不能进入迁移。受支持的平台仍须分别核验驱动、
权限、恢复服务和正式签名。隔离测试只使用模拟服务，保留原版 Tailscale 与远程桌面。

1. 构建机使用 Windows x64、PowerShell 7.3 或更高版本、Go 1.26.1 和根模块依赖。
   仓库根目录执行下列命令。输出目录名和归档名均须未占用。省略 `-IncludeInventory` 可只生成隔离测试。

   ```powershell
   ./scripts/build-windows-migration-lab.ps1 -Name winlab01 -IncludeInventory
   ```

2. 仅在获准的私有测试机使用此未签名验证包。通过独立可信渠道核对构建机给出的 ZIP 和程序 SHA-256。
   同包的 `SHA256SUMS` 只能辅助检查内容。发现任何差异立即停止，不能关闭系统防护。
   在新的私有目录解压，使用普通用户运行。无需安装 Go、驱动或服务。

   ```powershell
   Get-FileHash -LiteralPath .\observer-migration-lab.exe -Algorithm SHA256
   .\observer-migration-lab.exe '-test.run=^TestWin' '-test.count=1' '-test.timeout=180s' '-test.v'
   if ($LASTEXITCODE -ne 0) { throw 'Isolated migration checks failed.' }
   ```

3. 只有看到两组进程中断实验和最终 `PASS`、退出码为 0、没有跳过才算隔离验证通过。
   程序仅中断自己启动的合成子进程，在用户临时目录测试权限、保护、损坏记录和独占锁。
   禁止将真实备份或配置放入测试目录。结束后可移除这次的测试目录和归档。
4. 仅当需要并获准检查本机时，另行核对 `observer-migrate.exe` 摘要并运行
   `.\observer-migrate.exe check-original`。它检查安装和状态文件属性，不读取原版状态内容。
   退出码 3 表示已生成受阻报告。1 表示检查失败，2 表示参数不支持。符合条件的服务器报告
   `windows_server_x64_target=true`、`windows_10_11_x64_target=false`。预检会在原版服务
   正在运行且布局标准时核对进程映像、文件版本和缓存签名。平台不匹配时报告
   `supported_windows_x64_required`，不读取程序信息。`unknown` 和 `not_checked` 不能据此判定签名无效。
   即使外部条件满足，`ready` 仍为 `false`。此包不含迁移试用入口，不能授权切换。

## 单独构建迁移候选

本节供维护者在隔离构建机使用。按[桌面开发说明](../../desktop/README.md)准备前端和固定驱动归档。
用 Go 1.27.4 在 Windows x64 执行，示例只生成不可切换的无签名开发文件。

```powershell
go run -mod=readonly ./scripts/build-windows-full -out trial01 -desktop -migration-wintun build/wintun-0.14.1.zip
```

- 生成 `build/trial01/Full` 和 `build/trial01/Recovery`。两份清单目标分别是
  `v0.0.0-dev.migration` 和 `v0.0.0-dev.recovery`。禁止混入普通 MSI 或仅供验证的二进制。
  实际试用还须在构建时提供 `-migration-pub PUBLIC_PEM`，只接受单份 Ed25519 PKIX 公钥 PEM。
  缺少信任根时真实命令不可用。构建机不接收私钥。
- 发行方独立核对后分别为两份 `RELEASE_MANIFEST.txt` 提供分离签名。
  用目录外独立验证器和独立取得的同一公钥（32 字节的 64 位十六进制表示）逐一验证。
  发行签名和驱动签名都要核对。临时测试签名不得用来授权主机操作。

```powershell
observer-verify.exe -public-key PUBLIC_HEX -version v0.0.0-dev.migration -arch amd64 .\build\trial01\Full
if ($LASTEXITCODE) { throw 'Candidate verification failed.' }
observer-verify.exe -public-key PUBLIC_HEX -version v0.0.0-dev.recovery -arch amd64 .\build\trial01\Recovery
if ($LASTEXITCODE) { throw 'Recovery verification failed.' }
```

## 独立签名与交付核对

### 发布方

依据 [ADR-0047](../../docs/adr/0047-windows-migration-signing.md)，Linux 私有发布机的
`/var/lib/tailnet-observer-signing/windows-migration` 及其父级专用目录均须由 root 独占，
权限 `0700`，不经过符号链接。由发布方在断网的签名进程中使用
[OpenSSL](https://docs.openssl.org/3.5/man1/openssl-genpkey/) 生成专用 Ed25519 密钥。
只在首次建立发布身份时执行一次。目录已存在时停止，禁止覆盖密钥。私钥文件限 root 读写。
发布机管理员负责密钥保管与离线备份。仅将公钥和经独立核实的公钥指纹提供给构建和验证人员。

```sh
set -eu
umask 077
ulimit -c 0
cd /var/lib/tailnet-observer-signing/windows-migration
mkdir -m 700 authority
cd authority
openssl genpkey -algorithm ED25519 -out release.key
openssl pkey -in release.key -check -noout
openssl pkey -in release.key -pubout -out release.pub.pem
openssl pkey -pubin -in release.pub.pem -outform DER | sha256sum
```

### 构建与批准

在已核对工具链、桌面资源、上游修订和驱动归档的构建机上，以新目录构建。
先将 `release.pub.pem` 对应的 DER 指纹与发布方独立提供的记录比较。

```powershell
go run -mod=readonly ./scripts/build-windows-full -out trial02 -desktop -migration-wintun build/wintun-0.14.1.zip -migration-pub PUBLIC_PEM
if ($LASTEXITCODE) { throw 'Migration build failed.' }
$review = ./scripts/check-windows-migration.ps1 -Kit ./build/trial02 -ReviewUnsigned
$review | Format-List
```

[清单检查](../../scripts/check-windows-migration.ps1)逐项重算文件摘要，核对两个固定文件集合、
Wintun 摘要和构建记录。此时两项 `SignatureVerified` 均应为 `False`。核实构建来源、
驱动签名及[试用构建测试](../../docs/TESTING.md#phase-3c-windows-full-定向回归)后，分别记录
`Full`、`Recovery` 的 `ManifestSHA256`。禁止从未核验的归档中自动取出批准值。

### 分离签名

在发布机专用目录下，以 Recovery 清单摘要的前 12 位创建新的 `0700` 记录目录，拒绝覆盖。
只传入两份原始 `RELEASE_MANIFEST.txt`，分别命名为 `Full.manifest` 和 `Recovery.manifest`，
文件权限 `0600`。禁止改变字节、换行或附加编码标记。发布机独立比对两个完整摘要和公钥指纹。
可在已独立部署并审查工具的发布机上使用[签名工具](../../scripts/sign-windows-migration.sh)。
命令参数顺序是公钥 DER 的 SHA-256、Full 清单 SHA-256、Recovery 清单 SHA-256。
全部参数均为小写十六进制，不接受密钥路径或私钥内容。

```sh
unshare --net -- env -i PATH=/usr/bin:/bin LC_ALL=C /bin/bash /opt/publisher/sign-windows-migration.sh sign PUBLIC_DER_SHA256 FULL_SHA256 RECOVERY_SHA256
```

也可由发布方在独立网络命名空间内直接用
[OpenSSL pkeyutl](https://docs.openssl.org/3.5/man1/openssl-pkeyutl/) 的 `-sign -rawin` 对每份
已批准的清单原始字节做 Ed25519 签名。签后分别使用发布公钥和 `-verify -rawin -pubin` 核验，
每份签名必须恰好 64 字节。发布方记录审批、两个摘要、签名和对应公钥指纹。
私钥不离开发布机。专用发布机无需展开归档或接收项目源码。

### 验签

将已核验的二进制签名分别放入两个目录的 `RELEASE_MANIFEST.txt.sig`。若经文本通道传递
`Full.sig.hex`、`Recovery.sig.hex`，各自严格校验为 128 位小写十六进制后解码，使用独占新建
文件写入原始字节。不要将文本、PEM 或其他签名格式直接写入签名文件。
目录内只允许出现交付文件及其 `SHA256SUMS`、清单与签名。公钥和验证器均从独立渠道取得。

```powershell
./scripts/check-windows-migration.ps1 -Kit ./build/trial02 -Verifier VERIFIED_EXE -PublicKey PUBLIC_HEX
```

两项 `SignatureVerified` 必须都为 `True`。传输和解包后重做独立验签，比较两份已批准的清单摘要，
核对驱动和恢复程序内置公钥。保留开发标识，该签名仅授权经过审查的私有迁移制品。

## 真实试用前置条件

以下步骤在 [Server 2025 独立服务器](../../test/phase3c/SERVER-2026-12-20.md#真实切换与显式回退)
使用 1.106.4 验证了重新登录、端口连通和显式回退。各平台和新版本仍需独立验收。
手工试用须预置独立恢复服务。1.106.6 的图形向导可在管理员明确确认后首次建立该服务。
没有经独立验证的对应签名时仅做隔离验证。

| 对象 | 要求 |
|---|---|
| 主机 | Windows 10/11 或上述受支持的 Windows Server 2022/2025 桌面体验版，均要求原生 x64、本机管理员权限、独立控制台和已验证的快照还原方式。先实测原有 RDP、应用、DNS、路由及无人值守，保存非敏感基线 |
| 原版 | 标准 `Tailscale` 服务，独立 LocalSystem 进程，手动或普通自动启动。重登模式核对稳定版本原有范围及新增的 1.106.6，同机保留身份限下列三个版本。需要可核验的缓存签名、版本、标准文件位置、运行实例与内核地址 |
| 业务限制 | 普通节点，不带附加路由发布、退出节点、代理角色等定制。依赖固定 IP、原节点 ID 或原身份授权的设备不得直接沿用重登方案 |
| 候选目录 | 系统 Program Files 下的 `Tailnet Observer Full` 仅包含对应签名候选。重登时系统 ProgramData 下的 `Tailnet Observer Full\VPN` 须为空或尚不存在。保留身份时不接触该目录。两者均禁止重解析或手动指定路径 |
| 恢复目录 | 系统 Program Files 下的 `Tailnet Observer Recovery` 仅包含签名恢复目录。ProgramData 下同名私有目录限 SYSTEM 与本机管理员，工具检查所有者和受保护的权限。保留加密备份，禁止上传或导出 |
| 独立恢复服务 | 切换前核对 `TailnetObserverRecovery` 的程序、权限和实时心跳。要求独立 LocalSystem 进程、自动启动、无延迟和依赖。绝对路径加双引号，参数为 `windows guard`。失败动作须为 30 秒内重启，包含非崩溃失败。先验证开机启动和恢复能力 |

原版及候选的核心和工作进程须可唯一识别。维护期间冻结软件更新、其余采集器及手工服务变更。
不能仅依赖活动的 SSH、VPN 或 RDP 会话。不能复制原版状态到候选、改为宽松权限或导入旧上报队列。

## 限时试用与人工确认

以下命令由提升的管理员在已验签的 Recovery 安装目录中逐条运行，不得整段自动执行。
可使用独立控制台。若经明确授权改用 SSH，须先核实其回程独立于待切换的 VPN，保留云控制台
和快照作为后备。不能通过通用 SSH 回执获取登录链接或凭据。切换前实测当前远程桌面端口，
提前保存工作。`RUN_ID` 指本轮事务号，`EXPECTED_NEW_NODE_ID` 指独立核对的新稳定节点 ID。

1. `.\observer-migrate.exe windows plan` 检查信任根、备份条件、签名、原版身份、候选和恢复心跳。
   不切换服务。检查失败先查明原因。不通过任何信任例外继续。
2. 核实快照、控制台和业务基线后，执行
   `.\observer-migrate.exe windows begin --recovery-console --baseline-verified --relogin`。
   工具在停止原版前后分别保存受保护的备份，候选试用期间禁用自动启动。
   用 `.\observer-migrate.exe windows status` 核对事务号、步骤和 UTC 截止时间。
3. 在独立控制台中使用已验签候选目录的 `tailscale.exe` 走官方登录及节点批准流程。
   按提示保持原 DNS、接受路由、入站屏蔽和无人值守设置。不得把授权链接或凭据写入工单。
   如果登录命令先结束，先查当前服务及本轮授权状态。等待超时并不证明请求已失效。
   从独立可信来源核实同一 Tailnet 和新身份后执行
   `.\observer-migrate.exe windows verify RUN_ID EXPECTED_NEW_NODE_ID`。
   当前源码中的 `status` 与 `verify` 只在获取独占锁时等待，最长 2 秒。仍提示占锁时先核对当前阶段。
   不要删除锁文件、重启恢复服务或重复提交切换。等待不会延长原截止时间。
4. 必须在 15 分钟时限内重新核对 RDP、实际应用、网络策略和目标节点。
   全部符合时才运行 `.\observer-migrate.exe windows confirm RUN_ID --business-verified`。
   核实 `committed` 后保留原程序、独立状态、两份备份和恢复服务。另行验证跨重启及监控注册。
5. 放弃试用或回退已确认的事务，在独立控制台运行
   `.\observer-migrate.exe windows rollback RUN_ID --recovery-console`。
   恢复服务每 5 秒检查一次。超时、启动标记改变、时钟早于起点、身份不符或未完成的切换会触发恢复。
   恢复过程中只在原状态确实缺失、目录可信且服务已停时从受保护备份补回。原文件已变化时禁止覆盖。
6. `restored` 表示已核对原服务、启动方式和身份。继续实测业务及既有登录。
   三次恢复失败后进入 `console-required`。若停止候选前发现备份、目录或原状态无法核验，
   会保留仍在运行的实例。此时没有批准试用，禁止将其视为恢复成功。保留证据，在独立控制台检查，
   必要时从事先验证的主机快照恢复。不得删除记录、放宽签名或强行改写原版状态。

回退只恢复本机原版服务和身份。新节点可能仍作为离线设备出现在原网络，
其他设备可能保留指向该节点的主机路由。对照新旧稳定身份核实，勿直接删除原节点或手改路由。
正式验收须按系统分别记录干净安装、显式回退、超时、掉电、真实权限与业务恢复结果。

## 同机保留原节点身份

此模式对应 T22、T40、T42 和 AT12。只用于受支持的 Windows x64 同机交接。
原版必须是已登录的标准 1.104.7、1.106.4 或 1.106.6，已启用无人值守。Full 固定为 1.106.6。
试用时，恢复程序同时核对 Windows 核心版本和本机快照的固定提交。接收端对旧上报的兼容
不适用于同机试用。首批 1.106.6 恢复程序会误拒新版快照。请核对
[受影响的清单](../../test/phase3c/SETUP-2026-12-21.md#同机试用的快照版本检查)，
若命中则暂停迁移，保留原版和恢复资料，使用重新签发并经独立校验的修复包。
必须先满足[真实试用前置条件](#真实试用前置条件)。已有重登包、已签文件和旧服务心跳均不能代替本模式的核验。

### 构建与核验

下面命令只生成离线开发包，不会切换本机服务。

```powershell
go run -mod=readonly ./scripts/build-windows-full -out same01 -desktop -migration-wintun build/wintun-0.14.1.zip -preserve-identity
```

- Full 清单必须为 `v0.0.0-dev.preserve`，核心带 `observer_preserve`，记录中含 `0004-windows-preserve-identity.patch`。
  Recovery 目标仍为 `v0.0.0-dev.recovery`，须支持两版事务。禁止把重登候选改名或改清单后使用。
- 现场包另需经批准的公钥。构建时传 `-migration-pub PUBLIC_PEM`，在前述两次 PowerShell 清单核对中均加 `-PreserveIdentity`。
  使用[定向回归](../../docs/TESTING.md#同机保留身份的隔离验证)核对构建、签名和读写兼容。
- 发布机必须另行获准，专用目录为 `/var/lib/tailnet-observer-signing/windows-preserve`。
  使用该目录独立的 `authority`，禁止复用重登授权。清单记录子目录为 `preserve-<Full 摘要前 12 位>-<Recovery 摘要前 12 位>`。
  签名工具使用 `check-preserve` 和 `sign-preserve`，其余权限、隔离和验签要求同上。缺少批准时止于离线验证。

### 已授权主机的试用步骤

1. 从独立可信对端记录原稳定节点 ID，复核两类地址、节点名、标签、网络、DNS、路由及业务基线。
   在独立控制台逐步执行 `.\observer-migrate.exe windows plan --preserve-identity`。
   它只允许标准系统状态目录，检查文件权限、链接、存储格式、启动条件、候选签名和恢复心跳。
   Windows 可能把 SYSTEM 和管理员的两条目录授权各拆为当前目录和仅供继承的两条记录。
   只有原版目录允许这两种等价表示，具体约束见[权限检查](../../docs/adr/0048-windows-preserve-identity.md#原版状态目录权限)。
   预检拒绝时保留原权限并分析原因，不重置权限或将原目录授权套用到恢复目录。
   受 TPM 保护的内容须在停机后由上游提供程序打开。预检通过仍可能回退。
2. 只有快照、控制台、维护窗口和签名均已核实时才可执行
   `.\observer-migrate.exe windows begin --recovery-console --baseline-verified --preserve-identity`。
   原版停止后，候选独占打开原文件，禁止同时启动原版。不要执行 `tailscale up`、注销、切换账号或修改设置。
   需要登录、身份或策略变化都会触发恢复。不要用重登命令接续当前事务。
3. 用 `.\observer-migrate.exe windows status` 检查状态和截止时间。仅在 `awaiting-identity` 且对端已核实原身份时执行
   `.\observer-migrate.exe windows verify RUN_ID EXPECTED_ORIGINAL_NODE_ID`。同一 ID 并不能证明所有应用仍有权限。
4. 在 `awaiting-business-check` 验证双向网络、RDP 实际登录、业务、DNS 和路由。只做试验时执行
   `.\observer-migrate.exe windows rollback RUN_ID --recovery-console`，检查 `restored` 及恢复后的原业务。
   仅在明确批准保留 Full 且业务通过后，才可在 15 分钟内使用 `confirm RUN_ID --business-verified`。
   已确认的 Full 仍需交接记录和原状态。不要删除恢复服务、原程序或受保护的两份备份。
5. 恢复会保留已核对的最新正常写入。原文件缺失、摘要无法对应、存储策略不符或记录损坏时，
   不得用备份强行覆盖或创建新状态。恢复尝试耗尽后转入 `console-required`，从独立控制台处置。
   若不支持本模式，先恢复原版并复核业务，再为单独的重登候选重新评估授权和影响。

### 切换后如何识别正在运行的核心

同机切换沿用 `Tailscale` 服务名，原版托盘 `tailscale-ipn.exe` 可能仍随用户登录启动。
服务进程和子进程都叫 `tailscaled.exe`。在本机 PowerShell 用下面两条只读命令核对服务路径和后台版本。

```powershell
Get-CimInstance -ClassName Win32_Service -Filter "Name='Tailscale'" | Select-Object State, StartMode, PathName
(& 'C:\Program Files\Tailnet Observer Full\tailscale.exe' status --json --peers=false | ConvertFrom-Json).Version
```

本版确认保留后，服务路径应指向 `C:\Program Files\Tailnet Observer Full\tailscaled.exe`，
后台版本应为 `1.106.6-dev-observer-full`。默认命令行可能仍解析到原版，请保留原目录。
启动方式取决于原服务设置。[Server 2025 实测记录](../../test/phase3c/SETUP-2026-12-21.md#server-2025-正式确认)
记录了自动启动主机的结果。采集器注册单独核对。

### 回退时如何确认结果

- `recovering` 表示恢复尚未完成。保留独立控制台和恢复服务，使用 `windows status` 核对同一事务。
  不要重复执行 `rollback`，它会重置恢复尝试次数。不要删除锁、备份或交接文件。
- 当前源码在显式回退遇到原版首次就绪检查超时时，释放操作锁后最多再用 30 秒只读查询状态。
  仅接受同一事务的恢复结果。身份不匹配、需要登录、写入失败等情况不会进入这段等待。
  这不会延长 15 分钟试用、增加三次恢复上限或重复启动原版。现场签名包尚无自动查询。
- 看到 `console-required` 时保留现场，在独立控制台处置。看到 `restored` 后用原地址分别复核
  IPv4 和 IPv6、远程桌面登录及所需业务。记录首次尝试和后续结果，不能用重试成功代替首次成功。
  [本次现场记录](../../test/phase3c/PRESERVE-SERVER-2026-12-20.md)中，原版恢复身份后远程桌面端口曾短时不可达。
