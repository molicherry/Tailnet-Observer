# Windows Full 原版迁移与限时恢复

[统一客户端](../../desktop/README.md#新装与迁移后的客户端)沿用已验证的官方配置。全新安装与确认迁移后都使用
`Tailnet Observer Desktop` 打开网络设置和监控。全新安装独立运行。迁移默认保留原版程序和恢复记录，
确认迁移后可另行[检查独立安装条件](#转为独立安装)。两种安装都使用兼容的 `Tailscale` 系统服务名。
旧签名 MSI 的「Observer Desktop」条目归旧 MSI 所有。新版 MSI 由统一向导启动时不再创建这个额外入口，
独立使用 MSI 时仍会创建。现有快捷方式不被覆盖。更新已核实的旧桌面时，向导会请求它正常退出。
选择开机登录时使用新托盘仅影响已核实的快捷方式，不强制停服或退出账号。卸载或准备永久恢复原版前，
请在正常运行的 Full 上重开向导，通过「登录时启动」关闭 Observer 托盘自启。仍保留原版的迁移可以恢复原快捷方式。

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

首次安装无需预装 Tailscale，也无需迁移。单文件版只需一个已验签的 `Observer-Setup-x64.exe`。
安装、迁移、恢复、查看日志和配置监控共用同一个入口。用日常 Windows 账号双击安装包，仅在系统提示时授权提权。
**已经安装并确认 Full 的设备**可在「Windows Full 已在运行」页直接[配置监控](#配置监控)。无须重新迁移。
其他设备从欢迎页点「下一步」，在「选择安装方式」中主动选择可用项，再核对操作和影响。可以返回或取消。
原先的单次确认版不会自动更新，分步向导须使用新签发的安装入口。
21f 的安装入口在实际窗口中可能自动选中可用方式。请勿使用这批入口。
按实际取得的版本核对文件和摘要。[21h 的最终单文件摘要](../../test/phase3c/ENROLLMENT-2026-12-22.md#安装包)仅适用于该版。
[21g](../../test/phase3c/SETUP-2026-12-21.md#21g-单文件复现与签名) 已修复选项问题，尚无向导内的监控配置。
修复版首次进入选择页及从诊断返回时，
焦点在「重新检查」，所有方式均未选中。手动选择标有「可用」的方式才会启用「下一步」。

| 这台电脑的情况 | 如何选择 | 确认后会发生什么 |
|---|---|---|
| 安装器识别到受支持的旧版 Full 核心 | [更新 Windows Full](#已确认的-full-更新) → 准备更新 | 保留现有节点、配置和安装方式。准备期间 VPN 继续运行，另行确认后才会短暂断网 |
| Full 已在运行，核心与安装包匹配 | 打开客户端或配置监控 | 补齐、复用或更新匹配的桌面组件。已有采集授权保留，新设备用登录用户提出申请 |
| 运行已验证的旧版 Observer 桌面 | 更新并打开 | 先核验新版，再请求旧版退出，归档并换入新版。系统 VPN 保持连接 |
| 迁移已确认，仍保留官方安装 | 转为独立安装 | 先做只读检查。另行确认后才请求移除官方 MSI 并接管服务，可能暂时断网 |
| 首次使用，未检测到原程序、服务、状态或恢复材料 | 全新安装 → 安装 | 运行配套 MSI。完成后以普通用户登录，可继续配置监控，也可跳过 |
| 已有符合条件的原版 | 迁移现有 Tailscale → 准备迁移 | 核对无人值守和原版状态后再部署配套组件，停服前另行确认 |
| 只准备了程序，还没有迁移记录 | 继续迁移现有 Tailscale → 检查并继续 | 核对原版及已签名的原配程序，复用已准备的组件，不重复部署 |
| 发现迁移记录 | 继续或恢复已有迁移 → 查看迁移 | 校验原记录，继续核对或恢复，保留原截止时间 |

选择「查看条件」可查看该方式受限的原因，只有标明「可用」的方式能继续。选择其他方式会清除之前的操作选择。
不要删除原状态或备份来启用全新安装。选择页至确认页之间如果本机条件改变，
向导会停止，重新检查后再选择。只读预览的最后一步是「结束预览」，不会运行安装或恢复程序。

### 上次检查失败或连接中断

1. 在发生问题的电脑上打开同一安装程序，直接点欢迎页的「诊断日志」进入[只读诊断窗口](#只读诊断窗口)。
   已签发的 21d 使用「检查详情」，只显示简要结果。检查不会切换 VPN。
   向导核对程序、服务和记录，列出停服前后备份及交接文件数量。文件数量不能代替备份内容校验。
   发现迁移记录时只从验签通过的原配恢复程序查询阶段，不会开始新试用。
2. 只有原版符合迁移初步条件且没有事务时，才查询原版的无人值守设置和状态外层。
   如果提示未启用，请先考虑退出 Windows 后仍保持设备连接的影响。接受时才按
   [Tailscale 官方说明](https://tailscale.com/docs/how-to/run-unattended?tab=tailscale+ui)
   在原版设置中勾选 Run unattended。选择「重新检查」，再查看结果。
   不希望保持在线时请继续使用原版。向导不会修改这个设置。
3. 若只有准备组件，签名和版本匹配后才可继续。若已有记录，按原配恢复程序的结果操作。
   仅凭托盘在线、原版服务运行或重新连接成功，不能判断迁移是否完成或回退是否成功。
   有备份或交接文件却没有记录、目录不可读或签名不符时，保留现场并在独立控制台核对。
   请勿重复切换、删除文件、修改权限、关闭 TPM 或强制覆盖原有状态。

本节适用于 [Windows Full 1.106.6 开发版](../../test/phase3c/SETUP-2026-12-21.md)。
上述 Server 2025 现场记录的候选版本为 1.106.4。禁止手工覆盖原版 EXE，也不要用新版接管旧试用记录。
在已经使用 Observer 的环境，先更新接收端并验证旧上报，再切换客户端。同一个 Windows Full 采集器
升级后可向原目标按序补发旧队列。保留 Tailscale 节点身份不等于完成 Observer 注册。首次切换至 Full
须独立注册采集器，不要移用 Lite、其他目标或设备的凭据和队列。接收端若不认识新的上游提交，会拒收
新数据。不要改写版本或删除队列。

### 只读诊断窗口

依据 [ADR-0053](../../docs/adr/0053-windows-setup-diagnostics.md)，欢迎页、选择页和确认页均可点「诊断日志」。
预检或执行失败时，向导也会在核实安装包身份后打开日志。无须另外下载程序或再次尝试切换。
单文件版使用管理员权限检查固定位置的服务和恢复记录。旧版安装程序不会自行更新。

窗口顶部汇总需关注的项目。点「复制全部」即可在本地粘贴文本，若复制受限可选中需要的行按 Ctrl+C。
核对开头含「诊断日志」再分享，勿附加原始配置、截图、终端输出、身份文件或备份。
「重新检查」只更新读数。「返回向导」会重新检查环境，需要重新选择安装方式，不会自动执行上次操作。
当前窗口区分本次向导的失败阶段和重查结果。重新启动程序后只能检查当前状态与现有记录，不能判断过去掉线的原因。

| 先看哪项 | 含义与下一步 |
|---|---|
| `SYS`、`PLAN`、`SVC`、`BOOT` | 核对权限、原版与 Full 服务、启动类型、可用安装方式。权限或路径异常时保留原有文件 |
| `VER01`、`VER02`、`VER03` | 分别核对文件版本、运行版本、已知发行样本。文件显示 1.106.6 时，服务可能报告 1.106.6-1。仅支持通过签名、文件摘要和完整运行标识核对的特定 x64 发行包。版本问题无需重登 |
| `API`、`VPN`、`ID` | 核对服务接口、连接、登录、无人值守、密钥有效期及两次本机身份读数 |
| `NET`、`POL`、`ROLE` | 分别检查已分配的 IPv4 和 IPv6 与网卡是否吻合、策略是否变化、是否启用了当前迁移程序不支持的角色 |
| `FILE`、`KIT` | 检查原版签名、状态保护与组件配套关系，禁止混用恢复程序、修改权限或强行覆盖 |
| `KIT04` | 可单独更新空闲恢复组件。退出诊断，选「继续迁移现有 Tailscale」和「检查并继续」，核对更新提示 |
| `KIT05` 至 `KIT08` | 分别表示现场忙或发生变化、服务未核实、已复核旧守护运行、最终状态未核实。保留所有文件，在本机重新检查。未查明前不要切换 |
| `REC`、`GUARD` | 查看记录、备份与恢复服务。若处于试用期，原截止时间继续生效，关闭诊断窗口不会确认或回退 |
| `MSI` | 全新安装时核对 [Windows Installer 结果](https://learn.microsoft.com/en-us/windows/win32/msi/error-codes)。例如 1618 表示另一项安装正在进行，1625 表示系统策略阻止安装 |

日志不会自动写盘或上传。仅在原版符合初步条件时才查询其本机接口和状态外层。仅有准备组件时不调用恢复命令。
发现已有迁移记录时，仅通过已验签且配套的恢复程序查询阶段。没有执行的检查不能视为通过。
有关构建和复验，见[测试说明](../../docs/TESTING.md#复核-windows-诊断窗口)。

### 已准备组件需要更新

根据 [ADR-0054](../../docs/adr/0054-windows-stock-revision.md)，原版正在运行、没有迁移记录、备份或交接文件时，
新版安装入口可识别两批已签名的旧组件。先关闭其他迁移向导，在同一个安装包里查看诊断。
看到 VER02 通过、VER03 样本一致和 KIT04 提示后，返回向导并选择迁移。无需卸载、重装原版或重新登录。

1. 「检查并继续」会重新检查原版、状态保护和旧组件完整性。若需要更新，单独显示「更新恢复组件后继续检查吗」。
   选「否」不执行更新。仅更新这一步不会停止 Tailscale，不会开启 15 分钟试用。
2. 确认后，在固定程序目录的 `Tailnet Observer Recovery v2` 单独放置新版，核对新旧签名。
   已有的空闲 `TailnetObserverRecovery` 沿用同一服务名，仅切换其启动程序并重启。旧目录、Full 和原版保留。
   首次尚未建立恢复服务时，由新版迁移向导在后续检查时创建。
3. 若中途退出，重开同一安装包进行检查。不要删除新旧目录或自行改服务。只有正式迁移的「现在切换吗」才会请求中断原版。
   确认前应已做好快照、独立控制台、维护窗口和双向连通性基线。远程桌面可能断开。
4. 如果已经有迁移记录，安装入口继续使用该事务原有的已验签恢复程序。不能用更新来重置试用时间或覆盖现场。
   若 `REC03` 显示「已确认保留 Full」，打开「查看迁移」会询问是否恢复原版。仅复查时请直接关闭诊断和向导。
   已确认的 Full 如需升级 VPN 核心，请使用[已确认的 Full 更新](#已确认的-full-更新)入口。不要手工替换采集器、守护程序或其签名清单。

### 先做只读检查

以下独立预览仅用于开发与验收。客户可直接使用同一个安装包内的「诊断日志」。

可直接双击 `Observer-Preview-x64.exe`。它没有安装载荷，使用当前权限，仅核对平台、服务布局、
运行程序、版本、缓存签名、固定文件名和属性。命令行使用 `.\Observer-Preview-x64.exe --check` 得到 JSON。
返回码 0 表示已输出报告，是否满足初步条件看 `action`。`process_access`、`state_access` 分别表示
缺少核对进程或状态文件属性的权限。可用管理员权限重跑同一检查，禁止为此修改原版访问权限。

| 结果 | 对应操作 |
|---|---|
| `clean` | 未发现原版服务、程序或状态。只有包含已签名 MSI 的安装入口能继续，Windows Installer 还会自行检查条件 |
| `preserve` | 原版的基本条件符合。安装入口只准备同机保留身份试用，尚未验证实际状态格式、无人值守等条件 |
| `preserve` 且 `prepared=true` | 已有准备组件，未见迁移记录，正式操作仍须核验原配组件 |
| `resume` | 发现迁移记录。须核对原配套签名和事务，不能据此推断 Full 正在运行 |
| `blocked` | 暂停并根据 `reasons` 处理。不得自动重登、降级、卸载或覆盖已有文件 |

### 安装向导没有打开

按 [ADR-0060](../../docs/adr/0060-windows-setup-launch.md)，新版启动窗口会给出固定检查码。看到以下提示时不需要卸载原版、重新登录或删除恢复记录。

| 提示 | 处理方式 |
| --- | --- |
| PKG01 | 核实发行来源。下载到新的本机文件夹，保留原名 `Observer-Setup-x64.exe`，避免下载工具自动添加编号。 |
| PKG02 | 确认文件已完整保存到本机固定磁盘的普通文件夹，复制已经结束，文件可读且未被写入。 |
| PKG03 | 安装器未读到完整的内置发行清单。请重新取得发布方封装好的单文件成品。构建目录和签发归档中的同名 EXE 不能直接安装。改名、提权或复制旁边的文件都无法补齐它。 |
| PKG04 | 签名或内容未通过验证。停止使用该副本，核对可信来源和完整安装包的 SHA-256。 |
| START01、START02 | 直接双击成品，按 Windows 提示授权。如系统策略限制提权，请联系管理员。无需附加命令行参数。 |
| START03、START04 | 窗口或进程结果无法确认。保留当前现场，在交互式桌面打开可信成品查看诊断日志，先核对服务和恢复状态。 |

旧版只显示通用错误，不能据此判定是否已切换服务。单文件验签在进入安装向导前完成。如果已经操作过向导，请先查看[只读诊断窗口](#只读诊断窗口)。

### 使用私有安装包

1. 单文件版只需从可信渠道取得 `Observer-Setup-x64.exe`，保留文件名，保存到本机固定磁盘。
   核对发行方提供的完整文件摘要，摘要只用于比对文件。应用内自检不能证明下载来源。
   Windows 可能显示未知发布者。来源不明或系统阻止时请停止，保留安全防护。
   旧目录版仍需保留全部七个文件，不能从旧目录直接取出一个 EXE 当作新版。
2. 在独立控制台用日常登录的 Windows 账号双击 `Observer-Setup-x64.exe`，核实来源并按系统提示提权。
   已经在用 Full 的设备可直接按[配置监控](#配置监控)操作。安装器不接受自动批准参数。
   干净主机选择「全新安装」后调用已验签的 MSI，禁用自动重启。若 Windows Installer 报告需要重启，
   请在维护窗口处理。启动并核实 Full 后可配置监控。以下步骤仅用于已有原版或需要处理恢复记录的设备。
3. 已有原版时，先确认可以检查原版并准备迁移。首次部署只创建新的固定目录，已准备的程序须通过配套签名检查。
   必要时按[空闲组件更新说明](#已准备组件需要更新)操作。再次确认恢复条件后，向导会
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

### 已确认的 Full 更新

若目标是查看被动丢包估算、延迟和抖动，先升级接收端并核对历史。核心和采集器也需要支持该能力。
用原账号打开已验签的完整安装包，按需授予本机管理员权限。向导会识别当前安装方式，直接显示维护入口。
同样显示 `1.106.6` 的包可能包含不同程序，是否可升级以登记、签名和完整清单为准。

| 向导显示的来源 | 检查内容 | 更新与恢复 |
|---|---|---|
| 保留原版的迁移安装 | 迁移已确认，仍有原版、两份备份、签名配对和交接记录 | 按 [ADR-0076](../../docs/adr/0076-windows-full-core-refresh.md) 准备本次发行指定的恢复程序，核实恢复服务切换和心跳 |
| 独立安装 · 已从原版迁移 | 已完成独立接管，机器级登记、旧 Full、原恢复服务、交接记录和备份一致 | 使用已签的保留身份程序，停服核实后重新绑定核心摘要。无需找回或重装原版 |
| 全新安装 · 独立运行 | 有对应的机器级 MSI 登记，整套 15 个文件匹配该版向导支持的旧清单之一 | 从同包已签 MSI 只读提取新版程序，重新校验清单与驱动。无需旧迁移记录 |

后两条路径由含独立维护组件的安装包提供，见 [ADR-0077](../../docs/adr/0077-windows-managed-refresh.md)。
保留原有产品登记、服务配置和当前状态。更新不执行卸载或 MSI 修复。无法识别来源、混装、
登记与文件不符时暂停。未完成的原版迁移或接管要先按原流程处理。不要手动删除原版、恢复目录或备份。

1. **检查更新**。原节点须在线，网络服务自动启动，启用无人值守。点「准备更新」检查身份、权限、签名及恢复材料。
   等待核对完成，VPN 继续工作。若显示「Windows Full 已在运行」，可以直接维护桌面，跳过核心切换。
2. **切换核心**。先保存工作、完成文件传输，备好快照和不依赖这条 VPN 的本机或云控制台。
   确认可短暂断网后再点「开始更新」。安装器会请求本会话的旧客户端正常退出。单独启动的采集器须先正常停用。
   远程桌面可能中断。若未准备好，在此页取消即可，日后重新打开安装包。
3. **验证连接**。按右上角倒计时，在 15 分钟内用原地址验证远程登录、域名解析和常用业务。
   正常后勾选确认，点「保留新版」。安装器再复查核心并更新桌面。打开客户端，核对采集开关和服务端最新回执。
   有可用样本时，「网络设备」会显示对端的连接质量。缺少样本时保留空值。

验证期间选择「回退旧版」、关闭确认窗口、未确认超时或未确认重启，都会触发旧 Full 恢复。界面倒计时预留了
切换用时，手动调整时钟不能延长确认期限。窗口意外消失时先从独立控制台核实结果。若看到「有一次更新尚未确认」，
请回到原窗口验证。需要撤销时可在新窗口明确确认恢复。旧的迁移确认不能提交本次更新。
若核心已保留而桌面更新失败，重开同一安装包重试桌面维护。请保留所有回退目录、原恢复程序和受保护记录。

#### 已经升级过一次的设备

25c 可以从已确认的 23f 核心继续更新，桌面版本可能比核心新。此前完成过更新的设备会保留
`.prior-quality` 和旧版事务记录。新程序单独使用 `.incoming-path`、`.prior-path`，
保留原版的设备使用 `Tailnet Observer Recovery v4`，其余两类使用 `Tailnet Observer Maintenance 25c`。
签名、旧备份和上一次确认记录必须相互匹配。若上一轮仍有未确认的更新，请用对应版本的向导完成或回退，
不要删除旧文件来解除阻止。当前试用回退时恢复本轮更新前的 Full。
详见 [ADR-0090](../../docs/adr/0090-windows-full-successive-updates.md)。

本次更新不会自动为现有业务指定中继。只在两端都更新并明确允许后，为所选对端启用手动或自动选路。
详见 [ADR-0089](../../docs/adr/0089-full-private-path.md)。

#### 连续两次更新后的开发验证

[ADR-0107](../../docs/adr/0107-windows-release-history.md) 说明 25d 候选如何保留和核对前两次更新。
25d 尚未签发。不要把本地编译目录当作安装包。已安装 25c 的设备应保留现有备份与恢复服务。
计划首次安装或升级的设备应先核对[构建基线](../../docs/adr/0106-security-builder-pins.md)和签发记录。

向导根据已核验的核心识别安装来源。即使桌面、核心或 MSI 显示相同的产品版本，也要逐一核对来源和清单。
先从当前版本往前验证 `.prior-path`，再核对 `.prior-quality`。直接安装或跨版本升级只验证实际存在的链路。
每一步都要能由文件和受保护的确认记录共同证明。已有待处理事务、归档或确认记录缺失、前后身份不一致时，先保留现场。
不要为继续升级而手动改名、重建或删除这些记录。

本次候选另用 `.incoming-25d` 和 `.prior-25d`。保留原版时使用 `Tailnet Observer Recovery v5`。
全新安装和已经转为独立安装的设备使用 `Tailnet Observer Maintenance 25d`。
本轮回退使用切换前验证过的直接前一版，不依赖更早的归档。恢复操作仍受原有确认时限约束。

#### 查看原地更新诊断

点「诊断日志」查看当前检查及本次操作，再按提示「重新检查」。不要发送状态文件、密钥、账号或登录链接。

| 编号 | 处理方式 |
|---|---|
| UPD01、UPD02 | 核对安装登记、文件、版本和签名，使用完整安装包。禁止从另一台机器复制文件拼装 |
| UPD03、UPD04、UPD05 | 检查自动启动、原节点连接、密钥有效期与无人值守。网络稳定后再检查 |
| UPD06、UPD07、UPD08、UPD09 | 在独立控制台核对恢复服务、备份、磁盘空间、状态和管理员权限。不要放宽访问权限 |
| UPD10、UPD14 | 返回原操作窗口，等待另一项更新或恢复结束，再重新检查 |
| UPD11、UPD12、UPD15 | 暂停重试，在独立控制台核实服务、回退结果及恢复记录，不手动替换文件或重新登录 |
| UPD13 | 完成传输，检查其他用户会话、独立采集器、桌面文件和备份目录。请勿强制结束进程 |

#### 管理员检查和恢复

已提升权限的管理员可对同一个已验签的安装入口使用 `--check-full-update` 做只读检查，
使用 `--stage-full-update --recovery-console` 准备并核实文件。二者成功退出码均为 0，
不自动提权、接收外部路径或切换 VPN。保留原版的路径在准备时可能重启 `TailnetObserverRecovery`。
后两种安装在切换前启动临时的 `TailnetObserverMaintenance` 并核验心跳，提交或回退后自动撤销。
完成检查不代表已更新，客户使用同一个安装向导继续操作。

仅保留原版路径可在独立控制台使用当前试用对应的已验签恢复目录（25c 为 `Tailnet Observer Recovery v4`）下的
`observer-migrate.exe windows` 依次执行 `update-check`、`update-start --recovery-console`，
业务核实后执行 `update-confirm --business-verified`，放弃使用 `update-rollback --recovery-console`。
另两条路径的独立委托只接受本次更新标识。遇到未完成更新，优先使用同包的「恢复旧版」入口。

### 转为独立安装

开发验证范围见 [ADR-0065](../../docs/adr/0065-windows-independent-install.md)。**不要在 Windows 设置里手动卸载原版。**
系统里仍有名为 `Tailscale` 的服务是正常现象。是否独立应看向导核对后的安装方式。

1. **全新安装**已经由 Observer 的安装包管理网络服务和驱动文件，不需要安装或移除官方客户端。
2. **已迁移**的设备先完成原有的身份、业务及回退核对。重新打开完整安装向导，选择「转为独立安装」。
   此时只检查条件。退出、查看诊断、更新桌面、配置监控、修改托盘启动项均不会请求卸载。
3. 当前只支持直接安装且未修改的官方 `1.106.6` x64 机器级 MSI，以及由同机保留身份流程确认的 Full。
   向导会核对安装登记、四个原组件、签名、服务自动启动、无人值守、当前节点、网络策略、两份受保护备份和交接记录。
   不识别的安装来源、捆绑包、策略管理、其他用户会话、登录身份变化或恢复材料异常时保留现状。
4. 只在有可恢复快照、独立控制台和维护窗口时使用转换确认页。保存工作，预留 VPN 和远程桌面断开时间。
   勾选确认框并点击「确认转换」才开始。向导使用 Windows Installer 多包事务，先移除官方 MSI，再由内嵌维护包登记
   已验签的 Full 文件和服务。保留同机身份文件、原备份和受保护的迁移记录。无需复制状态或重新登录。
5. 提交前重新检查服务、身份、地址和网络设置。失败会请求事务回滚并复核，第三方驱动清理可能需要快照恢复。
   遇到结果不明、系统要求重启或核验失败，请在独立控制台核对服务和系统安装事件，勿反复执行。
   成功后仍要复核真实远程访问、DNS、业务和重启后的连接。旧迁移向导不再提供原版恢复。

| 检查码 | 对应条件 |
| --- | --- |
| `OWN01` | 未完成的转换或目录权限异常。请核对上一次结果，勿手工清理 |
| `OWN02`、`OWN03` | 安装来源、版本、签名、补丁或策略无法核实 |
| `OWN04` | 迁移确认、恢复服务、备份或当前身份文件与交接记录不匹配 |
| `OWN05` | 本机 Full 身份、地址、自动启动、无人值守或网络策略未通过检查 |
| `OWN06` | 其他会话或无法核实的客户端正在使用官方程序 |
| `OWN07` | 无法确认安装事务最终状态，请从独立控制台检查 |

转换后的服务和原 Full 目录由 Observer MSI 登记。系统卸载会检查服务路径，移除对应服务和登记的文件。
单独更新的桌面目录、归档、恢复工具、系统身份和用户配置不在该 MSI 的删除范围内。不要直接删除身份文件或迁移备份。
真实转换、重启、系统卸载、驱动恢复仍需在一次性系统完成验收。

### 配置监控

按 [ADR-0055](../../docs/adr/0055-windows-full-enrollment.md)，监控接入与迁移确认彼此独立。
向导会核实运行中的 Full 实例、驱动和安装来源。迁移过的设备还需核实原签名程序和已确认的迁移记录。
尚在试用或恢复中时，先处理原事务，填写服务器地址不能代替迁移确认。

- **已安装 Full**。在「Windows Full 已在运行」选择「配置监控」。只补齐签发包内的桌面程序及其采集组件，
  不切换 VPN、更新恢复服务或重做迁移。默认按钮是「跳过」。需要处理原迁移时才选择「迁移与恢复」。
- **刚完成安装或已确认保留 Full**。向导核实结果后部署桌面组件，可选择立即配置或留到以后。
  即使监控未完成，也要按实际服务与迁移记录判断 VPN 状态。不要因采集未获批准而再做一次迁移。
- **下次修改**。以普通用户打开开始菜单的「Tailnet Observer Desktop」。旧 MSI 的桌面入口仍保留。
  如果一开始直接以管理员身份运行安装包，请在完成后从开始菜单进入。填写接收端的私网根地址，
  选择「申请并启动采集」。在私网面板独立批准，等待桌面显示首批回执。详见[桌面接入步骤](../../desktop/README.md#在向导或客户端配置监控)。

配置只写入当前用户的独立目录。安装诊断中的 MON01、MON02 说明是否具备配置条件和桌面组件状态，
无法证明用户已注册、已获批或正在上报。已有桌面组件若完全匹配则直接复用。如开发版的 MON02 识别出完整的 21h、22b、22d、22e、23a、23b、23c、23d、23e、23f R2/R3、24a、24b、24c 或 24d，
选择「更新并打开」即可。向导先核验新版，再请求当前用户、当前会话中与固定路径及签名清单匹配的旧桌面正常退出，确认文件可独占打开后才归档并切换。
遇到正在交互的弹窗、其他用户会话、超时、混合版本或同名归档时停止更新。不会强制结束进程。
请在更新前完成传输。23b 和更早的桌面需在「监控采集」手动启动采集。新开发版可以为已获批的桌面配置选择随客户端启动，详见[启动和停止采集](../../desktop/README.md#从桌面启动和停止采集)。文件共享按需重新启动。

新版「对端连接」、ICMP 预览、文件收发与共享、同一 Windows 用户内的账号切换见[桌面说明](../../desktop/README.md#连接测量和个人工具)及 [ADR-0061](../../docs/adr/0061-windows-connections-and-sharing.md)。这些功能随配套桌面一起更新。已确认运行 Full 的设备无需重复迁移，不要手工复制程序或改动 VPN 服务。已有命令行采集进程不会被桌面接管。

### 桌面更新暂停时

点「诊断日志」查看本次操作停在哪一步。返回后点「重试更新」会从头核实正在运行的 Full、桌面文件及当前用户。查看日志、关闭向导或点「稍后再试」均不会自动重试，也不会触发迁移。仅更新桌面时，系统 VPN 继续运行。

| 诊断项 | 处理建议 |
|---|---|
| MON03–MON05、MON13 | 主窗口尚未就绪、正在交互、无法核对或暂时没有响应。等客户端恢复，完成当前对话框或传输。 |
| MON06–MON08 | 托盘、主窗口和进程分别等待退出。托盘消失后进程可能还在。若旧窗口仍可操作，请先完成未处理的操作。 |
| MON09、MON10 | 桌面程序或采集器文件暂时无法独占打开。等待文件释放。若另有命令行采集任务，请让启动者确认，不要按进程名称批量结束任务。 |
| MON11、MON12 | 无法确认当前用户或组件仍忙。检查是否存在其他登录会话和重复启动的程序。 |
| MON14 | 只读查询此时的桌面进程、主窗口和托盘窗口。检测到托盘窗口不保证通知区域的图标可见。采集状态以本机及接收端的实际数据为准。 |
| MON15 | 同一目录的多个桌面进程均通过用户和会话检查。不要继续打开客户端。等副本退出后可重试。一直无法退出时按下文注销 Windows。 |
| MON16、MON17 | 无法完整读取进程列表或核实进程路径。等待程序启动或退出完成，保留文件权限和系统防护。 |
| MON18、MON19 | 无法读取会话或客户端在另一个会话中。请在原会话正常退出客户端。断开远程桌面不会注销该会话。 |
| MON20–MON22 | 账号或权限无法确认、用户不同，或旧客户端以提升权限运行。请由原用户在旧客户端内正常退出。 |
| MON23 | 检查期间进程发生变化。等启动或退出完成后重试。 |
| MON24、MON25 | 无法再次核实旧桌面文件、安装目录或 Full 服务。保留原有程序和备份，核对 MON02、FULL 和 PLAN。 |

MON15–MON25 见开发版的 [ADR-0079](../../docs/adr/0079-windows-desktop-wakeup.md)。24c 遇到多个同目录进程时会显示 MON11。开发版遇到已核实的重复进程时，在原有退出时限内最多等 2 秒。若只剩一个原进程，仍需重新核验身份和窗口。若仍有多个进程、进程被替换或归属不明，向导暂停更新，不会凭线程数或采集器归属挑选进程。日志中的进程数量只反映查询时刻。

24b 及更早的安装器可能只会显示一条通用退出提示。请先核实没有未完成的传输或确认框。托盘仍在时可从菜单选择「退出桌面程序（停止采集和共享）」。旧版托盘消失后，即使进程仍在，开始菜单也可能无法唤回主窗口。此时可以直接重新打开完整安装器，选择一次「更新并打开」。只要原窗口仍能响应，向导就能再次请求正常退出。

如果窗口一直不响应，不要反复重试或批量结束进程。完成文件传输并保存工作，等可以中断当前 Windows 会话时再注销 Windows。注销会关闭该会话的应用并断开远程桌面。重新登录后直接打开完整安装包，选择「更新并打开」，无需先打开旧客户端。无需退出 Tailscale 账号、停止系统 VPN 服务或删除文件。更新后请核对桌面采集是否恢复。

### 构建和核对安装入口

使用 Go 1.27.5、原生 Windows x64 与 `windres.exe`。从仓库根目录执行，输出位于 `build` 下的新目录。

```powershell
go run -mod=readonly ./scripts/build-windows-setup -preview -out preview01
if ($LASTEXITCODE) { throw 'Preview build failed.' }
```

在完成[同机候选](#同机保留原节点身份)和[干净安装 MSI](../../desktop/README.md)的独立签名及内容核验后，
使用各自信任的 Ed25519 公钥 PEM。以下参数均为公开材料。可以成对省略 `-msi` 与 `-msi-pub`，
或成对省略 `-migration` 与 `-migration-pub`，至少包含一种安装方式。入口、同机迁移和 MSI 使用不同发布身份。

同时识别两批已部署组件时，追加 `-previous-migration` 和 `-stable-migration`，分别指定首批及后续 14 版本配套目录的绝对路径。
构建和复验必须使用相同输入。核对各批 Full 的 VPN 核心摘要完全相同、每套程序的独立签名、版本标记及允许的成对清单。
只额外嵌入旧清单及签名，不能用它们部署旧程序。旧恢复程序保留自己的限制。
本批恢复程序的签名记录同时固定已验证的具体服务修订和两组旧清单摘要。新部署必须使用新恢复程序。

```powershell
go run -mod=readonly ./scripts/build-windows-setup -out setup01 -setup-pub SETUP_PUBLIC_PEM -migration SIGNED_PAIR -migration-pub PRESERVE_PUBLIC_PEM -msi SIGNED_MSI_DIR -msi-pub MSI_PUBLIC_PEM
if ($LASTEXITCODE) { throw 'Installer assembly failed.' }
```

`SIGNED_PAIR` 含签名后的 `Full`、`Recovery` 目录。`SIGNED_MSI_DIR` 是含 MSI、组件清单、构建记录和签名元数据的目录。

若要支持[已接管和全新安装的原地更新](../../docs/adr/0077-windows-managed-refresh.md)，先对已核实的
Full 构建单独的维护程序，使用另一空目录重复构建并比较内容。

```powershell
go run -mod=readonly ./scripts/build-windows-full -out maintenance01 -maintenance-for SIGNED_PAIR\Full -migration-pub PRESERVE_PUBLIC_PEM
if ($LASTEXITCODE) { throw 'Maintenance build failed.' }
```

按保留身份的成对签发流程复核和签发目标 Full 与维护程序清单。维护程序以 Recovery 角色签名，
有独立的 `Managed Full update v1` 标记和受限命令。将其验签后的整套目录作为附加参数
`-maintenance SIGNED_MAINTENANCE_DIR` 传给上述安装入口构建命令。保留已签的常驻 Recovery 和首次安装 MSI，
混入错误的 Full、恢复程序或首次安装清单时应拒绝打包。两次构建逐项一致、所有内嵌文件复核后再签发安装入口。
只向客户交付最终封装且验签通过的单文件 EXE。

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
使用独立渠道取得的公钥分别验证各目录，核对建包记录和目标。缺少签名时只做只读预检与隔离测试。

最后由发布方执行以下步骤。输入为完整的七文件签名目录 `SIGNED_SETUP_DIR` 和独立取得的安装入口公钥。
公开指纹为公钥 DER 的 SHA-256，校验参数 `SETUP_PUBLIC_HEX` 为公钥原始 32 字节的十六进制。
交付前核对[单文件复测](../../docs/TESTING.md#复核-windows-诊断窗口)，保留独立签名清单、摘要、来源、许可与可重建记录。

```powershell
go run -mod=readonly ./cmd/observer-verify -public-key SETUP_PUBLIC_HEX -version v0.0.0-dev.setup -arch amd64 SIGNED_SETUP_DIR
if ($LASTEXITCODE) { throw 'Signed directory verification failed.' }
go run -mod=readonly ./scripts/build-windows-setup -pack-signed SIGNED_SETUP_DIR -setup-pub SETUP_PUBLIC_PEM -out customer01
if ($LASTEXITCODE) { throw 'Single-file packaging failed.' }
go run -mod=readonly ./cmd/observer-verify -setup-file -public-key SETUP_PUBLIC_HEX -version v0.0.0-dev.setup -arch amd64 build/customer01/Observer-Setup-x64.exe
if ($LASTEXITCODE) { throw 'Single-file verification failed.' }
Get-FileHash -LiteralPath build/customer01/Observer-Setup-x64.exe -Algorithm SHA256
```

客户只需 `build/customer01` 中的一个 EXE。发布方保留的七文件目录不作为客户运行目录。
新入口把构建记录、许可、摘要、清单和签名内置为固定格式的只读附件，校验时不向磁盘提取。
清单签署的是规范内容，最终 EXE 的完整文件摘要另行提供。公开核验公钥仍须通过可信渠道取得。

## Windows Server 可执行的检查

根据 [ADR-0046](../../docs/adr/0046-windows-server-full.md)，Windows Server 2022（20348）及
2025（26100）原生 x64 桌面体验版的独立服务器和成员服务器可以执行平台检查和迁移预检。
Server Core、域控制器、其他版本及无法确认的系统不能进入迁移。受支持的平台仍须分别核验驱动、
权限、恢复服务和正式签名。隔离测试只使用模拟服务，保留原版 Tailscale 与远程桌面。

1. 构建机使用 Windows x64、PowerShell 7.3 或更高版本、Go 1.26.12 和根模块依赖。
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
用 Go 1.27.5 在 Windows x64 执行，示例只生成不可切换的无签名开发文件。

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
| 原版 | 标准 `Tailscale` 服务，独立 LocalSystem 进程，手动或普通自动启动。重登模式仅允许不高于本平台基线的稳定版本，同机保留身份限下列已验证版本。需要可核验的缓存签名、版本、标准文件位置、运行实例与内核地址 |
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
原版必须已经登录、采用标准布局且已启用无人值守。Full 固定为 1.106.6。
新恢复程序按[逐版状态测试](../../docs/TESTING.md#同机保留身份的隔离验证)接受以下 14 个原版。

| 分支 | 纳入同机试用的原版 |
|---|---|
| 1.104 | 1.104.0、1.104.1、1.104.2、1.104.4、1.104.5、1.104.6、1.104.7 |
| 1.106 | 1.106.0、1.106.1、1.106.2、1.106.3、1.106.4、1.106.5、1.106.6 |

首批配套恢复程序仅接受 1.104.7、1.106.4 或 1.106.6。21d 配套恢复程序已支持表中 14 个基础版本。
这两批旧程序均不接受运行版本 `1.106.6-1`。21f 的新恢复程序仅接受[已核对的官方修订](#已准备组件需要更新)，
不按相邻版本或相同后缀推断兼容性，无需降级。
隔离验证不表示完成所有系统和硬件上的安装、TPM 和真实回退验收。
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
  取得尚未签发的完整组件对后，运行 `./scripts/test-windows-migration-record.ps1 -UnsignedPair ./build/same01` 检查两种模式的记录。检查器独立核对每个程序的名称、入口、编译器、平台、架构和构建标签，并在内存中测试拒绝混合记录。它不执行包内程序，也不代替发行签名核验。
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
