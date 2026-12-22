# Mihomo / FlClash 嵌入采集器

依据 [PRD](../PRD.md) D04、D06、D07、T23–T26、T31–T45、T54、T66、T73、T78、T81、
AT08–AT10、AT24、AT30、AT33、AT35、G02、G03 和 [ADR-0023](adr/0023-embedded-private-writer.md)。

开发版支持私网直配、一次性引导、按需探测及受保护的备用投递。没有修改 Flutter UI。
[本轮隔离验证](../test/phase3b/EMBEDDED-2026-12-16.md)区分回环测试、补丁重放、移动交叉编译与真机证据。
[本地记录](../test/phase3b/LOCAL-2026-12-15.md)与[隔离入站测试](../test/phase3b/INBOUND-2026-12-15.md)
列出前期实测范围。显式关闭后冷重建的首拨仍有超时。完整配置重载的边界见
[ADR-0035](adr/0035-inbound-profile-handoff.md)。[配置重载实测](../test/phase3b/PROFILE-2026-12-16.md)
分列 Linux 容器、Windows 上的 FlClash 核心和单独冷重建的结果。
[Android 前一轮构建](../test/phase3b/ANDROID-2026-12-15.md)已核验当时的 AAR 和 ARM64 开发 APK，
当时的包不含后续重载、引导、探测和备用上报改动。
[已 root 手机补测](../test/phase3b/ANDROID-2026-12-15.md#手机实测)核实安装、启动和强停重开。
[新版开发包](../test/phase3b/ANDROID-2026-12-16.md)已包含重载、引导、探测和采样时钟修复。
[三节点复核](../test/phase3b/DELIVERY-2026-12-16.md)单列普通 USB 上的测试核心与隔离接收端结果。
[方案 A 真机复测](../test/phase3b/ANDROID-FOREGROUND-2026-12-16.md#第九次入网尝试)已验证专用测试包的注册、补传、去重、撤销和两端注销。

按 [ADR-0042](adr/0042-android-device-eligibility.md)，G03 可继续使用这台已 root 的 Android 10 ARM64 手机。
原版与增强版均以普通应用权限运行，分别记录安装方式和运行身份。
[常规核心开发 APK](../test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md)已在原有订阅入口完成
四次配置读取。更换和移除第二条入站规则后，对端核对了实际端口和节点身份。
模拟控制服务下拒绝上报。旧版在官方 Tailnet 上首次收到 503 后未补传。
[修复后的常规开发包](../test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md#0009-常规-apk-方案-a-实网复测)
经同签名更新保留原订阅和节点身份，方案 A 独立令牌直配实测通过。写入前及提交后各注入一次
503，5 次上传提交 3 批，历史连续。撤销后 401，34 秒无新增写入请求。
首次登录使用辅助包。方案 C、目标切换和真实断网恢复另测。

## 在开发机复现

使用 Go 1.27.4、Git、宿主平台的 Go 竞态工具链，在根目录执行以下命令。

```sh
go run -mod=readonly ./scripts/build-embedded
go run -mod=readonly ./scripts/build-embedded -flclash
go test -race -count=1 -run '^TestEmbedded' ./internal/ingest ./internal/server ./integrations/embedded
```

先校验两个上游模块，在临时副本重放[两条独立补丁链](UPSTREAM.md)。检查 MetaCubeX 核心与
Mihomo 适配器，再执行 Android ARM64 的 `with_gvisor` 和 `with_gvisor,no_tailscale`
纯 Go 适配包构建。后者核实关闭 Tailscale 时仍可构建。要保留源码可另用
`go run -mod=readonly ./scripts/build-embedded -stage-dir embedded-review`。此选项只准备
新目录，不执行测试，不覆盖已有目录。不得拿临时模块中的相对路径当成发布路径。
另用 `-out embedded-check` 可在通过测试后生成 Windows x64、Linux amd64 与 arm64 三个完整的
Mihomo 开发程序。每个程序写入后读回 PE 或 ELF、Go 主模块、工具链、目标架构、标签和
本地依赖替换，拒绝错误的系统核心、缺失写入器或未补丁的 MetaCubeX 模块。只读检查不启动代理。
两种输出参数不能混用，产物仍须独立核对授权、许可与发布要求。

### 完整配置应用与停止

T32、T38、T44、T73、T81。顶层 `proxies` 中显式声明入站的 Tailscale 出站在解析阶段
校验参数，实际应用配置时才异步启动。只检查配置不会开放新入站。若 FlClash 在解析失败后
主动应用默认空配置，生效的仍是空配置，原来的入站会被撤销。

- 同名、同身份和同网络条件的直接出站可以保留已就绪的节点。未修改规则时，已建立的
  TCP 连接仍能往返。变更规则时撤销整组旧监听、关闭现有转发，再绑定新规则。
- 更新或移除监控时，旧任务先退出。后续采集只读取生效配置提供的目标与凭据。
  没有启用入站的普通出站继续惰性启动。删除出站或关闭执行器会释放入站节点。
- [ADR-0043](adr/0043-ephemeral-outbound-reload.md) 将交接扩展到顶层 `ephemeral: true`
  的直接出站。没有入站时，第一次使用前仍不启动。两次配置使用同一已就绪的临时出站时，
  回收旧配置不会注销它。删除该出站或退出应用仍会触发临时节点关闭。
- 状态目录、身份、出站参数、全局网络条件或信任证书变化时，不保留旧传输。
  自定义拨号链、启用多路复用的包装、未完成启动的实例、单独构造和动态提供者不承诺连续。
  退出进程或显式关闭后再打开也属于冷启动。

### 隔离环境复核入站和重载

对应 T32、T38、T40、T44、T81、AT08、AT09、AT35。使用独立的
[官方测试对端](../test/phase3b/testdata/caller_test.go)提供本地测试控制服务和 DERP/STUN。
另一个进程由 [Mihomo 测试](../test/phase3b/testdata/inbound_test.go)创建原有 Tailscale
出站，只有显式入站配置触发启动。两进程的依赖和状态分开。全部运行数据在容器内存盘中。
此测试不连接现有 Tailnet，不使用外部身份，也不把测试控制服务加入可信上报目标。

在已具备 Go 1.27.4 与 Docker 的 Linux amd64 测试机，从根目录构建。仅使用已准备好的镜像。
测试目录权限为 `0700`。下例假定 Docker 沿用宿主 UID/GID，使用同一账号构建和运行，
让测试进程只读挂载构建目录并独占内存盘 `/lab`。

```sh
go run -mod=readonly ./scripts/build-embedded -inbound-lab -out inbound-lab
docker run --rm --pull=never --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges:true --pids-limit 96 --cpus 1 --memory 384m \
  --user "$(id -u):$(id -g)" \
  --tmpfs "/lab:rw,exec,nosuid,nodev,mode=0700,uid=$(id -u),gid=$(id -g),size=160m" \
  --mount "type=bind,src=$PWD/build/inbound-lab,dst=/tests,readonly" \
  --mount "type=bind,src=$PWD/test/phase3b/inbound.sh,dst=/check.sh,readonly" \
  alpine:3.20 sh -eu -c 'cp /tests/caller.test /tests/inbound.test /tests/meta.test /tests/hook.test /lab/ && chmod 0500 /lab/*.test && sh /check.sh'
```

检查两条 TCP 规则在出站重载前后的四次独立往返、原始载荷、按规则收发的字节、
监听及连接释放情况。出站身份必须保持，控制服务只应出现测试对端和该出站两个节点。
第一轮省略监控配置，第二轮显式关闭监控。主机网络、真实用户授权和 Android
生命周期仍然需要单独验证。输出只包含[检查脚本](../test/phase3b/inbound.sh)筛选后的结果。

默认的 `sh /check.sh` 先关闭出站再重建，在新出站的两条监听就绪后直接发起第一条 TCP 请求。
每次拨号时限 12 秒，连接建立后 6 秒内逐字节检查回复和 EOF。
第一条拨号到期时，记录失败后才对同一个隔离对端检查网络映射、握手和两个诊断结果。
该次测试仍以失败退出。另开新容器，将最后的脚本调用改为以下各项进行对照。

| 独立调用 | 目的 |
| --- | --- |
| `sh /check.sh profile` | 先拒绝一份后续规则解析失败的候选配置，再正式应用同一出站，检查原节点和两条监听 |
| `sh /check.sh profile-held` | 两个旧连接各占一席。重载后先完成两个新连接的首次往返，再用原连接各收发一次 |
| `sh /check.sh profile-target` | 保持旧回环服务占用原端口，改用新的回环目标。检查旧连接关闭和新服务收发 |
| `sh /check.sh profile-switch` | 依次关闭、开启、禁用、移除无凭据监控，逐次检查两端口，再应用空配置回收 |
| `sh /check.sh profile-repeat` | 首次启动后连续应用 50 次，每次切换监控并核对两个端口、身份、累计计数和旧任务退出 |
| `sh /check.sh stock` | 两端均用相同的官方固定版本，接收方直接监听两个测试端口。每轮在两个完整回复均已读完后才关闭接收方。没有代理或转发规则 |
| `sh /check.sh meta` | 调用方不变，接收方使用固定版本、未补丁的 MetaCubeX 核心直接监听。两端口及回复确认逻辑沿用官方对照 |
| `sh /check.sh hook` | 在上一组 MetaCubeX 核心中应用两份观测补丁，直接监听。使用与 Mihomo 一致的依赖版本，没有代理或回环转发器 |
| `sh /check.sh both` | 在出站重载后也重启测试对端，保留双方各自的临时状态和原节点身份 |
| `sh /check.sh traffic` | 另一种负载。只在重载后对已知的隔离测试节点发 TSMP，要求 18 秒内首次回包，然后逐个检查两条 TCP 连接 |
| `sh /check.sh steady`、`steady-on` | 保持同一出站不重载，交替连接两个端口各 50 次。分别省略监控配置和开启无凭据监控 |
| `sh /check.sh wait-0`、`wait-3`、`wait-5`、`wait-10`、`wait-15`、`wait-30` | 接收端重建后，在调用端确认原身份后按参数静默等待相应秒数。零秒无额外等待。拨号和收发时限与默认用例相同 |
| `sh /check.sh stock-start`、`meta-start`、`hook-start` | 对应三种直接监听。以 `Start` 启动，等到运行中且有身份和对端，分别与其原有的 `Up` 启动流程对照 |
| `sh /check.sh ack`、`grace` | 由调用端经进程管道确认收齐回包和 EOF。前者在回执及连接排空后关闭，后者在第一次关闭之前再等 3 秒 |
| `sh /check.sh held` | 第一轮各验证 4,096 字节往返后保持两个连接，确认每条规则仍各有一个活动连接，关闭出站。分别检查本地端、调用端的 EOF 或重置、旧资源释放和第二轮新请求 |
| `sh /check.sh cycle`、`cycle-used`、`cycle-switch` | 第一次启动后连续重建 50 次，每次检查身份、两个监听和关闭后的资源。最后一次启动才验证业务，`cycle-used` 还在首次启动时验证业务，`cycle-switch` 逐次切换监控开关 |
| `sh /check.sh off-on`、`on-off`、`on-on` | 单端重载时依次对照关到开、开到关、持续开启，逐轮断言监控生命周期和两条转发规则 |
| `sh /check.sh next-port` | 首次拨号失败时保留失败退出，经进程管道通知接收端，先检查另一个端口。两次拨号之间不发主动探测。单独核对两条规则的接受数、字节和资源释放 |
| `sh /check.sh next-reverse` | 第一轮按原顺序完成两条往返，只在重载后换成先连规则 1，失败后再试规则 0。仍按首次拨号判定 |
| `sh /check.sh next-same` | 仅在第一次连接失败后，用新连接依次访问原端口和另一端口。检查两个回包、接受数和释放。两次业务间不加主动探测，保留首次失败 |
| `sh /check.sh timing`、`timing-1`、`timing-3`、`timing-5` | 同一调用端重载后直接拨号，或静默等待 1、3、5 秒。分别对照首次拨号时两端的 TCP 收发与重传计数。拨号仍限时 12 秒，失败后另一端口仅作独立诊断 |
| `sh /check.sh timing-online` | 仅切换临时测试控制服务的 `AllOnline` 选项，观察在线标志对即时首拨的影响。该选项不能证明真实节点在线 |
| `sh /check.sh settle`、`settle-switch`、`settle-long` | 分别重建 50 次、切换监控重建 50 次、重建 200 次。仅末轮检查两个端口的往返。最后一次关闭后不再启动节点，在 1、3、5、8、12、20 秒分别执行 GC 并采样 |
| `sh /check.sh stock-settle`、`meta-settle`、`hook-settle` | 使用三种直接监听核心，按 `Start` 启动并重建 50 次。末轮及关闭后与 `settle` 同样检查 |

所有负载均按同一个[测试计划](../test/phase3b/testdata/workload_test.go)执行。
开启监控的用例只验证激活、关闭与入站的独立性，使用保留的 `.invalid` 名称，不提供令牌，
不会建立额外上报流。循环测试在每次关闭后执行 GC，记录文件描述符、协程及 Go 堆用量。
没有业务请求的中间轮次只计入生命周期。脚本检查每条预期回包、汇总、进程退出状态和通过标记。
各场景的次数、计时、资源与失败明细见[重载实测](../test/phase3b/RELOAD-2026-12-15.md)。

计时组只读固定版本网络栈的三个累计计数器。调用端从首拨前开始每 25 毫秒读取一次，
结束时再读一次，最多记录 32 次变化。接收端从监听就绪前计到收到首次拨号结果。
在双方经进程管道核对前，调用端不发送应用数据或打开下一连接。计数器属于各自的
测试网络栈，无法区分每一段的标志、内容或精确到达时刻。时间字段 `-1` 表示未观察到对应握手。
不抓包、不输出原始日志、不改变上游协议。计时组必须同时提供两侧计数、调用端状态和原有业务断言。

接收端固定模块使用 Go 1.20 循环变量语义。[首批时序记录](../test/phase3b/TIMING-2026-12-15.md#接收端读数校准)
中三个导出项均指向同一计数，不能使用。构建器先生成调用端和常规补丁参考程序，然后仅对
隔离实验接收端使用[计数读取修正](../upstream/metacubex-tailscale/lab/0003-tcp-counter-bindings.patch)。
在构建机上用内存栈依次改变四个字段，验证三个读数分别独立，缺少通过记录即中止构建。
未补丁参考程序另从固定版本新建。运行时若首拨成功，接收端收发都必须大于零。
另一端口收齐回包后两项都必须继续增加，重传累计不能减少。超时首拨即使后续端口成功也保留失败。
固定版本间[重传统计口径有差异](../test/phase3b/TIMING-2026-12-15.md#两个依赖的重传字段)，
接收端的重传字段不用于证明握手是否重发。

独立核对[固定调用端的 TCP 定时器](../test/phase3b/testdata/tcp_timer_test.go)时，
从仓库根目录进入官方调用端所用的模块，以 Go 1.27.4 执行以下命令。
模块使用已锁定的 gVisor 版本。测试只创建内存网络栈，以手动时钟推进测试时间，
不连接主机网卡、不使用真实节点。没有应答时观察到的发送次数、取消后的行为以及
对端在第 7 秒前后就绪的对照只用于定位，不能作为两节点收发或 AT35 通过凭据。

```powershell
Push-Location integrations/tsnetserver
go test -race -count=20 -timeout=75s -mod=readonly '-tags=integration,ts_omit_logtail' ../../test/phase3b/testdata/tcp_timer_test.go
Pop-Location
```

直接监听使用同一份[接收端测试](../test/phase3b/testdata/receiver_test.go)，只在临时副本
替换 Go 导入前缀。各组对照均独立于默认用例。不得将测试进程中的主动探测、等待或对端重启添加到生产转发、
更改路由或据此推断实际网络状态。真实手机仍按 AT09、AT35 独立取证。

### 在真实 Tailnet 复核重载

[Windows 现场记录](../test/phase3b/FIELD-2026-12-15.md)保留了初次临时注册的失败、
三种生命周期对照和普通测试接收端的四轮收发。固定版临时节点关闭时注销，
普通节点拒绝内存存储。要保持同一身份，需提前授权使用独占测试目录，结束后注销和清理。
该用例只验证同一台主机上的独立用户态进程，不能代替 Android 或关闭隔离环境中的首次连接问题。

### 独立复核 FlClash Android 核心

`-flclash` 按固定提交另取 FlClash 的 Go 核心和其原始 `core/Clash.Meta` 子模块，
不替换为独立的 Mihomo 发行版。Go 模块压缩包不包含 Flutter UI。外层第一份补丁限定在
`core/go.mod` 与 `core/go.sum`，第二份限定在 `core/lib.go` 的底层网络保护适配。
临时主模块另绑定已重放补丁的 MetaCubeX Tailscale 与本仓库。
常规验证会在宿主机上运行日志层的并发、级别过滤和文本保真测试，需具备 Go 的 `-race` 构建环境。
单独指定 `-stage-dir` 只准备源码。验证步骤及结果见[重载记录](../test/phase3b/ANDROID-RELOAD-2026-12-16.md)。
构建 `core/mobile` 前先检查两种标签下实际依赖的包。启用时须同时包含 MetaCubeX 的
`tsnet` 和 Embedded 写入器，禁用时两者均不可出现，禁止混入官方系统核心。

构建后用 Go 的 `-overlay` 将[订阅测试](../test/phase3b/testdata/profile_test.go)临时映射到
原版 Go 核心的测试包。在同一路径依次启用、更新目标与凭据、一次性引导、引用本机凭据、
停用、移除，分别测试下划线与
连字符两种写法。使用现有配置校验、摘要、合并和出站解码函数，确认原文件未被改写、摘要
没有测试凭据，独立入站规则完整保留。逐项核对 12 条通过记录，缺项、重复、跳过或只编译均不算通过。
这项宿主测试不会触发登录或实际转发，测试文件不会进入移动端程序。

接着使用外层模块固定的 `gobind` 对原版和增强版分别生成
`com.follow.clash.core.mobile` 的 Java、Go 和 JNI 源文件，核对文件名和字节摘要。
输出到临时目录并在返回时移除。另需审阅源码可使用
`go run -mod=readonly ./scripts/build-embedded -flclash -stage-dir flclash-review`，
该命令只准备新目录。进入 `build/flclash-review/flclash/core` 后可在已配置的独立
Android 构建环境使用 NDK r28c、SDK、JDK 和同版本 `gomobile`、`gobind` 继续验证。
独立构建 AAR 时需与固定上游的 `build_config.yaml` 和 Gradle 的 `bindCore` 参数保持一致，
包括链接器选项、核心版本和 Go 默认运行时配置，才能与 APK 的原生库逐字节比较。

```powershell
$godebug = (go list -mod=readonly -f '{{.DefaultGODEBUG}}' ./cmd/core).Trim()
if ($LASTEXITCODE) { throw 'Cannot read Go defaults' }
$flags = "-w -s -X=github.com/metacubex/mihomo/constant.Version=v1.19.34 -X=runtime.godebugDefault=$godebug"
gomobile bind -trimpath '-target=android/arm64' '-androidapi=24' `
  '-javapkg=com.follow.clash.core' '-tags=with_gvisor' "-ldflags=$flags" -o core.aar ./mobile
```

这个命令只面向已有相应许可和环境的机器。核对 AAR 的 Java 类、`arm64-v8a/libgojni.so`、
Android 平台和实际运行记录。再使用固定 FlClash 项目的原有打包入口完成 APK 验证，
不要提交签名材料或复制 Android 私有状态。

### Windows 合成配置和双端口对照

为 D07、T33、T44、T81、AT35 的设备验证准备测试对端。仅在受控 Windows 环境使用已审核、
按上文固定提交构建的 `flclash-review` 源码树，预置 Go 模块缓存。使用 PowerShell 7.2 或更高版本，
输出目录取新名称。脚本关闭模块下载，生成的测试程序仅用于实验。

```powershell
.\test\phase3b\check-mobile-core.ps1 -Stage flclash-review -Output mobile-check
```

需要检查并发时，在同一准备目录下另选输出目录并加上 `-Race`，例如
`-Stage flclash-review -Output mobile-check-race -Race`。需启用 CGO 并备好 Windows 竞态工具链。
两个测试进程都使用竞态编译选项，保留相同的拨号时限和回包要求。

[对照脚本](../test/phase3b/check-mobile-core.ps1)先用两个独立的测试端核对调用端、
本地控制服务和事件计数，再将[核心测试](../test/phase3b/testdata/staged_profile_windows_test.go)
映射到临时 FlClash 源码。第二组由独立进程读入与[设备用例](../test/phase3b/testdata/android_app_windows_test.go)
同样的合成 YAML，走原解析和合并代码，仅启动一个指定出站。两个 TCP 入站分别转发至
测试进程的 IPv4 回环服务。每次传输 4096 字节随机挑战并核对完整应答。
明文仅用于本机测试控制、合成配置和回环目标，未用作 Observer 上报。中继使用本次证书指纹。
两组均须有四次对应回执与明确 PASS。第三组 `TestMobileStagedLimits` 进一步验证单规则上限、
另一规则可用、两条空闲连接按时关闭和原端口可以复用。它们都在 Windows 上执行。

第四组 `TestMobileStagedReload` 在同一个测试进程中预解析 FlClash 配置，核对回环测试范围，
并确认未应用的代理不能拨号。然后走固定版本的 `applyConfig` 和 `handleShutdown`。
以私有进程管道确认配置已应用，依次检查首次关闭监控、开启、
再次关闭和移除配置段。每轮用两条新 TCP 连接核对 4096 字节回包、远端稳定 ID 和节点公钥，
单次拨号仍限 12 秒。关闭后再查旧出站已失效，释放该进程独占的临时选择缓存，
只有子进程成功退出才记为完成。此项不启动宿主控制监听、系统代理或 TUN，
不能替代 Android 的后台、系统 VPN 或耗电验证。

要从合成订阅源逐次下载配置并复核控制服务限制，使用独立的 `-Subscription` 模式。
该模式只在 Windows 上运行，不能和 `-Delivery`、`-HoldAcrossReload` 或设备开关合用。
先执行无入站的临时节点重载。三份配置依次省略、启用、移除监控，主动关闭已替换的旧包装器。
对端须验证 5 次请求使用同一标识和公钥，核心在交接期间零注销，退出时注销一次。
控制端仅通过标准输入交付随机路径，检查并发读取时只有一个请求能获得该阶段配置。
随后先启用直配并变更一条入站端口，再禁用直配并恢复端口，最后移除第二条规则。
每次核对回显和节点身份。模拟控制服务下，即使凭据已获批准也应保持零上报请求。

```powershell
.\test\phase3b\check-mobile-core.ps1 -Stage flclash-review -Output subscription-check -Subscription -Race
```

另选新输出目录，附加 `-HoldAcrossReload` 单独检查 [ADR-0035](adr/0035-inbound-profile-handoff.md)
要求的原有连接交接。回显服务在第 2、4、6 次请求收齐并校验 4096 字节后暂不回复。
调用端收到下一份配置的应用回执、确认对应请求仍在等待后才放行应答，随后在新配置下
重新拨入第一条规则。测试必须收到 3 条顺序一致的 `HANDOFF` 回执和原有的 8 个完整回包。
不增加预热请求，不改变拨号时限。默认的四组顺序对照仍需单独执行。

```powershell
.\test\phase3b\check-mobile-core.ps1 -Stage flclash-review -Output active-reload -HoldAcrossReload -Race
```

以上默认命令不操作设备。完整开发包实机实验另需获得授权，确认无其他 VPN，限制到测试应用并关闭系统代理。
只对测试用四个临时回环端口建立独占 USB 反向映射，禁止覆盖已有映射。测试后只撤销本轮端口。
实机选择 `TestIsolatedMobileApp` 或 `TestIsolatedMobileLimits`。只连接本次实验的合成配置、
控制服务、中继和回显端。总预算 12 分钟，外层超时至少 13 分钟，包含在预算内的
`detach_now=true` 表示进入 90 秒清理窗口。立即停止开发包并逐一解除映射，再核对端口和退出码。
应在测试端退出前清理，避免设备对已结束的中继重复建连而拖慢 ADB。窗口开启本身不代表通过。
不传入订阅、账号、真实 Auth Key 或已有状态。详情见[测试记录](../test/phase3b/ANDROID-2026-12-15.md)。

### Android ARM64 核心重载

按 D07、T33、T44、T81、AT35 在同一份固定 FlClash 源码上运行。准备 Windows 端 Go 工具链和
模块缓存，沿用前面的阶段目录，每次指定未使用过的输出目录。第一条只交叉编译和模拟 USB 异常。
第二条仅在已获准的 ARM64 测试机上执行，要求一台且仅一台已授权的 USB 设备，且没有已有的
ADB 反向映射。工具不在 PATH 时，用 `-AdbTool` 指定受信任的 Android Platform Tools 中的 `adb.exe`。
需要验证未完成的请求能跨过配置更新时，为第二条命令另选输出目录并加 `-HoldAcrossReload`。
这会单独执行 8 次收发，使用同一份 ARM64 核心。仅改变测试对端发出应答的时机。

```powershell
.\test\phase3b\check-mobile-core.ps1 -Stage flclash-review -Output arm-build -AndroidArm64
.\test\phase3b\check-mobile-core.ps1 -Stage flclash-review -Output arm-device -AndroidArm64 -RunOnDevice
```

[USB 用例](../test/phase3b/testdata/usb_reload_windows_test.go)固定设备连接，在独占临时目录
核对核心 SHA-256，映射四个回环端口。Windows 运行一次性控制服务、证书固定的 DERP、合成配置和
回显服务。受测设备直接执行 Android ARM64 Go 测试进程，在同一核心中依次应用四份配置。
使用上面的双端口和 12 秒首拨断言，另要求设备进程成功退出、临时文件和目录移除、映射数归零。
摘要、映射目标或连接发生变化时，保留无法核实的对象并报告失败。测试不可强制中断后直接判为通过。

该模式使用 `CGO_ENABLED=0`。附加 `-Race` 时只检查 Windows 调用端。无需 root，不安装 APK，
不调用系统 VPN，也不使用个人账号。结果不涵盖 JNI、Flutter 界面、Android VpnService 或正式控制面。
各次实测的逐端口耗时、清理结果及跨机未通过项见[手机核心重载记录](../test/phase3b/ANDROID-RELOAD-2026-12-16.md)。

### Embedded 三节点投递对照

D07、T39、T40、T65、T66、T73、T79 的短测通过 `-Delivery` 单独运行。
沿用上面的阶段目录和工具链。先执行 Windows 双端对照，再按相同的 USB 要求运行真机版。
手机需要支持毫秒时间读取。只加 `-AndroidArm64` 时仍只构建和校验模拟输入。
`-HoldAcrossReload` 使用独立的配置重载用例，两者分别执行。

```powershell
.\test\phase3b\check-mobile-core.ps1 -Stage flclash-review -Output delivery-host -Delivery -Race
.\test\phase3b\check-mobile-core.ps1 -Stage flclash-review -Output delivery-direct -Delivery -DirectToken -Race
.\test\phase3b\check-mobile-core.ps1 -Stage flclash-review -Output delivery-device -Delivery -AndroidArm64 -RunOnDevice -Race
.\test\phase3b\check-mobile-core.ps1 -Stage flclash-review -Output delivery-device-direct -Delivery -DirectToken -AndroidArm64 -RunOnDevice -Race
```

[接收端](../test/phase3b/testdata/delivery_windows_test.go)在独立的用户态节点中运行私网服务，
与另一个重点测试节点各自核对发送方身份。手机只映射回环控制和固定指纹的 DERP，
通过[测试专用适配器](../test/phase3b/testdata/delivery_core_test.go)绑定唯一测试出站和这两个节点。
适配器仅编入测试程序。测试首先确认生产适配器仍拒绝实验控制地址，
再用合成 YAML 验证一次性引导、待批授权、重点探测、引用凭据重启及撤销。
注册材料来自本次测试服务，通过子进程标准输入传递，不需要真实账号、订阅或设备 VPN。

加 `-DirectToken` 时，接收端先核对并批准本次合成手机的独立授权，测试程序仅接受直配凭据。
首次启动和恢复积压时都走原代理解码器。不得访问引导兑换和状态查询接口。
撤销后须由真实私网处理器拒绝首次注册并返回 401。继续运行写入器 34 秒，跨过下一采样时刻，
任何额外请求都会失败。两个模式的结果按[独立令牌投递](../test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md#合成网络的独立令牌投递)
和[一次性引导](../test/phase3b/DELIVERY-2026-12-16.md)分别记录。

第一批在写入前返回 HTTP 503。第二批先交给真实处理器入库，再把成功回执替换为 HTTP 503。
两次重试均须保持原批次与内容摘要。比对第二批的两份回执，要求批次标识、幂等键和确认序号相同，
重试新增事件为零，重复数等于原接收数，没有冲突或隔离。心跳可能没有事件，另查历史核对样本数。
先要求 6 次注册、6 次上传尝试、4 个批次确认、4 个历史样本、2 个连续区间、
1 个重启断点及 1 次成功重点探测。

在第五批写入前再返回 503，写入器收到保留队列通知后停止。沿用同一存储及凭据引用，
分别改变本机身份、服务节点、固定地址及整组服务目标，要求 4 次均在节点核验和拨号前拒绝，
服务端仍只有 4 个样本。恢复原配置后应先补传第五批，再发送新的启动样本。
此时累计 9 次尝试和 6 次确认，历史中须有 6 个样本、2 个连续区间、3 个重启断点。
还须核对流量总量未变、重点探测未重复、撤销后不能继续发送。

直配模式另验证[双目标积压与撤销](../test/phase3b/ROTATION-2026-12-20.md)。
第五批积压后切到具有独立节点、凭据和存储的第二个接收端，在那里也保留一批未提交的数据。
切回时显式提供对应授权。恢复原目标后再次切到第二个接收端，要求 4 次尝试确认 2 批。
非活动目标不得收到请求，两个方向交叉使用凭据都须在拨号前拒绝。第二个目标仅注册时
查询必须返回链路不可见，不能用一次空历史的成功查询代替。两端分别执行撤销和 34 秒静默检查。
同一次复测另在手机常规开发包上验证[强停后恢复已保留的入站规则](../test/phase3b/ROTATION-2026-12-20.md#手机强停与普通重开)，
未启动系统 VPN。此用例使用隔离测试控制服务，明确要求没有监控写入。

[常规包方案 A 现场复测](../test/phase3b/ROTATION-2026-12-20.md#常规包实网断网恢复和目标轮换)
另在正式 Tailnet 上用两个端口分别绑定授权和存储。首次登录由辅助包完成，
同签名更新后由常规包承担上报。Wi-Fi 断开 37.916 秒后恢复，查到补传和新的采样。
强停重开及切回原目标时，均先核对未提交批次的内容摘要与身份，再接收新会话。
同一接收节点上的两组授权分别撤销，入库 9 批和 3 批。跨节点轮换仍只有隔离实验结果。

保留首次查询结果和窗口的 UTC 精度。若最新采集时间仍在窗口之后，等到真实时间越过该毫秒
再查一次，给计时误差留出余量。测试不调整时钟或补造样本。控制服务提供合成在线标记，
延迟来自实际 Disco 回执。
结果和限制见[投递复核](../test/phase3b/DELIVERY-2026-12-16.md)。
正式控制面、真实订阅、Android 宿主保护与 G03 仍需独立验收。

### Android 离线验包

Windows 下用 PowerShell 7.2 或更高版本运行[离线验包](../test/phase3b/check-android.ps1)。
为固定开发包分别提供可信构建回执中的 APK 与 AAR 摘要，以及 JDK 17、SDK 37、NDK r28c 和 Go。
`$sdkRoot` 应包含 Build Tools 37.0.0 和 `ndk/28.2.13676358`。命令从项目根目录执行。

```powershell
.\test\phase3b\check-android.ps1 -Apk $apk -ApkSha256 $expectedApk `
  -Aar $aar -AarSha256 $expectedAar -Sdk $sdkRoot -Jdk $jdkRoot -CheckImports
```

脚本核对开发签名形式、包名、ABI、绑定类、Go 构建信息、库文件与 NDK 精简后的核心摘要。
另用同一 NDK 的 `llvm-readelf` 和 `llvm-nm` 确认 AAR 中的 ARM64 共享库与 18 个 Mobile JNI 导出名。
可选的 `-CheckImports` 逐库检查 APK 的 ARM64 文件头和直接强符号依赖，
先查同包库，再核对最低版本 API 24 和测试机 API 29 的 NDK 符号名。
此检查不判断符号版本、运行时动态加载或 Java 回调。
本轮用独立构建的 AAR 对照完整应用，并对两个 Go 核心核对开发清单，
详见 [Android 绑定复核](../test/phase3b/ANDROID-2026-12-16.md)。
动态链接、Java 回调和应用行为仍需单独运行验证。
签名主体名称只用于识别开发包类型，不能代替可信摘要或发布者身份校验。
检查期间仅将待比较的原生库写入两个新临时文件，结束后移除。不会调用 ADB、访问设备、
生成签名或更改 SDK。另按[构建和实测记录](../test/phase3b/ANDROID-2026-12-15.md)
核对上游文件、JVM 测试和运行环境。

## 私网配置与撤销

1. 使用更新后的私网 Server 与授权库。核对目标为同一 Tailnet 上已登录的原 Tailscale 出站，
   取稳定节点 ID。机器名、IP、出站名称不能代替稳定 ID。禁用采集和未配置入站时仍按原出站惰性启动。
2. 在服务端以现有专用服务账号运行 `observer-server embedded-issue ABSOLUTE_DIR NODE_ID`。
   仅在原 0700 的服务目录生成一个新的 0600 私有 JSON 文件并登记待批记录，终端显示文件名和
   待批采集器 ID。文件已存在时拒绝覆盖。文件包含凭据，保持在受信通道和私有存储中。
   不要贴入工单、日志、命令参数、截图、测试样本、公共订阅或代码库。
3. 把文件的 `observer` 对象交给受信配置的维护方，放在正确的 `proxies[].type: tailscale`
   条目内。可用普通配置或受信订阅。保持 `enabled: true`、`mode: passive`、
   `transport: tailnet` 和签发的目标、稳定身份、地址及独立令牌。正常刷新配置即可。
   不需要设置独立 Override、额外账号或 Flutter 按钮。提供方可读取明文、改目标和启停采集，
   也可添加受限 TCP 入站，请仅信任能接受这一风险的来源。无需入站时省略 `inbounds`。
4. 私网面板核对 Embedded 模式、节点与待批 ID，再批准。等效本机命令为
   `observer-server collector-approve ABSOLUTE_DIR COLLECTOR_ID`。尚未批准的实例不能上传。
   使用对应出站后查看最近采样、私网链路和分路径历史。要停采可移除对象或将 `enabled` 设为
   `false` 后重载。要撤销写入权，用私网面板或 `collector-revoke`，另从受信配置移除凭据。
   及时清理不再使用的私有配置副本，撤销不自动删除旧历史。
5. 换目标、换节点、换签发地址或轮换凭据，使用新配置独立授权。旧凭据不能用于新目的地。
   旧队列保留在原私有存储内，未提供跨目标自动导入或合并。重新安装 Android 包若不能访问旧
   沙箱，需重新登录、比对当前节点、重新签发，并保留旧包和旧配置直到确认新实例工作。

## 一次性引导

依据 [ADR-0036](adr/0036-embedded-enrollment.md)（T39、T40、T73），以下操作使用开发版私网服务。
`token`、`bootstrap_token`、`token_ref` 三者只选一个。保留直配方式，不要求另建本地 Override。

1. 先[备份和升级](SYSTEMD.md#更新停止和恢复)到授权库 v3。以专用服务账号执行
   `observer-server embedded-bootstrap ABSOLUTE_DIR NODE_ID`。核对稳定节点身份。
   `private-eb-*.json` 内有短效邀请，按直配文件的权限要求交付给可信配置维护方。
   邀请十分钟内可兑换一次。未兑换时可用 `observer-server embedded-cancel ABSOLUTE_DIR INVITATION_ID` 作废。
2. 把私有片段的 `observer` 对象放入同一出站并重载，在有效期内使用该出站。设备先核验服务身份，
   生成并保存在本地私有目录的独立凭据，仅提交其摘要。Windows 使用当前用户的 DPAPI 保护。
   私网面板上会出现新的 `ec-` 申请。核对节点、模式和申请 ID，在待审期限内批准。邀请本身没有写权限。
3. 兑换后可移除 `bootstrap_token`，改用值为原邀请编号（`eb-` 加 32 位小写十六进制）的 `token_ref`。
   引用只在原设备、原用户、原状态目录和绑定目标下有效。禁止填写文件路径。重启时仍需私网核验，
   回执丢失时先查已有申请。凭据文件损坏或丢失时，先拒绝或撤销旧申请，再签发新邀请。
   切换用户、设备或沙箱不复制机器文件。原配置的维护方可以读取片段内容，请及时移除不用的私有副本。

## 探测与备用通道

依据 [ADR-0038](adr/0038-embedded-adaptive.md)（D05、T65、T79、AT31），以下是开发版的 `observer` 字段。

| 字段 | 行为 |
|---|---|
| `mode` | 签发片段显式为 `passive`，完全禁止主动诊断。启用监控且省略该字段时为 `adaptive`，默认无周期 Ping。兼容值 `active` 需要显式重点节点清单，仍受同一预算约束 |
| `derp_after_seconds` | 默认 30，支持 30 到 3600。只有活跃直连的降级事件及连续 DERP 观测才能触发。休眠、空闲、换代和记录缺口会切断证据 |
| `focus_peer_ids` | 默认无。受信配置可授权最多 12 个不同的稳定节点 ID，使用逗号分隔的字符串。仅测已知在线对端。禁止自身、Observer Server、任意地址和域名。被动模式应移除此项 |
| `public_fallback_enabled` 与 `public_fallback_url` | 默认关闭。需同时显式启用和指定独立 HTTPS 主机，如 `https://upload.example.test`。不附路径、查询或端口。仅用于独立授权的备用投递 |

异常与重点诊断按触发原因分别记录，共享本节点每小时 12 次会话、2 个并发、每个对端 5 分钟冷却。
使用原出站 Disco Ping，每次限时 3 秒，重点测量只尝试一次，异常诊断只在超时时重试，总共至多三次。
同一路径积累 20 个有效 RTT 后，连续三次超过基线 P95 两倍且至少 100 ms 才构成延迟异常。
无近期私网确认、预算不可用或发现授权失效时停止调度。重载、异常退出及更换目的地不重置原节点的预算。
打开面板不会主动发包。探测可能保持 NAT 映射或改变链路。私网链路历史将探测结果与真实选路分开，
超时保留未知，不能据探测推算业务 RTT 或对端状态。本轮未实现独立 Survey。

按 [ADR-0037](adr/0037-embedded-protected-fallback.md)（T54、T76），先在两端授权[专用备用入口](TUNNEL.md)。
备用投递需宿主同步保护底层 DNS 和 HTTPS 套接字。在没有该宿主能力的独立 Mihomo 上仅保留私网投递与队列。
引导产生的机器凭据也绑定备用设置。启用、移除或更换备用地址时，先核对旧队列是否送达，
再撤销旧授权、取得新邀请并按新设置注册。直配时由受信配置重新指定匹配的凭据。
关闭备用时移除两个字段并重载。原队列保留在原目标，已入队批次不能因换目标而被转送。

## 运行边界与判读

- 复用原出站的 LocalAPI、MagicSock、网络栈、私网源地址和生命周期。按地址族绑定，连接前后
  复核稳定节点与专用私网目标。方案 A 的 HTTP 只走该通路。方案 C 以专用私网地址连接并保留
  原 Host、SNI、证书验证。无法得到一致身份时不发送上报凭据。未使用普通系统出站或代理组兜底。
- [协议 8.8](PROTOCOL.md) 的核心选择与实际收发计数分别记录。底层拨号是本次出站的累计尝试、
  失败次数，包含为网络栈提供的拨号。它不能推出代理可用性、业务故障、RTT 或丢包率。统计
  不计入业务流量。密钥过期、缺失、已超期或无观测时保留未知。
- 配置已启用时仍须检查私网确认和最新采样。入站监听依照 [ADR-0002](adr/0002-tailscale-inbound-forwarding.md)
  独立启停，始终只允许明确配置的 TCP 字面回环目标，不向公网、LAN 或域名转发。
- **关闭手机 VPN 后仍需核对入站。** [本次 Android 实测](../test/phase3b/ANDROID-2026-12-15.md#android-开发包双端口实测)
  发现选择配置后，即使仪表盘仍显示“启动”，显式启用的 `inbounds` 也可能已经开始收发。
  只导入可信配置。要停止对应服务，从配置移除规则并确认重载成功，再从授权对端验证端口已释放。
  不要把停止采集、关闭 VPN 或手机休眠当作端口已经关闭的证据。
- 同一出站的所有监听都绑定成功后才开始处理连接。若其中一条运行时绑定失败，整组监听撤下，
  其他出站与原有 VPN 不受该组关闭逻辑控制。取消父任务也会释放该组连接和端口。空闲超时
  按双向的最近活动计算，持续单向发送仍可接收回复。TCP 一端正常结束写入时对向仍可发送。
- 在 Windows 上，如果出站的状态目录与规范路径仅大小写不同，还须逐层核对两者指向同一
  普通目录，再使用规范名称。
- 在部分 Android 设备上，主用户的 `/data/user/0` 是直接指向 `/data/data` 的系统链接。
  依 [ADR-0041](adr/0041-embedded-android-app-directory.md)，仅对当前应用 `files` 目录下的
  状态目录核对这一别名。两种写法的后缀须完全相同，逐层检查目录身份、所有者与写入权限。
  自建链接、其他用户的别名以及被替换的 `observer-private` 子目录均不可用。
  其他情形沿用精确路径匹配。队列按
  [ADR-0025](adr/0025-outbox-file-limit.md)约束每个目标的主文件大小。
- 真机仍需比较原版与增强版的登录、重载、关闭、共享身份、VPN 分流、DNS、应用休眠、强杀、
  网络切换和耗电，检查前后逻辑节点数、监听释放和无残留上报。按 AT35 在同一台真机上用
  自有回环测试服务实测授权来源、有限连接、超时及 Doze 行为。签名、许可证与制品溯源独立核验。
