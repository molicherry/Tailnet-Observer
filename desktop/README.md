# desktop/ — Windows 完整客户端（Observer Desktop）

> Phase 3C 开发中。仅供隔离环境验证，尚未通过 Windows 发布和迁移验收。
> 权威依据：[PRD.md](../PRD.md)（`D03`、`T18–T22`、`T28`、`T56`；第 7.4 节）

## 关键交付约束

- **发布基线**：Windows 10/11 x64（ARM64 仅构建验证，是否正式支持视实机与驱动测试而定）。
- **Server 兼容范围**　Windows Server 2022（20348）、2025（26100）的原生 x64 桌面体验版，限独立服务器和成员服务器。按 [ADR-0046](../docs/adr/0046-windows-server-full.md) 排除域控制器和 Server Core。桌面检查会显示受支持的 Server 年份与内部版本。各版本都要独立验收。
- **分层签名策略（`T56`）**：
  - 应用层安装器（`Observer-Setup-x64.exe` / MSI）、GUI、服务与 CLI **允许未签名发布**，但必须提供独立签名发布清单、可信验证公钥、SHA-256 校验和与构建溯源，并在安装文档明确 SmartScreen 提示；**禁止要求用户关闭 Windows 安全防护**；
  - 内核网络驱动层**必须复用经核对许可的上游微软 WHQL 签名 `wintun.dll`**。
- **能力边界**：不支持 Tailscale SSH 服务端、Taildrop GUI / Taildrive 文件共享及 Fast User Switching（详见 `PRD.md` 7.4 节对照表）。

## 现在可以验证的功能

设计见 [ADR-0024](../docs/adr/0024-windows-full-local.md)，实际测试见 [本轮记录](../test/phase3c/LOCAL-2026-12-15.md)。

| 文件 | 用途 |
| --- | --- |
| `tailscaled.exe` | 固定上游系统核心，包含 `observer_full` 的只读帧。与原版同名服务及状态冲突，不能并行运行 |
| `tailscale.exe` | 同一上游的命令行程序。任何登录、网络开关和设置变更都必须由本机用户明确执行 |
| `observer-agent-full.exe` | 单独的私网采集程序。只支持 `full-inspect`、`full-join`、`full-check` 和 `full-run` |
| `Observer-Desktop.exe` | Wails 和 Vue 3 的普通用户窗口。读取本机系统、服务和网络聚合状态，检查同目录驱动并提供脱敏文本导出。托盘可显示、隐藏和退出窗口。通过本机安装及权限检查后才提供连接操作 |
| `observer-doctor.exe` | G04 预检命令 `doctor`。不加载驱动，未连接完整后端时以 3 表示尚未就绪。其旧 `service` 原型不作为 VPN 服务使用 |

桌面读取系统服务和本机状态需要相应权限，拒绝访问时显示未知。服务在其他目录时单独说明。
窗口可见时每 30 秒刷新，隐藏时清除旧数据。可见对端与活跃对端来自同一次本机状态，
密钥过期另计，缺数据不按零处理。按[本机观测规则](../docs/adr/0028-desktop-observed-paths.md)
仅对活跃且密钥未过期的对端统计 IPv4 直连、IPv6 直连、设备中继与路径未确认。首选 DERP 区域不能证明实际路径。
启动方式来自本机服务配置。自动启动不代表已通过注销、重启或无人值守验证。
[版本和升级状态](../docs/adr/0033-windows-build-status.md)仅使用本机证据。窗口显示桌面版本
`v0.0.0-dev` 与运行核心报告的版本。另一目录中的服务需单独迁移。
本包不查询在线更新、不支持直接升级或降级。版本匹配不代表通过发行验签。
托盘图标不可用时可继续使用窗口。
退出桌面会停止本窗口启动的采集，保留 VPN 和其他独立启动的任务。WebView 不接收节点列表、登录 URL、凭据或原始日志，
不读取其他客户端的状态目录，也不向远程服务提供本机控制通道。

## 本机操作边界

[ADR-0027](../docs/adr/0027-windows-local-control.md) 约束桌面操作。检查到原版客户端、不受支持的平台、
不匹配的 Wintun、未知服务归属或权限不足时，窗口只显示检查结果。普通构建目录没有控制入口。
具备下列条件的测试安装才会按当前状态提供可用操作。

- 核对 MSI 的安装目录、服务配置、实际程序、核心构建信息和运行实例。每条本机控制连接都要验证
  系统命名管道由该服务进程或它启动的同一核心程序持有。调用者还需具备读取和同步检查
  进程的权限。失败时保持只读，不请求提权。
- 当前用户的官方配置支持登录、退出账号、连接和断开。登录只在系统浏览器打开本次官方通知，
  仍需用户在官方页面批准。断开保留账号，退出需要再次登录。客户端支持设置是否接受 DNS
  与子网路由、无人值守、选择或取消出口节点、申请或停止发布本机为出口节点。
  发布仍受网络审批约束。退出、断开或调整路由可能中断远程业务，发布出口可能影响其他设备。
- 操作只能从当前窗口发起。Windows 原生提示逐项确认，60 秒后过期，取消后重新刷新。
  每次提交前复查服务实例、账号、节点和相关设置。只提交对应字段。请求回执和实际网络状态
  分开显示。窗口或托盘退出不会撤销已确认设置，亦不停止系统 VPN。
- 临时菜单只显示符合条件且名称可区分的在线出口。不会在界面或导出中列出完整网络清单、
  账号、登录链接和机器凭据。不会修改全网 MagicDNS、控制策略或驱动。
  配对使用下面的独立私网流程，监控开关不会启动系统服务、切换账号或修改路由。

## 从固定源码构建

Windows x64 使用 Go 1.27.4、Git、Node.js 24。前端资源必须先构建。所有命令在仓库根目录开始，
输出目录必须是 `build` 下的新目录。构建所需的依赖、模块和补丁见[上游清单](../docs/UPSTREAM.md)。

```powershell
Set-Location desktop/frontend
npm ci --ignore-scripts
npm test
npm run build
npx --no-install playwright install chromium
npm run test:browser
Set-Location ../..
go run -mod=readonly ./scripts/build-windows-full -desktop -arch amd64 -out win-full-x64
go run -mod=readonly ./scripts/build-windows-full -desktop -arch arm64 -out win-full-arm64
```

构建器为每个 PE 核对架构、子系统、Go 版本、主包、编译标签和构建设置。开发目录保留
`BUILD.txt`、上游许可和第三方声明、`SHA256SUMS` 和未签名的 `RELEASE_MANIFEST.txt`。
同包 CLI 和核心的短版本为 `1.106.6-dev`，长版本为 `1.106.6-dev-observer-full`。
[本次构建复核](../test/phase3c/SETUP-2026-12-21.md)单列 x64 执行与 ARM64 静态核验。
首次安装可直接在验签后的 x64 向导中选择「全新安装」，完成后打开桌面客户端登录。无需先安装原版。
已有原版时先更新 Observer Server，再使用[分步安装和恢复向导](../deploy/full/WINDOWS-MIGRATION.md#图形安装与恢复)核对是否适合迁移。
保留原版安装目录与恢复材料，不可手工覆盖 `tailscale.exe` 或 `tailscaled.exe`。
不传 `-desktop` 可只构建四个命令行程序。普通开发目录不包含驱动。
打包只使用 Windows 系统工具，从原始 [Wintun 压缩包](https://www.wintun.net/) 中核对
固定的 amd64 DLL 和许可。将原包放在下面指定的位置，无需从已安装客户端提取 DLL。

```powershell
go run -mod=readonly ./scripts/build-windows-full -desktop -arch amd64 -out win-msi -msi-wintun build/wintun-0.14.1.zip
```

开发包的安装前提需要单独做[原生搜索检查](../docs/TESTING.md#windows-安装条件)。
已知早先的 16 表版本在 `AppSearch` 阶段报错 2228，应从修正后的源码重建。
详情见[复现记录](../test/phase3c/HOST-GATE-2026-12-16.md)。不可手工更改已验签的安装包。

按 [ADR-0032](../docs/adr/0032-windows-installer-inventory.md)，成功打包后在 MSI 旁生成
`Observer-Setup-x64.cdx.json`。先核对最终 MSI 中的表和内嵌 CAB，再记录 15 个成员的文件名、
文件编号、未压缩长度和 SHA-256。安装器摘要取自本次完成的 MSI，驱动另标出原始压缩包摘要。
安装器、清单和外部 `BUILD.txt` 均由同一份 `SHA256SUMS` 覆盖。清单位于安装器之外，
记录的内部 `BUILD.txt` 不含最后追加的文件摘要表。核验方法见[离线回读](../test/phase3c/LOCAL-2026-12-15.md#安装器文件清单复核)。

另有[两种架构的离线归档测试](../docs/TESTING.md#phase-3c-windows-full-定向回归)，
检查官方压缩包、DLL、机器码、缓存信任和跨架构拒绝。ARM64 仍只提供开发构建。
打包命令只生成并回读安装包。安装包中的服务表将登记自动启动的 `Tailscale` 服务，卸载表
负责停止和删除该服务。不存在自动控制网络的向导或后台远控接口。
安装器核对上述平台范围，拒绝已有服务、状态目录、原版安装目录或目标目录冲突。
重装及修复不在开发包的支持范围，卸载前还要复核服务路径。
现有客户端的身份迁移、驱动卸载及网络恢复没有在本轮验证。**请勿在日常电脑或依赖 RDP
才能找回的主机上运行这个未签名测试安装包。** 没有独立恢复手段时停止实机步骤。

## 已有原版客户端时

按 [ADR-0030](../docs/adr/0030-windows-migration-preflight.md) 在仓库根目录单独构建预检程序。
它不随干净安装包运行。以下命令只读本机，不要求管理员权限。

```powershell
go build -mod=readonly -trimpath -buildvcs=false -o build/observer-migrate.exe ./cmd/observer-migrate
if ($LASTEXITCODE) { throw 'build failed' }
.\build\observer-migrate.exe check-original
```

退出码 3 表示已完成检查，迁移仍受阻。1 表示检查或报告失败，2 表示命令不支持。
普通 Windows 构建只开放 `check-original`。报告区分服务配置、运行进程、磁盘程序的固定版本与缓存签名、
原版状态文件属性、Full 目录冲突。访问被拒绝和未找到分开报告，程序绝不读取或解封原版状态。
版本处于支持范围不能证明当前进程与文件一致，也不能用于放行安装或保留身份。
隔离验证可使用[离线测试包](../deploy/full/WINDOWS-MIGRATION.md#windows-server-可执行的检查)。
[独立迁移构建](../deploy/full/WINDOWS-MIGRATION.md)另提供限时切换与本地恢复。
它不与 MSI 混用。[Server 2025 现场试用](../test/phase3c/SERVER-2026-12-20.md#真实切换与显式回退)
已用私有签名包验证新身份登录、RDP 端口连通与原版恢复。重登模式下原版和 Full 独立保存设备身份。
[同机保留原节点](../deploy/full/WINDOWS-MIGRATION.md#同机保留原节点身份)须另行构建和独立签名，
[Server 2025 同机试用](../test/phase3c/PRESERVE-SERVER-2026-12-20.md)中节点 ID 和双栈地址保持不变。
回退后首次 RDP 端口检查超时，后续五轮均通过。两种模式切换都会中断 VPN。
各系统的完整发布和迁移验收仍未完成。

## 私网接入

先使用支持 [Full 画像](../docs/PROTOCOL.md) 的私网 Server。
仅在已登录、配套系统核心和本机业务都验证通过的测试机上继续。在私网看板的采集器页选择
Windows Full，核对目标 IP、稳定节点标识和网络标识。可选择文本或下载命令文件。
命令使用当前用户的独立目录 `$env:LOCALAPPDATA\TailnetObserver-Full`，不能混用原 Lite 配置和队列。
在私网页面核对申请后独立批准。停止 `full-run` 只结束前台采集，不变更系统 VPN。
更换用户、节点或目标时重新授权，不能移动旧凭据或历史队列。

### 从桌面启动和停止采集

按[桌面监控约束](../docs/adr/0029-windows-desktop-monitor.md)，在已核实的安装中连接后，
点击“启动采集”并在原生提示中确认。只使用当前用户默认 Full 目录。首次配对仍使用上面的
`full-join`。若同一目录已有命令行采集任务，保留原进程，窗口无法代它上报或关闭它。
窗口会在启动和停止期间每两秒复核一次，最多五次，之后按正常间隔刷新。隐藏期间暂停界面刷新。

- 采集通过已绑定的私网目标申请授权。首次上报前需获批。已有授权队列在无法确认目标在线时
  可以离线缓冲，不能据此认定当前有上报权限。
- 界面区分上报授权、采样缺口、投递重试和已收到的批次回执。时间取自本机收到确认的时刻，
  可能对应补传的旧数据。缺少当前身份时不沿用旧状态。导出只含聚合计数和状态。
- “停止采集”只停止本窗口这一轮。即使核心服务不可用，也能请求停止。退出桌面时该任务随之结束，
  隐藏到托盘时继续运行。保留已有配对与待传队列，不设置随机器启动的采集任务。

## 发行验证和实机门槛

开发包的每个程序可从根目录生成 [Go 清单和桌面联合清单](../docs/TESTING.md#phase-3-开发程序的-go-组件清单)。
桌面联合清单用 `-desktop-lock desktop/frontend/package-lock.json` 将随包第三方声明、
程序内嵌公告与 npm 锁文件交叉核对。保留随包的完整声明，另行检查未覆盖的原生组件、驱动和许可。

[验签程序](../cmd/observer-verify/main.go)需要从独立可信渠道获得 Ed25519 公钥与预期版本，
不能信任制品目录内自行提供的钥匙。签名方将原始的 64 字节分离签名放在
`RELEASE_MANIFEST.txt.sig`。签名内容是清单文件的完整字节，包括结尾换行。清单绑定平台、
版本与按文件名排序的校验和文件。以下为调用格式，变量由发行方通过独立渠道提供。

```powershell
go run -mod=readonly ./cmd/observer-verify -public-key $TrustedPublicKey -version $ExpectedVersion -arch amd64 $ReleaseDirectory
```

未签名的开发目录应被拒绝。缓存的 Authenticode 验证只说明该次本机验证结果。
发布前仍需要核对证书与吊销、驱动来源和再分发许可、完整 SBOM、源码对应关系和发布清单信任链。
若 SmartScreen 或系统策略阻止运行，应停止并复核来源，保持 Windows 安全防护开启。
AT11、AT12、AT28 的逐项补测清单见[验证记录](../test/phase3c/LOCAL-2026-12-15.md)。

### 核对解包后的程序文件

在独立验签基础上，可以用[文件核对工具](../scripts/check-windows-payload/main.go)比对一份
静态的程序目录。适用当前 x64 MSI 的 15 个程序与说明文件。需要原始的完整签名发行目录、
可信渠道取得的公钥与预期版本，以及另一份处于静止状态的程序目录。
从独立可信的源码目录构建，工具应放在两个待检目录之外。不要将用户配置、备份或密钥放入任一目录。

```powershell
go build -trimpath -mod=readonly -buildvcs=false -o build/check-windows-payload.exe ./scripts/check-windows-payload
if ($LASTEXITCODE) { throw 'build failed' }
.\build\check-windows-payload.exe -public-key $TrustedPublicKey -version $ExpectedVersion $ReleaseDirectory $ProgramDirectory
```

`$ReleaseDirectory` 包含 MSI、文件清单、外部构建记录、校验和、发行清单与独立签名。
`$ProgramDirectory` 只包含安装器交付的文件。工具复用发行验签结果并读取固定文件名，
按实测内容重建两份材料。拒绝普通开发目录、未签名发行目录、缺件、额外条目或内容不一致。
拒绝时先保留现场，不要为通过校验增删文件。代码 0 表示本次文件比对一致，1 表示无法确认，
2 表示用法有误。当前只支持与本版工具配套的 `v0.0.0-dev` 文件布局，没有通用的跨版本承诺。

核对不启动或加载程序，也不检查当前服务进程。运行中的目录可能继续变化，
请在获准的安装和重启验证点使用稳定副本。验证范围见[离线实验](../test/phase3c/LOCAL-2026-12-15.md#签名发行目录与程序文件的核对)。
