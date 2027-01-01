# TESTING.md — 测试策略、性能基准与发布准入规范

[CI 验收与发布预检](CI.md)列出自动检查、覆盖率摘要、主干验收回执和两条版本流程。
AT01–AT35 的矩阵校验只验证编号、完整性和优先级。真实环境、长测、签名与分发证据仍按本文件逐项核对。

[25h 开发验证](../test/phase3/DEVELOPMENT-25H.md)按功能区分本机回归、候选制品核对与待实机验收的项目。

## 私网告警与诊断（T14、T50、T67、AT22）

按 [ADR-0125](adr/0125-private-alert-center.md) 与[告警中心说明](zh-CN/ALERTS.md)分别检查诊断证据、授权过滤与通知。根模块运行 `go test -race ./internal/alerts ./internal/history ./internal/storage ./internal/server`。在 `web` 运行 `npm run build`、`npm test` 和 `npm run test:browser`。Linux 私网接收端还要验证服务连续评估和重启后的持久化。

- 首次协商、空闲、过期、计数重置、缺失路径事件和监控流量不能充当业务故障。恢复要有更新的相反证据。新采集会话和切换直连地址族后，检查历史状态和新延迟基准。
- 核实授权撤销、只读账号、公网入口、来源变更和并发操作。确认和静默后重载并检查持久化。不得仅通过模拟网页数据代替接口验收。
- 仅用合成受信端点检验 TLS、拒绝跳转、聚合字段和变更目标后默认关闭。任何外部通知、真实中继故障或现网告警均另行验收。

## Windows 开机后台采集

按 [25h 本机和实机清单](../test/phase3c/BACKGROUND-25H.md)分别记录进程异常退出、服务管理器自动恢复、开机上报、拒绝与撤权。依据 D03、T28、T40、T67、AT14，退出桌面后的批次回执不能代替无人登录后采样的证据。

## Windows 连续更新和构建复核

依据 [ADR-0106](adr/0106-security-builder-pins.md)、[ADR-0107](adr/0107-windows-release-history.md) 验证 D04、T26、T40、T55、T56 和 AT14。使用 Windows x64 上的 Go 1.27.5、已准备的本地依赖和支持竞态检测的编译器。

```powershell
go test -race -count=1 ./internal/windowsfull ./internal/release ./internal/winsetup ./cmd/observer-migrate
go test -count=1 -run 'Test(Previous|History|Successive|TwoGenerations|ManagedGuard|Historical)' ./internal/windowsfull ./cmd/observer-migrate
node --test scripts/ci/acceptance.test.mjs
```

对保留原版、独立安装和全新安装，分别检查直接升级、跨代、两次成功更新后的下一次升级。前置检查要拒绝未确认的旧事务、无对应归档的确认记录、错误安装类型、代次倒置、同代多条回执和相同文件名下不同的签名对象。在新的试用开始后模拟旧归档不可用，复核本轮仍能退回直接前一版。不要在业务机器上删除备份来模拟故障。

同一代码构建两轮 Full 与 Recovery，分别核对清单及每个文件。全新安装 MSI 的包标识按构建独立生成，容器时间也会变化。用只读数据库会话核对安装表、内嵌文件及驱动，对比 15 个成员和实际工具链。选定一个 MSI 后，须单独绑定该文件及外层清单摘要，不能以内容相同代替验签。旧签名不授权新程序。

Windows CI 核对两个架构的核心、命令行、采集器、诊断和桌面程序，再扫描 x64 预览器和未配置发行密钥的恢复程序。交付前还须分别复扫实际发布程序、恢复与维护组件和最终单文件安装入口，核对扫描器、数据库时点与签名覆盖的摘要。预览器不包含交付内容，不得用它的通过结果代替成品核验。

## 采集授权移除与替换

按 T17、T35、T37、AT14、AT24 和 [ADR-0139](adr/0139-peer-collector-grants.md)，用 `go test -race ./internal/storage ./internal/server` 核对 v3 迁移、并发替换、上传途中撤销、重启后拒绝旧凭据、显式来源不串读及空名册。保留独立的读取权限和历史数据。在 `integrations/tsnetserver` 运行 `go test -tags=ts_omit_logtail -run 'TestCollectorLedgerSurvivesWriterRemoval|TestReceiverRosterWithoutPairedWriter' .`，核对授权库丢失时拒绝重建、读取端可识别空清单及替换后的来源。
在 `web/` 中运行 `npm run build`、`npm test` 和 `npm run test:browser`。用合成账号核对移除确认与取消、最后一项移除后刷新、重新添加入口、全网拓扑与单机视角。

## 采集器上报详情

按 [ADR-0110](adr/0110-private-collector-health.md) 核对 T35、T40、T64、T67、T77、T78。根模块执行 `go test -race -run 'QueueHealth|Outbox|LostACK|DeliverySwitch|FullPrivateEndToEnd|FallbackPrivateGrant' ./pkg/protocol ./pkg/sdk ./internal/lite ./internal/storage ./internal/server`。覆盖过期、容量、失败回滚、并发读取、旧进程补传、迟到确认、旧版缺字段、非法输入、重复和乱序。验证公网备用及只读视图不携带计数。面板运行 `npm test` 与下文的浏览器套件，分别核对零、缺失、过期、补传、窄屏、中英文、深色主题和刷新后仍可查看同一行。采集失败不能按网络丢包计数。

按 [ADR-0111](adr/0111-private-clock-receipts.md) 另跑 `go test -race -run 'ClockReceipt|PrivateClock|PrivateReceipt|FeedbackExchange|DeliverySwitch|ClockExchange|EventTime' ./pkg/protocol ./pkg/sdk ./internal/lite ./internal/server`。覆盖两小时旧样本、正负偏差、重启与换目标、回执错误、公网备用不可见、并发、超期、跳时、旧版以及多写入端撤权。用浏览器的偏好设置场景核对两个真实私网处理器请求。第一份只有到达证据，第二份完成对时。合成发送端慢两秒，确认偏差方向、不确定度、计数和窄屏显示。另一组通过数据库直接写入，必须显示未知。不要调整测试机系统时钟。

按 T64、T77、AT06、AT14 与第 12.1 节运行 [Full 回执与流量短测](../test/phase5/FULL-FEEDBACK.md)。用 10 个独立采集器并发提交，每条回执只能完成本采集器的上一次交换。分别核对首次上报、后续请求、队列、服务端入库结果和各方向计数。Windows CI 要求 `TestFullFeedbackBudget` 有明确通过记录。短测的 HTTP 流量折算不能替代真机 G08 验收。

## Full 私有路径切换

按 [ADR-0124](adr/0124-full-path-presets.md) 另测 `go test -race ./internal/fullpath`、桌面模块的 `go test -race -tags=ts_omit_logtail ./...`、集成模块的 `go test -race -tags=ts_omit_logtail ./androidfull ./cmd/tailnet-observer` 和 `python3 -I -B test/phase3a/passive_client_test.py`。验证账号和设备变更、停用候选、重复填入、不足六轮、探测差值与失效快照。Linux 原生另验私有目录、并发、硬链接与替换。桌面浏览器核对填入时没有核心写请求，需人工确认后才应用。真机保存、重启和双端实流须另验。

按 [ADR-0103](adr/0103-path-decision-evidence.md) 和 [ADR-0112](adr/0112-path-failback.md) 核对 T26、T40、T45、T67。应用完整补丁链后，在上游目录运行 `go test -race -tags=ts_omit_logtail,observer_full -run '^TestObserver' ./net/observerpath ./ipn/localapi ./wgengine/magicsock`。核对确认轮次、候选改变、窗口重置、旧接口不带新字段、过期和重复读取。三个 `TestObserverFailback` 用例应覆盖回切条件双向改变、连续达标、交替波动与中继失效。仓库根模块运行 `go test -race ./internal/fullpath`，三端用合成路径验证未发、超时、门槛和待确认的区别。Windows 浏览器检查 350、670、1080 三种宽度，Linux 桌面绑定使用模拟 GTK，Android 单测不代表真机确认。

按 [ADR-0089](adr/0089-full-private-path.md) 验证 D04、D06、T23、T26、T40、T45、T46 和 T67。选路仅由两端本机授权。已完成的隔离验证见[本机验收记录](../test/phase4/FULL-PATH-LOCAL.md)。基于已核对的官方核心重放补丁，以下命令从仓库根目录开始，输出目录需为新目录。

```sh
go run -mod=readonly ./scripts/stage-android-full -out path-lab
cd integrations/tsnetserver
TS_PANIC_IF_HIT_MAIN_CONTROL=true go test -mod=readonly -modfile=../../build/path-lab/full.mod \
  -tags=ts_omit_logtail,observer_full,integration,observer_derp_lab \
  -race -count=1 -timeout=12m -run '^TestObserverPath' ./derpservice
```

- [实验用例](../integrations/tsnetserver/derpservice/observer_path_integration_test.go)使用回环控制面、两台临时客户端、一至两台真实私有中继和随机回显。只替代测试用的底层 UDP 网络。不使用真实节点、密钥或官方控制面。
- 手动组先拒绝单边启用，随后由另一端配合。核对两端私有计数、独立转发计数和 Full 读取接口。在活动连接上主动撤销再重新指定，中继失效时仍应能在原 TCP 连接通信。
- 双站点组让两端按相反顺序指定同两台站点，先选择质量更好的站点，再只增加该站点的时延。两个站点都在线时要能切到另一站，复查两端实际收发和中继名称。
- 自动组三次分别在 A、B 之间注入时延、丢包和抖动。验证正常直连时不动，劣化时中继有实际优势，移除故障后读取到明确的直连恢复或直连更好证据，恢复后中继发送数停止增长。不可把中继断线当成主动回切。
- 反向组让直连持续超过 120 ms。一组提供更慢的中继，另一组提供比直连快但仍超过 180 ms 的中继。两台中继都要有实际回复。各观察四个不同的决策时点，核对候选门槛与原因不同、两端保持原路径且私有数据计数不增加。不能把没有候选、从未探测或单纯无法配对当成通过。
- 静默站点组保持两端连接，停止中继转发。核对超时退出、原 TCP 流继续通信、撤销一端许可时不重新进入、重新批准后恢复。用 `node ../../scripts/ci/go-test.mjs path` 替代上面的 `go test` 执行相同筛选时，由脚本启用竞态检测和单次运行，必须收到八个场景与两个父测试的通过回执。空选、跳过和缺少子测试均不能通过。独立中继与管理历史分别由 `relay`、`manager` 组核对。
- 核心的 `TestObserver` 用例还验证时钟、孤立尖峰、过期、冷却、多候选、递归保护、并发撤销、身份变更和队列饱和。旧核心不提供写入口，界面不可静默启用。
- 桌面 WebView、Linux 本机命令与 GTK、Android 原生页分别核对相同模式和选择范围。设备实测需另行明确两端、中继、维护窗口及回退范围。合成测试不能证明任意真实线路能加速或满足长期资源预算。

## 私有中继的回退保护

按 [ADR-0114](adr/0114-runner-rollback-write.md) 核对 T72、T80、AT21 和 AT32。在根目录运行以下命令。第二条用于 Linux 的实际文件写入与重开。

```sh
go test -race -count=3 -mod=readonly -run '^Test(Trial|JournalReceipt|RunnerRecovery|Cycle)' ./internal/runner
node scripts/ci/go-test.mjs runner -timeout=2m ./internal/runner
```

要求启停各七类异常、写盘失败期间收到确认和重复任务、回执对象隔离、拒绝不完整的持久化记录。Linux 另用一次性目录模拟权限检查阻止写入，恢复权限后重新打开记录。CI 要求逐项通过，包括两个 Linux 专用场景。测试不接入生产中继，不关闭现有监听。不能把进程内的待回退标记当作断电后仍可读取的记录。

## 中继检查与心跳时间

按 [ADR-0115](adr/0115-relay-check-time.md) 验证 T37、T52、T67、T70、T72 和 T80。时间边界包含心跳新但检查旧、任一时间缺失、时钟超前、迟到回执、未收到回执和后续有效观察。Runner 连续写盘失败时只能报告不可用。核对累计量和预算保持不变，下一份有效读数重新建立基线。

```sh
go test -race -count=3 -mod=readonly -run '^Test(ManagerNeedsCurrentRelayCheck|StaleRelayCannotAuthorize|RelayCheck|RelayUsageNeedsCurrentCheck|CycleRollbackBeforeDelivery)' ./internal/manager ./internal/runner ./internal/storage ./pkg/protocol/derp
node --test web/tests/derp.test.mjs
```

另用面板的 `TestBrowserLocalFull` 核对同一页面内的及时报告、旧心跳与过期检查。失联和检查异常不可混用，后两类站点均不能发起动作。真实控制通道与实地站点另验。

## 私有中继和首次入网

按 [ADR-0086](adr/0086-derp-product-boundary.md)、[ADR-0087](adr/0087-local-auth-key.md)、[ADR-0088](adr/0088-shared-relay-identity.md) 核对 D06、D10、T26、T40、T52、T53、T76、T80。内网收发与原生公用 DERP、自动选路和发布 Map 分开验收。参见[本机收发和管理通道验收记录](../test/phase4/PRIVATE-RELAY-LOCAL.md)及[实网转发、审批和未确认回退记录](../test/phase4/PRIVATE-RELAY-FIELD.md)。

```sh
go test -race -mod=readonly -count=1 ./internal/joinkey ./internal/derpipc ./internal/manager ./internal/runner ./internal/server ./pkg/protocol/derp
cd integrations/tsnetserver
go test -race -mod=readonly -count=1 -tags ts_omit_logtail ./...
go test -race -mod=readonly -count=1 -tags ts_omit_logtail,observer_container ./cmd/tailnet-observer
go test -race -mod=readonly -count=100 -tags ts_omit_logtail -run '^TestBrowserEnrollment(IsSingleUse|DeadlineBoundary)$' ./derpservice
go test -race -mod=readonly -count=1 -tags ts_omit_logtail,integration,observer_derp_lab -timeout=180s -run '^Test(PrivateRelayOverLocalTailnet|LocalEnrollmentOverPrivateControl)$' ./derpservice
```

- Linux 运行完整命令。普通测试用独立持久目录和进程内时钟验证审批、丢回执、重启和 5 分钟恢复。Windows 跑可用的内存用例与三节点回环验证，不把 Linux 交叉编译计为执行通过。
- 三节点测试使用固定证书的本机引导中继、内存节点与回环测试控制面。生产代码拒绝这个测试控制域。测试只对精确的临时回环控制地址提供适配。验证本机身份、源地址和公钥、两个不同客户端的双向合成帧、计数和独立管理签名。禁止使用真实入网密钥。
- [部署验收](zh-CN/PRIVATE-DERP.md)另查受限 UID、卷归属、无公网端口、两端实际入网和管理恢复。未执行的步骤保持待验，不能把模拟的数据写进现网监控。密钥入口需覆盖过期会话、已有身份、取消、错误类型、敏感字段清理和设备待批准。
- 单节点模式必须独立验证网页交付与设备入网。只接受官方 HTTPS 授权地址，首次登录失败不能覆盖已有身份。对端、设备、应用签名或回执类型不符时拒绝拉取。核对停止的是转发监听，关闭监听后仍能通过同一设备交付管理回执。另做试用未确认时本机恢复的实测。
- 使用 Docker Compose 展开[默认组合](../deploy/docker/compose.yml)、独立模式和远端模式。校验 Manager、Runner 没有额外网络，接收端、同机中继和管理桥仅挂载只读本机接口目录，远端单节点 Runner 没有 VPN 状态。切换回独立组合时使用独立检查，不能把不相符的配置判为通过。
- Linux CI 在两个架构的程序与 SBOM 核验完成后运行[断网职责隔离检查](../test/phase4/roles.sh)。用同一临时容器中的四个不同 UID 运行真实的三项中继程序与面板接口测试。只允许面板提议，审批必须来自 Manager。没有本机 VPN 时，预检必须明确失败且无监听地址。这项检查不使用登录凭据，也不能代替跨容器和跨主机验证。

## Android Full 独立预览

依据 T26、T29、T40、T55、T56、T67、AT28 和 [ADR-0083](adr/0083-android-full-parity.md) 执行[独立应用验收](ANDROID-FULL.md)。
在 `integrations/tsnetserver` 下运行 `go test -race -count=1 ./androidfull`，核对路由、被动样本、旧隧道句柄、目标身份和换账号隔离。
按 [ADR-0123](adr/0123-android-discovery-recovery.md) 另跑根目录 `go test ./internal/receivers ./internal/windowsfull` 和集成模块 `go test -race ./androidfull ./internal/enroll`，核对只向当前网络中的有限候选匿名验证、离线地址冲突、切网与选择失效、退出时拨号回收、限流、旧授权和待批申请的不同重连期限。实机另测强停后手动重开、后台长时断报、真实解除授权及设备重启。
`TestFullAndroidPrivateReceiver` 在内存网络中区分匿名证明、审批、注册和批次。让第一次上传返回 503，比较重发内容摘要，再核对入库版本和撤销。按 [ADR-0084](adr/0084-android-collector-rejection.md) 检查终止拒绝后停采，用户重新申请须产生独立授权和队列，VPN 保持运行。
APK 另验 ARM64、包名、许可、签名、系统 VPN 授权及重启。真机登录、路由和流量须独立验收，禁止用源代码测试或系统授权结果代替。
在同一集成模块用构建生成的 `-modfile` 和 `-tags=observer_full,ts_omit_logtail` 重跑竞态测试，并单独运行
`go test -count=1 -mod=readonly -modfile=<暂存目录>/full.mod -tags=observer_full,ts_omit_logtail -run '^TestObserverEchoTuple$' tailscale.com/wgengine`。
检查旧版与新版的写入版本、系统、固定修订不能混用。覆盖升级和回退须核对同一证书、递增安装序号以及实际保留的身份与偏好。

按 [ADR-0085](adr/0085-android-login-followup.md)，在同一集成模块核验登录跟进和健康检查定时器。将 `$mod` 设为本次实际暂存模块 `full.mod` 的绝对路径。最后一项使用一次性回环 HTTPS 服务，实际等待约一分钟，确认发生超时时更换底层连接并保留同一申请。

```powershell
go test -race -count=3 -mod=readonly "-modfile=$mod" '-tags=observer_full,ts_omit_logtail' -run '^TestObserver(Login|TrackerStartup)' tailscale.com/control/controlclient tailscale.com/health
if ($LASTEXITCODE) { throw 'login follow-up test failed' }
go test -race -count=3 -mod=readonly "-modfile=$mod" '-tags=observer_full,ts_omit_logtail' -run '^Test(Login|ConsentLogin)' ./androidfull
if ($LASTEXITCODE) { throw 'login handoff test failed' }
go test -race -count=1 -timeout=180s -mod=readonly "-modfile=$mod" '-tags=integration,observer_full,ts_omit_logtail' -run '^TestObserverFollowupHTTP2$' tailscale.com/control/controlclient
if ($LASTEXITCODE) { throw 'HTTP/2 login integration test failed' }
```

核对响应头和正文停滞、用户迟批、明确拒绝、限流、取消与新申请替换。验收时要分别确认浏览器结果、核心身份、系统隧道和上报回执。

敏感设置在内存 LocalAPI 中测试。将 `<暂存目录>` 换成本次构建输出对应的核心目录，在 `integrations/tsnetserver` 运行
`go test -race -mod=readonly -modfile=<暂存目录>/full.mod -tags=integration,ts_omit_logtail,observer_full -shuffle=on -count=4 -run '^TestAndroidLocalAPI' ./androidfull`。
用合成身份逐项写入并读回偏好，检查账号之间不串用设置、没有共享权限时拒绝、移除共享后不可访问。此过程不连接控制面，不更改主机路由。

用 JDK 17 在仓库根目录单独验证开机和更新时的恢复条件及登录提示。编译正式的广播接收器、登录文案、[JVM 测试替身](../test/android/resume/ConnectionPolicyTest.java)、[登录提示用例](../test/android/login/LoginUiTest.java)和[回执间隔时钟用例](../test/android/receipt/ReceiptGapTest.java)。这些测试代码不得加入 APK。

```powershell
$sources = (Get-ChildItem test/android/resume -Recurse -File -Filter '*.java').FullName
$app = 'android/full/src/org/tailnetobserver/full'
javac -encoding UTF-8 '-J-Duser.language=en' -Xlint:all -Werror -d build/android-resume-tests "$app/ConnectionPolicy.java" "$app/LoginUi.java" "$app/ReceiptGap.java" test/android/login/LoginUiTest.java test/android/receipt/ReceiptGapTest.java @sources
if ($LASTEXITCODE) { throw 'compile resume test' }
java -cp build/android-resume-tests org.tailnetobserver.full.ConnectionPolicyTest
if ($LASTEXITCODE) { throw 'resume test failed' }
java -cp build/android-resume-tests org.tailnetobserver.full.LoginUiTest
if ($LASTEXITCODE) { throw 'login UI test failed' }
java -cp build/android-resume-tests org.tailnetobserver.full.ReceiptGapTest
if ($LASTEXITCODE) { throw 'local receipt clock test failed' }
```

测试覆盖主动断开、关闭自动恢复、已有 VPN、授权失效和后台服务启动被拒。[本机 R09](adr/0104-android-receipt-gap.md) 另测时钟偏差、真正的休眠时间差、只有界面暂停、后台之前已经停报、多批回执、刚唤醒时晚到一条、采集重启和到期清空。Android 设备是否实际投递广播、是否允许常驻仍需在授权测试机上验证。实测范围见 [24f 验收记录](../test/android/FULL-24F.md)。

## 客户端版本与中继名称

依据 [ADR-0080](adr/0080-observer-versions.md)、[ADR-0081](adr/0081-observed-relays.md) 核对 T11、T26、T30、T37、T40、T67。

- `TestReportingChangeThroughPrivateACK` 检查回执晚于更新采样时的隔离。用 `TestFullPrivateEndToEnd` 在方案 A、C 覆盖版本、旧读端、采集器隔离、历史乱序、重复、拒绝写入、当时与当前的服务器名不同。核对同机采集器、过期上报和没有回执的界面。
- 在两套已应用补丁的固定源码中运行 `go test -race -count=1 -tags=ts_omit_logtail,observer_full -run '^TestObserver' ./wgengine/magicsock ./ipn/localapi ./derp/derphttp github.com/tailscale/wireguard-go/device`。本机 TLS 测试需选中同一区域的第二台服务器。另测队列写入失败、首次写入晚于换区、并发切换、证据过期和同一地址的中继身份变化。
- 桌面和网页分别运行构建、单元测试及浏览器验收。用不同名称核对概览、设备、对端、时间格、拓扑、历史和版本。旧内核只显示有证据的路径类别。实网另核对两个不同中继和直连的切换，不能以首选区域或模拟数据代替。

## 同一流量区间的测量活动

按 [ADR-0095](adr/0095-probe-window.md) 运行 `go test -race ./internal/history ./internal/storage ./internal/server` 和 `web` 下的 `npm test`。正反例包括前开后闭的纳秒边界、同一上报重放、接收端、截断、会话和时钟变化、缺帧、计数重置及来源撤销。浏览器验收需核对同一设备的不同采集器，小时统计和最新区间分别展示，只为拥有证据的行标记该区间。收发总量不能随探测计数改变。

## 私有中继超时对照

[ADR-0097](adr/0097-paired-site-timeouts.md) 对应 T10、T46、T50、T79、AT22、AT31 和 R11。以 `web/tests/relay-survey.test.mjs` 和 `web/tests/browser/local-full.spec.mjs` 的合成记录对照首轮前、首轮核验、阶段不同、无重叠、低于时钟精度、取消与部分成功。两端的候选顺序可相反。只有同一候选的双端同类超时才给线索。手工记录不能下发任务、进入服务端队列、修改中继状态或推断业务丢包。真实两地验收须另行核对设备、时间和网络路径。

## Full 已有网络检查

按 [ADR-0096](adr/0096-cached-network-check.md) 对应 T8、T40、T65、T74、AT07、AT31。

1. 在 Linux Full 与 Windows Full 固定源码中运行 `TestObserverNetwork` 系列。对照仅有 HTTPS / ICMP、仅有 IPv6、未知映射、无回应与双栈结果，核对只读路径不主动调用 Netcheck，投影不含端点、区域名或发现原始数据。
2. `go test -race ./internal/full` 检查仅本机概览发送选择头、严格字段、旧版响应、错误身份、取消、到期前一纳秒和恰好过期。Windows 桌面与 Linux 客户端分别复查期间切换账号，后端没有新报告时保留同一身份的已有计数。
3. 在桌面宽屏和窄屏核对时间、响应区域数、映射证据、缺失项与失去权限后的清空。实网需分开对照 DNS、UDP 和两种外部地址族，记录本机现有报告的时间和覆盖范围。不可用交叉编译或合成报告代替实际丢弃 UDP 或切换网络的 AT07 验收。

### Windows 连接变化线索

根据 [ADR-0098](adr/0098-local-underlay-evidence.md) 复核 T8、T10、T11、T74、AT04 和 AT07。

- 在 `desktop` 运行 `go test -race -count=3 -run 'TestUnderlay' ./...`。两次 IPv6 直连取样和两次替代路径取样须有各自的实际发送增长，不能用跨切换区间替代。检查代变化、账号切换、计数回退、空闲、时钟、私有策略、日志缺失和过期会清空线索。
- 在 `desktop/frontend` 核对 `tests/underlay.test.mjs` 与浏览器测试。直连全超时也要有双栈 STUN 未见回应和中继对照。分别取消选路样本、对端绑定、已有检查和可用的替代证据，确认不会沿用其他设备的结果。切页与刷新不得调用控制接口。
- 实机回放需独立记录两种地址族的底层可达性、实际发送和策略，再对照本地时序。正常双栈择路、人工指定中继以及仅有离线信号均不能推定为线路故障。

## 接收端 SQLite 空间保护

依据 [ADR-0100](adr/0100-history-expiry.md) 和 [ADR-0101](adr/0101-server-storage-pressure.md) 对应 T60、T64、AT14、AT26。在根模块运行 `go test -race -run 'TestDisk|TestFrameExpiry|TestRelayExpiry' ./internal/storage`。使用临时数据库合成分批回收与外键删除、额度保留、长读钉住 WAL、SQLite 页上限拒写、重试去重及连接池重建。不得用真实服务器或填满宿主磁盘替代故障注入。回写完成后应核对待回写量归零，不能强制要求 WAL 文件立即缩小。另运行 `TestBrowserPreferences` 核对私网管理员、只读账号、语言和小屏显示。

[并发短测与在线恢复](../test/phase5/RECEIVER-STORAGE.md)使用 `integration,resourcelab` 专用标签，正常测试保留错误注入与独立文件恢复。Linux 接收端模块运行 `go test -race -tags=ts_omit_logtail -run '^TestHistory(Backup|Publish)' .`，使用非特权用户验证目录、文件权限、硬链接、待切换状态和发布时抢占。受限账号拒绝路径与成功路径分别留档。

## 双端私有中继对照

[ADR-0099](adr/0099-windows-private-survey.md) 延续 T79、AT31 的本机授权边界。运行根模块 `go test -race ./internal/relaysurvey ./internal/windowsfull`、Windows Full 的带标签代理测试、桌面 Go 与两套前端测试。使用合成记录分别覆盖同平台与跨平台匹配、颠倒站点、换码、缺少样本、无重叠和同阶段超时。确认退出页面或撤权后不再发送请求，通用诊断无原始样本和对照码。真实管道和内存协议不替代真实系统隧道。

现场须由获准的两台 Full 按[对照步骤](zh-CN/PRIVATE-DERP.md#在两台-full-上对比私有中继)对同一批已部署的站点测量，另测同目标冷却与本机禁测。核对被测站点、阶段和实际核实轮次。禁止为重跑而绕过预算或改系统时间。缺一端不出双端收益，超时不记成业务丢包。

## Full 单对端体检

依据 [ADR-0094](adr/0094-local-packet-check.md)，分开验收本机授权、合成证据与真实故障。禁止通过更改生产 MTU、VPN 或系统解析器制造故障。操作条件见[运行说明](PRIVATE-RUNTIME.md#本机单次体检)。

1. 根模块执行 `go test -race ./internal/linkcheck ./internal/lite`，Windows 增加 `./internal/windowsfull`。检查有效窗口、路径和身份变动、取消、空样本、共享额度、选择消息截断、跨模式复用与 DNS 单独授权。
2. 在 `integrations/tsnetserver` 执行 `go test -race -tags=ts_omit_logtail . ./internal/relayprobe ./cmd/tailnet-observer`。Windows 再以 `-tags=ts_omit_logtail,observer_windows_full` 测试当前包。Windows 匿名管道、模拟回显和临时加密配置不能替代跨设备检查。
3. Windows 的 `desktop` 运行 `go test -race ./...`，在 `desktop/frontend` 运行 `npm test`、`npm run build` 和 `npm run test:browser`。用合成桥接数据确认刷新和选择不发包，只有本机确认才运行，终止后不重放，不导出体检内容。
4. 独立实验网进行 OS 回显、限制 ICMP、模拟分片故障和解析器异常的正反向对照。记录已授权方法、时间和覆盖率。只有执行过的平台和故障类型可计入 AT07，交叉编译和模拟结果单列。

## Full 被动连接质量

按 [ADR-0075](adr/0075-passive-link-quality.md) 核对 D04、T11、T37、T40、T77、AT06。所有离线用例只使用临时状态和合成样本。

- 执行根模块测试，重点看 `internal/full` 的旧版协商，`internal/lite` 的当前和过期回执，`internal/storage` 的 v4 迁移与失败恢复，`internal/history` 的加权、缺失和抖动分段，以及 `internal/server` 在方案 A、C 下的补传去重。
- Linux 断网容器的 [双端收发测试](../test/phase3a/testdata/transport_test.go) 在 `read` 和 `blocked` 模式中通过只读 LocalAPI 比较传输首尾，验证已结算的接收位置确实增加，缺口计数不回退。经过中继时允许没有首选路径心跳。
- 按 [上游重放步骤](UPSTREAM.md) 构建两套 Full。原生测试包含 `TestObserverChannelDelivery`，使用内存隧道实际收发。漏交 1 个包，第 63 个后续包仍不能产生缺口，累计 100 个位置结算 1 个缺口。另验换代、大跳变、乱序恢复、首选心跳过滤和并发读写。检查最终守护进程依赖、补丁摘要及第三方声明。
- 在 `desktop/frontend`、`web` 运行前端单元测试、构建和浏览器验收。检查未开采集也能看本机样本，清空后的区间不复用旧值，主动探测仍需确认，主动超时与入站估算分别展示。运行 `python3 -I -B test/phase3a/passive_client_test.py` 核对 Linux 展示逻辑，GTK 实机另测。
- 实网验收时先备份升级接收端，再更新两端 Full 和采集器。在可控测试链路分别记录有流量、空闲、单方向缺口、乱序、直连切换和中继。核对设备、方向与采样边界相同后比较分子分母。不得将内存用例、主动探测结果或业务层重传当作实网入站估算验收。

## 同机采集、重新绑定和镜像交付

按 [ADR-0072](adr/0072-local-collection-and-rebind.md) 验证 D04、D06、T11、T35、T40、T65、T68、T73、T75、T76 与 AT01、AT13、AT24。

- 根模块运行 `go test -race ./...`。核对本机采集在未授权、重复启用、身份漂移、并发撤销和存储出错时的结果。验证拒绝网络自注册、模式不符与旧凭据。检查业务、监控专用和混合方向，缺失区间、计数溢出、成功重传与计数过期。
- 面板浏览器的 `TestBrowserHostCollector` 覆盖管理员、撤销、用途统计和缺失计数。另核对切换接收端的申请、应用和回退命令按步骤分开显示与下载。使用合成状态，不向现网发起上报。
- Linux 以专用普通用户运行下节两套竞态检查。Windows 在 `integrations/tsnetserver` 中分别使用 `ts_omit_logtail`、`ts_omit_logtail,observer_windows_full` 构建并执行 `TestReceiver` 前缀用例，另在 Full 检查 `TestDesktopReceiverRegistrationBarrier`。验证新凭据、独立队列、原读取端、运行锁、申请待批、注册失败、选择记录损坏、切回和跨网络拒绝。真实接收端切换需另行记录原目标历史、新目标连续首报与旧目标恢复后的队列去向。
- 执行 `node --test scripts/ci/*.test.mjs`，检查拒绝不匹配的仓库、分支、回执、摘要、同名标签和不安全的 Compose 权限，并模拟部分上传后重试。按 [Docker 指南](../deploy/docker/README.md)区分本机程序和配置校验、CI 内 OCI 构建、GHCR 推送回读及实际入网验收。

## 原生 Server 与 Full 合装

按 [ADR-0071](adr/0071-server-full-install.md) 验证 D02、D06、T18、T22、T40、T42、T73、AT01、AT12、AT24。

- 分别构建并校验 [amd64 和 ARM64 私有套件](SYSTEMD.md)，确认只有 amd64 携带固定版本的内层 Full 包。验证缺少 Full 时拒绝打包、归档成员与模式、摘要和架构，检查脚本语法。
- 运行 `internal/server` 的私网授权和公网拒绝用例。浏览器 `TestBrowserLocalFull` 使用真实账号存储和模拟安装器，覆盖无本机授权、手工复制与下载、取消、提交、轮询、双语和窄屏。不得把模拟回执当作系统安装结果。
- 仅在一次性、无网卡、无业务盘的 systemd 客机中运行[离线验收脚本](../test/phase3a/server-full-guest.sh)。每个场景从空白系统启动。要求仅回环、TUN、GNU coreutils、setpriv、Python 3、systemd、dbus 和解压工具。测试镜像在 `/run/observer-disposable-lab` 写入 root 所有的 `offline-v1` 标识，放入 root 私有的 `/bundle` 解压目录。在构建面板后，从 `integrations/tsnetserver` 模块用 Linux amd64、CGO 禁用、`go test -c -tags=integration,ts_omit_logtail,observer_web,observer_setup_lab` 生成客机专用的 `/setup.test`。严禁在现网运行此脚本或为现网创建标识。
- `joint` 验证默认合装、历史冲突、未启用状态及单独启动 Full 到等待登录。`host` 核对已有 Full 的进程不被替换。`web` 从仅装 Server 开始，验证一次性授权、错误编号、并发只领取一次和重复安装拒绝。`revoked` 验证受理前撤销。`conflict` 和 `tamper` 分别在授权后新增旧状态和破坏暂存包，均须拒绝写入 Full。测试进程在保留接收端单元权限约束的独立测试单元中运行。不访问生产身份或真实登录页面。
- 实网另行核验同一账号与设备、宿主地址、读取端配对和上报。独立实例切换前后各自核对授权与历史，不能用断网结果代替。

## Linux 接收端复用与切换

按 [PRD](../PRD.md) D06、T35、T39、T40、T54、T73、T75、AT01、AT13、AT24、A06 和 [ADR-0070](adr/0070-host-server.md) 验证[两种接收端模式](SERVER-MODES.md)。常规检查不接入真实 Tailnet。先构建 Web 资源，再在 `integrations/tsnetserver` 模块以专用非 root 身份运行以下命令。Linux 才执行文件权限、网卡适配器、配对和运行目录切换用例。

```sh
go test -race -count=1 -tags=ts_omit_logtail ./...
go test -race -count=1 -tags=ts_omit_logtail,observer_web ./...
go vet -tags=ts_omit_logtail,observer_web ./...
```

- 新目录同时测试有无宿主，已有目录验证不静默换身份。覆盖身份变化、未知网络、错误地址、共享节点、未配对、并发切换、取消、读写失败、启动失败恢复、隔离数据库和重启。缺失网络 ID 时必须有可信读取端证据，明确冲突必须拒绝。
- `internal/server` 和 `web` 检查两个采集器观测同一个宿主时只按稳定节点 ID 合并。业务统计排除混合链路。面板显示当前身份和操作指引，网页改上报周期不能顺带切换身份。
- 跨机验收仅允许在授权窗口使用 `integration,observer_host_field,observer_web,ts_omit_logtail` 编译两端测试程序。Linux 需有空闲的宿主 Tailnet IPv4 TCP 8080、受保护的临时目录和专用非特权账号。禁止把现网服务状态目录交给测试。Windows 必须单独确认系统 Tailscale 的本机和目标身份、直接路由及稳定网络 ID。不要从未经确认的远端请求生成信任条件。
- 两端约定以竖线连接不带空格和换行的字段，摘要使用 UTF-8 字节的 SHA-256 小写十六进制。Linux 测试进程专用的 `OBSERVER_HOST_READER_PIN` 取「读取端节点 ID、读取端 IPv4」的摘要，`OBSERVER_HOST_FIELD_PIN` 再把「网络 ID、服务节点 ID、服务节点 IPv4」追加到上述原字段后整体取摘要。Windows 测试进程的 `OBSERVER_HOST_FIELD_TARGET` 用「服务节点 IPv4、服务节点 ID」原字段。不要将实际值、配对材料或状态文件加入仓库、命令回执和日志。
- 先运行 Linux `-test.run=^TestHostFieldServer$`，随即在 Windows 运行 `-test.run=^TestHostFieldWindows$`。两边使用 `-test.count=1 -test.timeout=100s`。只对预先核对的 Windows 测试节点提供临时入口。检查双方 PASS、工作目录销毁、端口释放、原服务未受影响。

2026-12-23 的隔离验收在 Linux 上通过 21 项本地用例，并在 Windows 到 Linux 的真实宿主通路验证了方案 A、临时配对、无权访问拒绝、合成上报、重复提交、重启后读取和注入故障恢复。此轮宿主未提供稳定网络 ID，实际用了已验证主读取端的额外证据。独立分支使用合成状态、内存传输及独立数据库。此次未新建真实独立节点、未切换生产实例，未实测宿主 IPv6 或方案 C 证书。

## 多架构与发布页

按 [ADR-0063](adr/0063-container-platforms.md)、[ADR-0086](adr/0086-derp-product-boundary.md) 与 [PRD](../PRD.md) 第 11.3 节、T40、T55–T57、A05 检查[镜像构建](../deploy/docker/README.md)及[发布页草稿](RELEASING.md#如何检查发布页)。
使用 `node --test scripts/ci/*.test.mjs` 覆盖完整清单、部分 Beta、独立 MSI、无签名归档，以及缺架构、重复平台、错装程序、损坏层、容器专用命令缺失、两种产品错装和远端拉取角色越权。合成 OCI 只用于测试检查器。
GitHub CI 在运行器本地构建并回读实际镜像，分别检查 Compose 配置和程序 SBOM。发布前仍要在两种架构的真实主机核对启动、配对、权限、断报恢复和状态持久化，按组件记录证据。

## 统一客户端、私网设置和拓扑

参阅[统一客户端与通信质量回归](../test/phase3/UNIFIED-2026-12-22.md)。
按 [ADR-0056](adr/0056-private-settings-and-client.md) 分别核对全新安装、迁移、打开已有客户端、
私网权限、目标与实际周期、连续流量计数和有效测量分母。保留隔离验证与真实部署的验收边界。

### Windows Full 桌面更新与独立安装

依 [ADR-0065](adr/0065-windows-independent-install.md) 与 [ADR-0119](adr/0119-windows-migration-ownership.md) 核对 [PRD](../PRD.md) T22、T28、T30、T40、T42、T56、AT11、AT12、AT28。
Windows x64 上先编译前端，再按[安装向导说明](../deploy/full/WINDOWS-MIGRATION.md)生成只读预览。

```powershell
go test -race -count=1 ./internal/winsetup ./internal/windowsfull ./scripts/internal/winmsi ./scripts/build-windows-setup
go test -count=1 -tags integration,msisearchfixture ./scripts/internal/winmsi -run '^TestOwner'
go test -race -count=1 -tags integration,observer_setup_ui ./internal/winsetup -args -setup-resource $AbsolutePreviewPath
go -C desktop test -race -count=3 -tags integration,observer_setup_ui,desktoplab -run '^Test(Tray|WithoutTray)' .
go -C desktop test -race -count=100 -run '^Test(DriveCloseDuringConnect|DriveAcceptKeepsFailures|ShareStopsOnAccountOrVPNChange|DriveConcurrentStop)$' .
```

- 安装资源以数据文件方式载入。核对高对比度、焦点、取消、转换前确认与只读日志。模拟不同账号和设备名，检查刷新、退出登录、侧栏折叠与诊断导出。
- 用已签发的旧客户端副本核对文件占用、托盘正常退出、同用户重新打开、归档、损坏、占用和发布失败回退。检查其他会话及交互弹窗保持不动。共享管道取消测试不得创建外网监听。
- 对退出中的桌面分开核实主窗口响应、托盘、主进程和两个程序文件的独占访问。覆盖托盘先于主窗口出现、窗口迟到、仅有主窗口、托盘消失后新增对话框、进程未结束与文件延迟释放。确保重试重新核验，查看诊断不会自动重试。隐藏窗口测试只操作测试子进程。退出过程与现场上报分别记录。
- Windows CI 的 `setup` 和 `desktop` 组要求这些检查逐项通过。桌面组通过 `clientcontract` 加载托盘测试，只创建测试窗口，不注册真实图标。用真实旧版验证时，另测一次托盘丢失后隐藏窗口、从同一账号再次启动能否唤回原窗口。检查退出后临时 WebView2 目录是否仍有延迟写入。
- 按 [ADR-0079](adr/0079-windows-desktop-wakeup.md) 在普通 Windows 用户会话中运行 `TestDesktopWake*` 和 `TestDesktopProcess*`。接收端暂停处理时，两个二次启动进程应在恢复处理前退出。并发启动只允许一个主实例，验证通知合并、取消、再次启动和旧锁冲突。用三个同路径测试进程核对 MON15 及数量、等待后只识别原来的存活者、同路径新进程不得继承关闭请求。诊断不发送窗口消息，不记录路径、账号或进程号。会话 0 或提升权限的测试环境须验证拒绝分支，不能替代普通用户会话的对照。
- 合成安装表、原生条件计算、模拟事务和真实原版的只读登记检查各自记录。签发后应从最终文件复核安装资源、桌面清单和内嵌维护 MSI。维护 MSI 不单独分发。
- Windows Installer 空闲时可运行 `go test -count=1 -tags integration,observer_empty_msi ./internal/winsetup -run '^TestOwnershipEmptyTransactionHandles$'`，交替回滚、提交四个空事务，核对事务句柄和所有者事件分别释放。该测试不安装产品。
- 在合成场景核对「仅迁移」、本次确认、无关旧记录、取消、失去事务所有权和提交回执丢失。只有已收到回滚成功回执且原服务配置相符时才能补启动。核对有冲突进程、服务被改、正在启动和启动失败时不会重复启动。
- 模拟两项待重启队列缺失、空值、待处理文件、类型或长度异常、访问被拒与上下文取消。只查值的类型和长度。确认 OWN12、OWN13 会阻止新的交接，回退和恢复仍能执行。实机记录重启前后状态，不能清除系统标记来通过检查。
- **真实验收**只在授权的可恢复目标上进行。分别记录空机安装、原版 1.106.6 直接 MSI 与 1.104.7 EXE 捆绑来源的保留身份迁移、未确认回退、首次确认后自动转独立、已确认迁移的主动转换、故障回滚、重启、登录自启、RDP、收发与系统卸载。核对不同服务或账号不会被接管，原版注册及启动项无冲突。只读检查和隔离结果不得代替该项。

### 全网概览与桌面外观

依 [ADR-0058](adr/0058-overview-and-local-ui.md) 和 PRD T11、T18、T28、T37、T40、T67 核对以下行为。

按 [ADR-0061](adr/0061-windows-connections-and-sharing.md) 核对 Windows Full 本机收发。用同一身份连续采样，分别重放仅发、仅收、多路径、已确认零增量与缺失计数。
核对列表、合计和展开明细的方向、实际秒数和发包数 / 收包数，筛选不改变合计。用 131 个合成对端检查 128 行上限以外的计数只汇总一次，额外短名不进入桌面。
重置、过期、身份变化和超出安全整数范围的值不得计为零或跨区间累加。未配置采集时仍可查看，导出不得包含对端明细或原始计数。

按 [ADR-0069](adr/0069-private-event-evidence.md) 核对选路和探测事件。根目录运行 `go test -race -count=1 ./internal/ingest ./internal/storage ./internal/server`。检查同名、同向重传、首次选路、已发送超时、隔离帧、查询窗口边缘、截断、篡改的证据与查询期间授权撤销。未登录、来源不符和公网入口均不得返回事件。
在下面两套界面测试中检查过滤结果、同名设备重排后键盘定位、无效记录消失、双向隔离、撤销后刷新、窄屏、中英文和深浅主题。客户端展示与服务端查询不应触发主动测量。授权变更、数据缺口和事件缺失均不得判定为业务中断。

按 [ADR-0068](adr/0068-paired-focus-and-quality.md) 核对双对端测量。根目录运行 `go test -race -count=1 -run '^Test(PairedEcho|Echo|Monitor)' ./internal/lite ./internal/windowsfull`。
在 Windows 的 `integrations/tsnetserver` 运行 `go test -race -count=1 -tags=ts_omit_logtail,observer_windows_full -run '^TestDesktop(Echo|PairedEcho)' .`，在 `desktop` 运行 `go test -race -count=1 -run '^TestDesktopPairedEcho' .`。
使用模拟时钟、临时预算库和私有管道，分别核对追加授权、取消、采集进程重启、两台设备共享预算、被动回退和不同目标的独立入库。保留旧协议的单目标限制，不得用两台设备合并后的统计替代逐方向核对。
在下面两套界面测试中复查无样本、超时、混合路径、无效结果、窄屏和键盘时间选择。真实 ICMP 发送和生产升级另行记录。

- 在 `web` 运行 `npm run build`、`npm test` 和 `npm run test:browser`。使用独立浏览器与回环 SQLite 实例。检查私网首页不显示采集视角、单机选择不改变全网计数、切回首页时的并发请求、同向冲突、失联和过期。公网只读页不得取得全网数据。
- CI 将首页、偏好、本机 Full 和宿主采集分到 `dashboard` 组，告警权限与持久化确认单独运行 `alertbrowser` 组。两个步骤都开启竞态检测，五个用例缺少任一通过回执都视为失败。按 T40 只报告失败用例和可识别的第一个阶段。首次导航到合成站点超时或被拒绝、页面断言失败、浏览器单项超时和进程超时分别记录。导航超时不能证明应用已收到请求。未识别的消息不回显原文。
- 在 `desktop/frontend` 运行 `npm run build`、`npm test` 和 `npx --no-install playwright test`。在 `desktop` 分别运行 `go test -race -count=1 -tags=integration,observer_setup_ui,desktoplab .` 与 `go test -count=1 -tags=desktop,production,ts_omit_logtail,integration,wailslab -run TestWailsLocalBinding .`。前者使用本机合成窗口与内存复制接收器，后者只读核对本机服务与真实 WebView2 的字段边界和图标加载。按 [ADR-0067](adr/0067-inline-device-directory.md) 另开测试进程运行下文的 `TestWailsInlineDirectory`。它在屏幕外将合成数据绑定到测试进程自己的窗口，检查子控件层级、首屏滚动到最后一台、折叠侧栏、切页销毁和清单仍可见时直接退出。另行确认后台窗口无法通过前台核验。重复测试需每轮单独启动进程，覆盖初次创建和关闭。
- 若更改 `web/public/observer.svg`，先安装 `web` 的锁定依赖和测试浏览器，在根目录运行 `node web/icons.mjs`、`go test ./internal/branding`。同步提交生成的 ICO 和校验文件。图形入口打包时会核验生产前端的 SVG 及桌面和安装器两份 PE 资源中 16 至 256 像素的图标。
- 在已验签的 21h、22b、22d、22e、23a、23b、23c 和 23d 成品上分别运行 `TestPriorDesktopInventory`，指定 `-previous-desktop-version`、`-delivery`、`-delivery-pub` 和 `-customer-setup`。使用构建标签 `integration,observer_setup_release,observer_previous_desktop`。该用例核对签名、成品和完整桌面清单。另在仓库根运行 `go test -race -count=1 -run '^TestDesktop(Exchange|Release)' ./internal/windowsfull ./internal/winsetup`，核对混装拒绝、已有备份保护和目录换入中断恢复。不得在生产安装目录制作故障。
- 按 [ADR-0064](adr/0064-windows-desktop-pages.md) 核对八个独立页面。常规窗口、最小窗口和窄视口均只挂载当前页，只有帮助显示退出和判读说明。切换页面不得触发控制调用。轮询需保留焦点、搜索和展开项。检查无权限时不提供操作、无有效快照时不显示旧设备状态。

### Windows 上游客户端能力评估

复核 [ADR-0059](adr/0059-windows-client-extensions.md) 的接口评估时，在 `desktop` 执行
`go test -race -count=3 -mod=readonly '-tags=integration,clientcontract' -run '^TestWindowsClientContracts$' .`。
[接口测试](../desktop/client_extensions_windows_test.go)用内存传输替代本机服务，检查固定版本上游库的 Taildrop、共享列表、账号切换、拒绝访问和 SSH 平台限制。
不使用真实守护进程、用户文件、凭据或网络。通过这些测试不能据此宣布客户端功能可用。

### Windows Full 首次查找接收端

按 [ADR-0118](adr/0118-windows-receiver-discovery.md)、D06、T40、T54、T56、AT23、AT24 复核。仅用户主动选择接入时允许匿名核验。

- 在根模块运行 `go test -race -run Receiver ./internal/windowsfull`。核对短名、标签、地址歧义、不同本机及网络、单次私有请求和截断响应。
- 在 `integrations/tsnetserver` 运行 `go test -race -tags=ts_omit_logtail,observer_windows_full -run 'Receiver|Desktop' .`。检查未配置时不写盘、已配置时不联系其他接收端、并发上限、错误身份和申请流程。
- 在 `desktop` 运行 `go test -race -tags=integration,observer_setup_ui -run 'Receiver|SearchableChoice' .`。核对唯一响应预选、多个响应不预选、搜索后重选、手动配置、取消、账号变化和旧客户端错误。前端测试检查首页、监控页和安装向导三个入口。
- 实网仅在明确核对本机和指定接收端后选择运行。在 `integrations/tsnetserver` 中将同一网络、本机节点、目标节点及直接分配的 IPv4 按 `windowsfull.ReceiverPin` 生成的 32 字节结果以十六进制放入本次进程的 `OBSERVER_RECEIVER_FIELD_PIN`。运行 `go test -count=1 -tags=integration,observer_receiver_field,ts_omit_logtail,observer_windows_full -run '^TestDesktopReceiverField$' .`。只核验这一个候选的匿名响应。该结果不代表注册、审批或上报通过，不在测试记录中保存设备标识或地址。

- 25f 升级验收须从已验签的 25e 提取十个桌面文件，分别复核当前目录和归档，检查替换后新清单与归档旧清单、失败回退、重复检查、缺失和混版拒绝。桌面更新使用独立目录，不接入现网采集配置。另验已配置时不查找，未配置时匿名查找不提交申请。隔离验收不能代替真实 VPN 切换或生产注册。

### Windows 连接与本机操作回归

按 [ADR-0061](adr/0061-windows-connections-and-sharing.md)、PRD 第 7.4 节及 T2、T9、T11、T37、T40、T56、T67、AT06，依次复核以下项目。使用仓库指定 Go 版本，切到相应模块运行。

- 在根模块运行 `go test -race -count=1 ./internal/lite ./internal/windowsfull ./internal/winsetup ./scripts/build-windows-setup`。拒绝预览未通过合并校验的结果。检查管道事件长度、枚举、时间范围、非法值、旧版协商和版本变更。探测不可用、取消不计丢包。收到的回包才允许出现 RTT。
- 在 `integrations/tsnetserver` 运行 `go test -race -count=1 -tags=ts_omit_logtail,observer_windows_full -run "Desktop|Echo" .`，另用 Windows 固定模块复核，检查状态优先级、取消和探测展示不影响上报队列。该测试不应连接实际账号。
- 在 `desktop/frontend` 执行上节构建与测试。检查同名对端排序、展开和搜索、折叠栏、窄屏、采集切换及隐藏后清空。让 30 秒检查停在回执前，验证焦点、DOM、滚动位置和按钮亮度。导出不能出现短名、文件、测量明细、原始标识或控制版本。
- 在 `desktop` 运行 `go test -race -count=1 -tags=desktop,production,ts_omit_logtail,integration,observer_setup_ui,clientcontract .`。仅使用测试进程的原生窗口、独立文件和当前用户临时命名管道。检查窗口取消、传输中止、保留原文件、硬链接、目录搜索、管道权限、真实上游代理与共享读写、撤权以及换账号的身份隔离。对照结果见[本机验收](../test/phase3c/DESKTOP-CONNECTIONS-2026-12-22.md)。
- 实际账号与文件操作需要单独批准。只准使用自有测试设备、合成文件、专用目录和预设授权。不能用代理对照代替真实双端收发、策略、持续挂载或切换后连通的验收。

## ARM64 BusyBox 离线安装验证

按 [ADR-0135](adr/0135-linux-arm64-busybox.md) 验证 D02、D04、T26、T40、T42 和 T78。以下命令在仓库根目录运行，
每次构建使用新的输出目录。核验直接读取成品 ZIP，检查 4 个静态程序的目标平台、依赖和编译标记，以及补丁指纹、许可、清单顺序和每个文件的 SHA-256。

```sh
go test -race -count=1 ./internal/busyboxfull ./scripts/build-linux-full
go run -mod=readonly ./scripts/build-linux-full -busybox-dir arm64-review
go test -count=1 -mod=readonly '-tags=integration,busybox_kit' -run '^TestBuiltBusyBoxKit$' ./scripts/build-linux-full -args -busybox-dir arm64-review
```

在 Linux 另运行 `go test -count=1 ./cmd/observer-busybox` 检查目录权限、硬链接和命令边界。跨平台仅编译测试程序时单独记录。
在目标机按[离线安装说明](../deploy/full/busybox/README.md)核对整包来源、目录空闲和权限，验证安装入口、核心、命令行与采集器的版本。
复查原进程的启动时间、节点一致性、启动脚本和连接。记录中只保留是否匹配。
离线安装验收不涵盖启动新核心、迁移身份、故障回退或实际采集上报。

## ARM64 BusyBox 管理和恢复

依据 [ADR-0136](adr/0136-linux-busybox-takeover.md) 验证 T18–T22、T26、T40、T42、T54、T66 和 T78。
按 [ADR-0137](adr/0137-busybox-preserve-1064.md) 追加 T30、AT12 的同机保留身份试验。
同一次构建还会生成 `observer-full-linux-arm64-busybox-managed.zip`。上面的成品测试比对内嵌离线包的全部字节、管理程序的 ARM64 静态链接、清单摘要和操作说明。重复构建应使用两个空目录，分别核对两个 ZIP 的 SHA-256。

```sh
go test -race -count=1 -run '^TestBusyBox' ./cmd/observer-migrate ./scripts/build-linux-full
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go vet -tags=integration,busybox_field ./cmd/observer-migrate
```

设备验收使用单独编译的 ARM64 测试程序。先从可信渠道核对本机构建的离线包摘要。仅从该包取出 `SHA256SUMS`，
不得从待验设备反推预期值。编译测试时 Go 通过完整导入路径链接被测包，正式管理程序的 `main.busyBoxManifest` 写法不适用。

```sh
set -eu
out=build/arm64-review
kit="$out/observer-full-linux-arm64-busybox.zip"
set -C
test ! -e "$out/operator.test" && test ! -L "$out/operator.test" || exit 1
test ! -e "$out/verified-inner-manifest" && test ! -L "$out/verified-inner-manifest" || exit 1
unzip -p "$kit" SHA256SUMS > "$out/verified-inner-manifest"
test -s "$out/verified-inner-manifest"
manifest=$(sha256sum "$out/verified-inner-manifest" | awk '{print $1}')
pkg=$(go list -f '{{.ImportPath}}' ./cmd/observer-migrate)
GOOS=linux GOARCH=arm64 GOARM64=v8.0 CGO_ENABLED=0 go test -c -trimpath -buildvcs=false \
  -tags=integration,busybox_field -ldflags="-s -w -X $pkg.busyBoxManifest=$manifest" \
  -o "$out/operator.test" ./cmd/observer-migrate
LC_ALL=C grep -aFq "$manifest" "$out/operator.test"
sha256sum "$out/operator.test"
```

仅在一次性的 Docker 断网容器内运行 `-test.run '^TestBusyBox' -test.parallel=1`。
容器使用只读根、空能力集、禁止提权、仅回环网卡和独立的 `/observer-lab` 内存盘（0700，允许执行，设为 `TMPDIR`）。
旧版 Docker 可能忽略所指定的内存盘权限。必须先在容器内确认挂载类型为 tmpfs、所有者为 root，再将该内存盘根目录设为 0700 并回读确认。
不要修改宿主的任何挂载。核对每个套件的退出码和测试名称，禁止仅按日志末行判断成功。
只读挂入测试程序和离线程序树 `/opt/observer-full`。不得挂入宿主启动目录、状态、套接字、TUN 或网络。缺少隔离条件即失败。
在两次身份核验之间、核心异常退避期间检查状态，不能把未执行的新检查视为成功。
采集回执还需覆盖旧进程、错事务、时间在未来及截断的记录。以上情况都不得计为当前进程的有效回执。

按 [ADR-0138](adr/0138-busybox-collector-socket.md) 复核低权限申请和上报。上述管理测试应覆盖看护暂停、原子交换、恢复旧目录、
重启看护、验证失败和匿名结果解析。另行编译连接交接测试。

```sh
GOOS=linux GOARCH=arm64 GOARM64=v8.0 CGO_ENABLED=0 go test -c -trimpath -buildvcs=false \
  -tags=integration,busybox_field -o "$out/guardtcp.test" ./internal/guardtcp
```

连接测试单独使用一次性断网容器。只读挂入测试程序，不挂入离线程序或宿主设备。仅容器中的父进程保留
`NET_RAW`、`SETUID` 和 `SETGID`。临时内存盘仅允许 root 写入，设为 0711，测试程序为 0755，以便无权限的子进程执行同一个文件。
用 `-test.v -test.parallel=1` 核实回环收发、子进程降权、进程身份、地址和端口约束、异常描述符、取消和回收。
这项测试不包含真实接收端或主机网卡上的业务。

已接管设备需要兼容更新时，使用两份空输出目录和独立核实的**原管理包**，重复运行下面的命令。替换大写占位符。

```sh
go run -mod=readonly ./scripts/build-linux-full -busybox-dir FRESH_NAME \
  -busybox-monitor-from PREVIOUS_MANAGED_ZIP -busybox-monitor-sha256 PREVIOUS_MANAGED_SHA256
```

逐项比对更新包和四个条目。管理程序内应有原离线清单、原管理程序与新采集程序的独立摘要。拒绝不符的包和已有采集记录。
按[设备操作说明](../deploy/full/busybox/BUSYBOX.md)另验匿名检查不会注册、写入凭据或暂停看护。安装前后比对 VPN 进程实例、
节点和两种地址。授权后同时检查服务端连续批次、实际采样时间、序列缺口和本机回执。只有真实重启后才能确认冷启动结果。

记录各中断点的退出状态、重新读盘后的启动决策、双备份、原启动链接是否还原，以及内存状态核心的登录前检查。
对 1.106.4 保留身份路径，使用合成登录档案和模拟服务，检查磁盘上停服前后两份备份不同，Full 只从停服后的副本初始化一次。
确认后修改 Full 的私有状态再回退，原版必须从自己的状态恢复。检查拒绝不匹配的来源、缺失的登录档案和失效的启动证明。
在开始、核对及确认时分别改变 14 项运行信息，检查 42 个分支的回退。另查 7 个停服前拒绝、7 个未确认或恢复证据异常的场景。
在停稳备份、初始化、等待核对、已核对、提交中、恢复中六处分别中断测试子进程，重新读取磁盘记录并核对结果。
用真实的未登录用户态 Full 复核拒绝登录和恢复决策。严禁拿真实身份文件做测试夹具，也不能把模拟身份的成功当成在线迁移成功。
另用接收端和队列用例检查审批、SQLite 入库、重复发送、丢失回执和断报恢复。分别记录通过数和失败项。
退出后核实容器、临时文件和原 VPN。隔离结果不能替代[独立控制台](../deploy/full/busybox/BUSYBOX.md)下的真实迁移、开机、业务和生产上报验收。

## Phase 3A Linux Full 定向回归

依 [ADR-0021](adr/0021-linux-full-telemetry.md) 和 [验证方案](PHASE3A-FULL.md)，分别执行根模块、
独立 Go 模块、上游补丁、Web 与浏览器测试。在根目录运行 `go run -mod=readonly ./scripts/build-linux-full -race`，
再运行 `go test -mod=readonly -count=1 -tags=integration ./scripts/build-linux-full` 核实实际 ZIP。
使用[慢链路分包传输](PHASE3A-FULL.md#慢链路分包传输)时，构建命令增加 `-transfer-dir NAME`，
集成测试命令末尾增加 `-args -full-transfer-dir NAME`。它会验证同一目录中整包的内容、每卷的
长度和原始字节区间、摘要清单及多余文件。省略参数只检查默认整包。
该测试同时核对 [首次安装脚本](../deploy/full/setup.sh) 与归档条目、权限和清单顺序。按 T18、T19、
T22、T30、T42、AT12 验证安装时，只在可丢弃的全新 Linux amd64 客机运行 `prepare`。
先证明默认检查不写入。分别测试已有原版状态、覆盖目录、校验不符、路径链接与参数错误。
全新准备应仅复制清单内文件，保持两个服务未运行、未设自启。独立启动核心后再次尝试准备，
必须保留已有进程和状态。未登录测试仅证明能到达登录前状态，真实入网、迁移和入库需要分别验收。
本次[首次安装记录](../test/phase3a/SETUP-2026-12-21.md)保留了非特权对照启动失败的原因、
修正后的进程权限检查、空配置保护和两轮核心启停结果。

按 [ADR-0057](adr/0057-linux-observer-client.md) 在带 GTK 3、PyGObject 的隔离 Linux 显示会话中，
用普通用户执行 `python3 -I -B test/phase3a/gtk_client_test.py`。该测试以临时用户目录验证托盘启动开关、
同名文件冲突、设备列表、测量选择、权限和取消行为。它使用合成数据替换动作派发，不请求提权或访问真实 VPN。
从安装目录另测普通用户 `tailnet-observer status` 与实际核心的对接。窗口、系统托盘和无桌面入口分别验收。

在 `integrations/tsnetserver` 下运行
`go test -race -mod=readonly -tags=ts_omit_logtail -run '^TestCollectorJoinAndPinnedReadback$' .`，
用内存网络和临时 SQLite 检查首次授权、过期基线、业务与监控分账、重传和撤销后读取。
[本地记录](../test/phase3a/LOCAL-2026-12-14.md)和[隔离 Docker 记录](../test/phase3a/DOCKER-2026-12-14.md)
分别描述合成数据与实机证据。AT01–AT06、AT12、AT14、AT24、AT30
须按对应范围保留实机、对照、迁移和故障记录，继续使用下文第 3 节性能门槛。

### 登录等待阶段的隔离检查

依据 T40、AT12 和 AT33，在 `integrations/tsnetserver` 运行
`go test -race -mod=readonly -tags=ts_omit_logtail -run '^TestApproval' .`。
[模拟状态和时钟](../integrations/tsnetserver/approval_test.go)验证首次读取的时间限制、登录交付、
设备待批、启动、读取失败、取消与脱敏。测试不打开浏览器或申请真实节点。
实网仍须单独确认同一网络、目标身份、实际收发和注销。

### Windows 实网测试时重新打开授权页

依据 T40、AT12、AT33 和 AT35，Windows 上的 Full 恢复、入站重载调用端及迁移对端
使用[同一套授权页检查](../integrations/tsnetserver/attended_approval_windows_test.go)。
默认只打开一次。需要处理误关时，给本轮测试程序传入 `-approval-reopen-dir`，
指向预先建立的独立本地目录。该目录须通过[当前用户独占检查](../integrations/tsnetserver/profile_windows.go)，
与应用配置、节点状态及其他测试轮次分开。子目录即使只继承了当前用户的权限，也不满足要求。
目录本身须由当前用户拥有并显式保护 DACL，仅保留当前用户一条可向子目录和文件继承的允许规则。

在新建节点前可以用同一测试程序离线检查。下例在 `integrations/tsnetserver` 执行，
`$reopenDir` 是本轮专用目录的绝对路径。检查不会打开浏览器、生成节点或修改目录。

```powershell
if ([string]::IsNullOrWhiteSpace($reopenDir)) { throw '请指定本轮重开目录' }
go test -v -count=1 -mod=readonly '-tags=e2e,ts_omit_logtail,migrationpeer' -run '^TestAttendedPagePreflight$' . -args "-approval-reopen-dir=$reopenDir"
if ($LASTEXITCODE) { throw '目录预检未通过' }
```

配置目录时应看到 `approval reopen directory ready`。未传路径时重开功能关闭。
实测还会在等待登录前和打开页面前各检查一次，目录或标记异常时停止。

1. 看到本轮打开页面的提示后，如误关页面，协调程序可在上述目录新建空文件 `reopen-1.signal`。
   再次误关时依次使用 `reopen-2.signal` 和 `reopen-3.signal`。只创建文件，不写入任何内容。
2. 程序仅在仍待登录、当前官方请求与首次请求一致时重新交付。每个文件最多触发一次。
   已存在的旧标记、目录、非空文件或已变化的请求不能触发重开。测试不延长登录时限。
   `accepted=true` 只表示系统接受了打开请求，是否入网仍以客户端状态和身份核对为准。
3. 程序退出后，由创建标记的协调程序核对并回收本轮目录。不要记录登录链接、私钥或凭据。
   [临时节点退出检查](../integrations/tsnetserver/temporary_logout_windows_test.go)分别核对主动注销、
   无地址的待登录状态和关闭结果。自动注销成功不能覆盖主动注销失败。

在 `integrations/tsnetserver` 运行以下模拟测试，不打开真实浏览器。
[手机第九次实测](../test/phase3b/ANDROID-FOREGROUND-2026-12-16.md#第九次入网尝试)
另用临时接收端转交手机登录请求，未实际触发同一页面的二次打开。

```powershell
go test -race -count=3 -mod=readonly '-tags=e2e,ts_omit_logtail,migrationpeer' -run '^Test(AttendedPage.*|TemporaryLogout.*|Approval.*)$' .
```

### Linux 迁移的独立对端

按 T22、T30、T40、T42 和 AT12，先做[断网试用到期检查](../test/phase3a/DEADLINE-2026-12-16.md)，
再按[实网步骤](../test/phase3a/LIVE-2026-12-16.md)另备可恢复主机和测试对端。前者覆盖到期后
自动恢复，后者覆盖原版登录、Full 重新登录、确认重启及主动撤回，两项结果分别核算。
[已登录且未确认的用例](../test/phase3a/UNCONFIRMED-2026-12-20.md)另行区分重启和自然到期。
单测自然到期时要有四轮双向收发。分别在原版迁移前、候选等待确认时、恢复原版后、
下一次定时检查成功后验证。最后一轮还需再次核对原版实例、身份和事务没有重置。
即使每轮都成功，少于四轮时对端仍会判失败。

Windows 对端使用 Go 1.27.5。进入 `integrations/tsnetserver`，先运行不登录的协议、取消和本机管道测试。
取消时要同时检查监听、仅收发了一个字节的连接和未发完的控制命令能否及时结束。

```powershell
go test -race -count=3 -mod=readonly '-tags=e2e,ts_omit_logtail,migrationpeer' -run '^TestMigration(PeerProtocol|RoundCancel|LocalPipe)$' .
```

[实网对端](../integrations/tsnetserver/migration_peer_windows_test.go)只用于已经授权并有人值守的测试。
使用同一组标签单独编译测试程序，生产网络不执行整个 `e2e` 集合。
本地协调程序生成一次性 32 位小写十六进制管道后缀，以 `-migration-pipe` 传入，
只运行 `^TestAttendedMigrationPeer$`，测试超时须大于 65 分钟。由操作人在官方页面批准临时节点。
命名管道仅允许当前用户在本机连接。客机的 IPv4 与稳定 ID 必须来自独立核验的客机控制台，
不以名称代替身份。管道交互仅在内存中进行，不在命令行、日志或回执传递节点信息。

在仓库根目录用 PowerShell 7.3 以上加载[本机协调函数](../test/phase3a/migration-peer.ps1)。
以下各行按阶段分别调用。客机信息从受保护的控制通道传入，只在内存中使用返回的
`$peer.IP`、`$peer.ID`。未核实身份时停止该轮并查明原因，不使用猜测值。

```powershell
. ./test/phase3a/migration-peer.ps1
Invoke-ObserverMigrationPeer -Suffix $suffix -Command STATUS
$peer = Invoke-ObserverMigrationPeer -Suffix $suffix -GuestIP $guestIP -GuestID $guestID
# After the last round or when abandoning the test
Invoke-ObserverMigrationPeer -Suffix $suffix -Command STOP
```

每轮发送一行 `PAIR <IPv4> <稳定ID>`，行尾为 LF。通过在线状态与 WhoIs 后，
返回 `OK <对端IPv4> <对端稳定ID>`。客机须独立核实返回身份。登记有效期为 150 秒，
仅在 Tailnet 内的 TCP 46281 运行一次双向挑战。客机先准备监听，再连接测试对端。每条连接
发送 `O3A1`、一个空格、32 个随机小写十六进制字符与 LF，共 38 字节，双方分别验证回显。
`STATUS` 返回尝试和成功数。四轮均有双向回执后发 `STOP`，核对注销、临时目录清理与退出状态。
若任一步失败，同样执行退出和回收，保留失败轮次。

### 在授权的 Tailnet 内停用测试接收端

按 T26、T40、T45、AT06、AT14、AT30 和[现场步骤及实测记录](../test/phase3a/RECOVERY-FIELD-2026-12-15.md)
准备独立 Full 容器与 Windows 测试接收端，先用 `e2e,ts_omit_logtail` 标签运行
`TestFullRecoveryLedger` 的本地反例。实网用例 `TestDockerFullRecovery` 只适用于有人值守、
已核对双方身份的隔离环境。保持客户端在线，只暂停测试接收服务及数据库。
采集时间、提交时间、唯一批次和两条历史都要核对。计数增长不能单独证明补传完整。
重启后首次互通测试和重复测试分别保留，结束后核对注销、临时文件和原有客户端身份。

### 断网故障与传输对照

在根目录运行 `go test -race -mod=readonly -tags=integration -count=1 -run '^TestFullOffline' ./internal/lite`。
Go 1.27.5 另执行 `go run -mod=readonly ./scripts/build-linux-full -lab-dir ci-lab` 生成三个测试程序。
按 [CI 中的隔离容器命令](../.github/workflows/ci.yml)在仅回环网络里运行。
构建工具将测试目录权限设为 `0700`。在使用宿主 UID/GID 的 Linux Docker 环境中，
用构建账号运行下列命令，使容器能读取只读挂载，且只有同一用户可以访问内存盘 `/lab`。
断网迁移测试另有独立的用户和目录要求。
见[五轮记录与限制](../test/phase3a/RECOVERY-2026-12-15.md)。不在宿主机运行测试控制服务。

按 T26、T45、AT25 使用同一对测试程序进行[持续传输对照](../test/phase3a/STREAM-2026-12-15.md)。
先完成上面的 `ci-lab` 构建，以下示例从根目录使用本地已有镜像。每个参数单独运行。
第一组依次选择 `1` 至 `4` 并轮换批次，每个参数都包含四种方式，每向 256 MiB。
第二组逐次指定 `periodic-stock`、`periodic-off` 或 `periodic-read`，
每向 2 GiB。在半个 CPU 的测试配额下，每次计时须覆盖至少 30 秒，
周期读取须实际跨过下一次读取，否则该次不能采用。不要同时在该主机做其他压测。

```sh
run_full_stream() {
  case "$1" in
    1|2|3|4) cpu=1 ;;
    periodic-stock|periodic-off|periodic-read) cpu=0.5 ;;
    *) return 2 ;;
  esac
  docker run --rm --pull=never --network none --read-only --cap-drop ALL \
    --security-opt no-new-privileges:true --pids-limit 96 --cpus "$cpu" --memory 384m \
    --user "$(id -u):$(id -g)" \
    --tmpfs "/lab:rw,exec,nosuid,nodev,mode=0700,uid=$(id -u),gid=$(id -g),size=128m" \
    --mount "type=bind,src=$PWD/build/ci-lab,dst=/tests,readonly" \
    --mount "type=bind,src=$PWD/test/phase3a/stream.sh,dst=/stream.sh,readonly" \
    alpine:3.20 sh -eu -c 'cd /lab && cp /tests/stock.test /tests/full.test . && chmod 0500 ./*.test && exec sh /stream.sh "$1"' lab "$1"
}
run_full_stream 1
run_full_stream periodic-read
```

比较原版与补丁、同一补丁读取与停读时都用同组原始时长计算吞吐损失。
这个用户态实验只覆盖快照读取和回显，不能代替配置真实 SDK 的独立宿主开关测试。

### 原版客户端迁移与回退

按 [ADR-0022](adr/0022-linux-full-migration.md) 和 [迁移指南](../deploy/full/MIGRATION.md) 区分三层证据。

1. `go test -race -count=1 ./cmd/observer-migrate` 使用合成身份和模拟的 systemd 管理器检查
   备份先后、错误拒绝、试用时限、崩溃重入、原启动状态、人工撤回和回退失败处理。
   用 `-run '^Test(TrialClock|ServiceClock)'` 可单独复核等待登录、写入恢复意图、最后有效时刻、
   取消和模拟服务操作时的[时限边界](../test/phase3a/MIGRATION-2026-12-15.md#操作期间到期的复核)。
2. [Linux Full CI](../.github/workflows/ci.yml) 使用 `integration,migrationlab` 构建独立测试文件。
   仅在断网、无能力、根文件系统只读的临时 Linux amd64 容器运行，使用独立的 root 私有
   `/lab` 内存盘。核对文件锁、私有模式、原子写入、Unix 对端、故障后从持久记录恢复。
   进程中断覆盖[从屏蔽原版到最终恢复的 11 个位置](../test/phase3a/MIGRATION-2026-12-15.md#linux-时限与恢复复测)，
   各验证两种原版启动策略。检查未完成的切换、等待期间到期以及最终决定已同步三类状态。
   父进程先核实排他锁，再中断测试子进程，重读真实记录并验证重复监护不再操作服务。
   该环境不连接宿主服务管理器，不使用网络身份或 TUN。详见[离线演练记录](../test/phase3a/MIGRATION-2026-12-15.md)。
3. [断网客机复核](../test/phase3a/SYSTEMD-2026-12-16.md)使用真实 systemd、内核 TUN 和恢复定时器，
   在独立磁盘副本上检查开机时序、异常中断、重复恢复和备份保护。已登录的原服务由合成进程代替。
4. AT12 实机验收另需在明确获准的可恢复主机验证实际登录、重启、超时、原服务与业务恢复。
   不在普通 CI 中切换真实客户端，不上传身份、授权链接、原始服务输出和备份。

## Phase 3B Embedded 定向回归

遵循 [ADR-0023](adr/0023-embedded-private-writer.md) 和 [验证说明](PHASE3B-EMBEDDED.md)。
执行 `go test -race -count=1 ./internal/ingest ./internal/server ./internal/lite ./internal/storage ./integrations/embedded ./pkg/sdk`，
覆盖一次性引导、并发批准、丢失回执、预算争用、探测取消、按来源展示、受保护投递与私网恢复。
参见[本轮边界与复现](../test/phase3b/EMBEDDED-2026-12-16.md)。
T37、T77、T78、AT06 另按[采样时刻与原始历史对照](../test/phase3/SAMPLE-CLOCK-2026-12-16.md)
复测固定延迟、同一 UTC 时刻的排序、冲突样本隔离与精确查询边界。方案 A 和 C 均保留
发生在查询末端的选路变化。另按[移动端投递步骤](../test/phase3b/DELIVERY-2026-12-16.md)
分别核对重传摘要、入库回执、超前帧的两次查询、重启断点和撤销。

按 T40、T73 和 [ADR-0041](adr/0041-embedded-android-app-directory.md)，在根目录执行
`go test -race -count=1 -run '^TestPrimaryAppDirectory$' ./integrations/embedded`。
以真实的本地文件身份配合模拟的 Android 目录与所有者，核对两种系统链接所有者和
19 个拒绝场景。随后按[手机路径对照](../test/phase3b/ANDROID-FOREGROUND-2026-12-16.md#android-主用户路径对照)
核实应用传入的实际目录、合成凭据的创建与回读、额外链接的拒绝及清理。
对照不使用真实订阅或登录身份。官方入网后的邀请交付、首次申请和入库须另行核对。

在私网服务端独立模块执行 `go test -race -mod=readonly -tags=ts_omit_logtail -run '^TestEmbedded' .`。
从仓库根目录使用 Go 1.27.4 执行 `go run -mod=readonly ./scripts/build-embedded`。
再运行 `go run -mod=readonly ./scripts/build-embedded -flclash`，核验独立子模块、
移动核心的两种标签、12 项订阅解析与合并，以及原版和增强版 Java、Go、JNI 绑定的一致性。
两条构建路径均在宿主机用 `-race` 检查配置重载期间的日志级别读写、过滤和文本输出。
即使回包全部正确，出现竞态也判定失败。见[重载对照记录](../test/phase3b/ANDROID-RELOAD-2026-12-16.md#日志竞态)。
方案 C 用两个测试进程分别检查固定地址、Host、SNI、证书拒绝和临时 SQLite 入库。
纯 Go 验证使用测试进程内的临时证书，不写系统信任库。
在[拒绝路径复核](../test/phase3b/LOCAL-2026-12-15.md#拒绝路径复核)中，分别核实建连、
TLS ClientHello 与匿名请求次数。只有实际到达对应阶段的拒绝才能作为证据。
Web 目录执行 `npm test`、`npm run build`、`npm run test:browser`。
构建 Android 开发包后，按[移动端说明](PHASE3B-EMBEDDED.md#独立复核-flclash-android-核心)
核对 JVM 测试、AAR 和 ARM64 APK。见[独立验包脚本](../test/phase3b/check-android.ps1)
及[本轮正反例](../test/phase3b/ANDROID-2026-12-15.md)。
另用[合成对照脚本](../test/phase3b/check-mobile-core.ps1)在 Windows 回环环境验证测试设施、
固定版本 FlClash 核心、双端口限流和[同进程配置重载](../test/phase3b/PROFILE-2026-12-16.md)。
第四组逐轮核对监控关闭、开启、再关闭和移除时的两次新建连接，检查 8 条原始回包、
原节点身份、旧代理失效和子进程正常退出。每次拨号均限 12 秒。
[运行说明](PHASE3B-EMBEDDED.md#windows-合成配置和双端口对照)
与[手机实测](../test/phase3b/ANDROID-2026-12-15.md#单规则连接上限与空闲释放)分开记录。
在同一脚本使用独立的 `-Subscription -Race` 先验证[无入站临时出站的重载](adr/0043-ephemeral-outbound-reload.md)。
同一身份完成 5 次请求，旧包装器被关闭后无提前注销，退出时仅注销一次。
再检查一次性交付、合并后的独立凭据和
模拟控制下拒绝上报。须用端口变更证明更新已生效。见[订阅复核及实网限制](../test/phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md)。
另用 `-Delivery -DirectToken -Race` 通过测试适配器验证[双目标积压与独立撤销](../test/phase3b/ROTATION-2026-12-20.md)。
A、B 使用两个节点、两个数据库和独立授权。先制造两组未提交批次，再按 A、B 顺序各自恢复。
核对旧目标没有收到任何请求，两种交叉凭据均在拨号前被拒绝。A 确认 6 批，B 确认 2 批，
分别收到 401 后须跨过 34 秒静默期。只有一份完整且顺序正确的轮换回执可以通过检查。
常规 APK 另用 [TestSubscriptionAndroidRestart](../test/phase3b/testdata/subscription_windows_test.go)
核对进程退出和重新启动。此项需要外部手机测试程序以专用标准输入提供随机订阅路径及
`stopped`、`restarted` 回执。先核对测试包摘要、UID、无现有 VPN 与 USB 转发，
仅将四个端口映射到本机测试进程的回环监听。四次订阅读取后，强停须核实进程消失，
重开须核实同一安装、同一 UID 和新进程。仅在两次重新回显成功、已移除端口仍不可达、
测试端正常退出且清理回执齐全时才记录通过。默认 `-Subscription` 不操作手机。

[真机实网断网与换目标](../test/phase3b/ROTATION-2026-12-20.md#常规包实网断网恢复和目标轮换)
另用现场测试程序、独立接收端与原订阅界面。先核对测试设备和范围，保证无其他 VPN、
移动数据关闭、屏幕唤醒，设备和控制端分别准备异常恢复 Wi-Fi 的路径。
断网计时须同时确认 Wi-Fi 关闭和无默认网络，恢复时须核对 Wi-Fi 重获默认网络。
分别验证断网窗口采样和恢复后新样本，强停或切换前先在存储前拒绝一批，
恢复时先逐字段核对旧批次，再接收新会话。不得根据接收端暂时无请求推断手机断网。
用两个独立端口区分同节点目标，不能据此声称跨服务节点通过。
完成后撤销各自的授权，确认不再上报，移除测试出站、接收端、映射和本次安装。

基础的 `-Delivery -Race` 仍验证一次性引导和凭据引用恢复。
另可按 [Android ARM64 核心重载](PHASE3B-EMBEDDED.md#android-arm64-核心重载)执行同一组首拨断言。
`-AndroidArm64` 仅构建和检查模拟输入。增加 `-RunOnDevice` 才会访问 USB 设备。
只有 8 次完整收发、同一节点身份、正常退出和清理回执齐全，才能记录真机 Go 核心通过。
用 `-HoldAcrossReload` 独立检查另一个场景。每次重载期间暂缓第二条规则的回包，
旧连接必须在提交新配置后传完原请求的响应，同时保持 12 秒的新连接拨号上限。
先用合成输入拒绝提前应答、请求顺序错误和重载后应答丢失，三项均不计入实测收发次数。
达到单规则上限后验证第三条连接未到达回显处理器，另一条规则仍可用。两条空闲连接必须在
12 秒至不足 18 秒内由对端关闭，之后原端口可再次使用。暂停系统 VPN 不能作为入站规则已释放的证据。
保留 G03、AT08–AT10、AT33、AT35 的真机门槛，不能以交叉编译代替。

T81 的本地 TCP 生命周期和双栈回环由 Mihomo 定向测试覆盖。另按
[隔离容器复测说明](PHASE3B-EMBEDDED.md#隔离环境复核入站和重载)核对真实用户态协议栈、
两个入站端口和同一出站的重载。仅允许在只含回环接口和临时内存盘的容器中运行测试程序。
逐项保留直接监听、双端重启与先有流量的[实测结果](../test/phase3b/INBOUND-2026-12-15.md)。
另做[单端重载及释放对照](../test/phase3b/RELOAD-2026-12-15.md)，分开记录首次 TCP、
第二个端口、旧连接、文件描述符、协程和关闭后的堆。没有业务的轮次只核对生命周期。
单端重载后首次拨号失败时，其他对照通过也不能关闭该项。
按 [ADR-0035](adr/0035-inbound-profile-handoff.md) 另跑 `profile`、`profile-held`、
`profile-target`、`profile-switch`、`profile-repeat`。这些用例经过固定核心的
[解析和应用入口](../test/phase3b/testdata/profile_apply_test.go)，逐轮检查
[所有权、双端口和退出](../test/phase3b/testdata/profile_inbound_test.go)。
每次首拨仍限 12 秒，保留连接上的追加业务在新拨号完成之后。禁用预热、静默重试和固定等待。
只有冷重建对照能说明显式关闭后重启的结果。

另按[同一调用端的现场验证](../test/phase3b/FIELD-2026-12-15.md)使用 Windows 专用程序。
先做不接入现网的三组注册和存储对照，再验证独占目录、子进程退出和残留清理。
只有获准后才能单独运行现场用例。要求相同调用端、相同接收身份与地址，首拨前没有预热流量。
按 T40 只保留阶段和数值，结束后复核注销、临时状态及原客户端。

## Phase 3C Windows Full 定向回归

按 [Windows 预检设计](adr/0030-windows-migration-preflight.md) 核对 T22、T42 和 AT12。
根目录下 `go test -race -count=1 ./internal/windowsfull ./cmd/observer-migrate`
覆盖系统类型、路径属性、服务变更、版本范围、拒绝访问、参数和输出白名单。
[只读入口](../desktop/README.md#已有原版客户端时)单独执行，Windows 常规构建不接受任何服务变更参数。
[独立迁移构建](../deploy/full/WINDOWS-MIGRATION.md)依据 [ADR-0039](adr/0039-windows-migration-trial.md)
另测签名、原版保护和限时切换。按[本轮记录](../test/phase3c/MIGRATION-2026-12-16.md)
核对试用入口、恢复服务约束、受保护备份与真实测试子进程中断。

[Server 2025 现场记录](../test/phase3c/SERVER-2026-12-20.md#身份核验的短暂占锁)另有
`go test -race -count=12 -mod=readonly -run '^TestWinGuardContention$' ./cmd/observer-migrate`。
用 Windows 独占文件和受保护事务记录复现占锁，受控时钟覆盖 2 秒等待、取消、原试用截止时间和过期决定。
检查等待期间已有决定不会被覆盖，切换、确认、回退及后台检查均不会自动排队重放。

Windows amd64 可分三步核对 [ADR-0047](adr/0047-windows-migration-signing.md) 的交付和恢复流程。
签名前用刚构建的目录运行第一项。它只在私有副本上使用一次性密钥，检查无签名、目标错用、
替换文件和锁定期间写入均被拒绝。这些副本不能部署到主机。

```powershell
go test -race -count=1 -mod=readonly '-tags=integration,observer_trial_kit' -run '^TestTrialKit$' ./internal/windowsfull -args '-trial-root=ABSOLUTE_UNSIGNED_KIT'
if ($LASTEXITCODE) { throw 'Unsigned trial checks failed.' }
```

独立签名后，只读核验实际解包目录、迁移程序的候选锁、恢复程序及外部公钥。
最后的自然时限测试需要约 15 分钟，使用真实 Windows 启动标识、系统时钟、文件权限和 DPAPI，
服务及身份均为合成。

```powershell
go test -race -count=1 -mod=readonly '-tags=integration,observer_trial_release' -run '^TestWindowsMigrationRelease$' ./internal/windowsfull -args '-migration-release-root=ABSOLUTE_KIT' '-migration-release-public=PUBLIC_HEX'
if ($LASTEXITCODE) { throw 'Signed trial verification failed.' }
go test -race -count=1 -mod=readonly -parallel=3 -timeout=18m '-tags=integration,migrationlab,migrationclock' -v -run '^TestWinRealTimeRecovery$' ./cmd/observer-migrate
if ($LASTEXITCODE) { throw 'Windows recovery clock verification failed.' }
```

自然时限测试的三个场景同时等待，不能调整时钟或缩短时限。等待登录、等待业务确认都应回退，已确认的事务保持不变。
再检查一次，三者均不得重复执行切换动作。该测试不承担真实服务控制、重启和远程访问验收。

保留身份模式单独运行以下命令。三个场景以同一实际时限检查等待原身份核对、等待业务确认和已确认。
两类待确认事务要关闭交接记录并退回原版，已确认事务要保留交接记录。三个场景都要保留最新正常写入。

```powershell
go test -race -count=1 -mod=readonly -parallel=3 -timeout=18m '-tags=integration,migrationlab,migrationclock' -v -run '^TestWinPreserveRealTimeRecovery$' ./cmd/observer-migrate
if ($LASTEXITCODE) { throw 'Windows same-device clock verification failed.' }
```

### 已确认的 Full 更新

对应 [ADR-0076](adr/0076-windows-full-core-refresh.md) 的 T40、T55、T56。在 Windows x64 执行
`go test -race -count=3 -tags=observer_migration -run 'TestCoreRefresh|TestRefresh|TestProtectedProgram' ./cmd/observer-migrate ./internal/windowsfull ./internal/winsetup`。
使用合成状态和临时受限目录，覆盖两次目录切换的空档、凭据重新绑定、最新状态继续写入、超时、
重启、重复确认、原程序被替换和身份变化。隔离通过后仍须单独核实实际服务、桌面和服务端收样。

#### 连续更新与上一轮恢复资料

依照 [ADR-0090](adr/0090-windows-full-successive-updates.md) 复核保留原版、已接管和全新安装三种来源。
完整检查使用 Windows x64 和合成数据。旧清单只允许作来源，旧密封记录不得直接提交本次更新。
对丢失、重复、内容不匹配的历史记录以及遗留的未确认更新，须在停服前拒绝。
试用开始后还要确认历史资料不可用不会阻止本轮正常回退。

```powershell
go test -race -count=1 -tags 'ts_omit_logtail,observer_migration' -run 'TestSuccessive|TestHistorical|TestPreviousUpdate|TestQualityHistory|TestGuardUsesActualPrevious|TestPathReleasePins' ./cmd/observer-migrate ./internal/windowsfull ./internal/winsetup
if ($LASTEXITCODE) { throw 'Successive update checks failed.' }
```

#### 独立安装与全新安装的原地更新

依据 [ADR-0077](adr/0077-windows-managed-refresh.md) 和 T28、T40、T55、T56。以下检查适用于 Windows x64。
第一组使用系统临时目录、合成状态和模拟服务，实际调用 Windows 的目录移动、锁与数据保护接口。第二组验证
两类 MSI 的固定产品、服务和组件标识，按相反类别读取均须拒绝。第三组加载已验签 EXE 的对话框资源，不执行安装。
另见 [24a 的历史安装包与隔离复核记录](../test/phase3c/MANAGED-UPDATE-2026-12-24.md)。

```powershell
go test -race -count=3 -tags 'ts_omit_logtail,observer_migration' -run 'TestManaged|TestUpgradeWindow|TestUpdateDecisions' ./cmd/observer-migrate ./internal/winsetup ./internal/windowsfull
if ($LASTEXITCODE) { throw 'Update and recovery checks failed.' }
go test -count=1 -run '^TestManagedMSIContract$' ./scripts/internal/winmsi
if ($LASTEXITCODE) { throw 'MSI contract failed.' }
go test -count=1 -tags 'integration,observer_setup_ui' -run '^Test(MaintenanceViews|SetupDialogResource|DiagnosticResource)$' ./internal/winsetup -args "-setup-resource=$signedSetup"
if ($LASTEXITCODE) { throw 'Setup dialog check failed.' }
```

另行准备已验签的旧、新首次安装组件，按原始文件名将四套历史清单和目标清单的完整文件分别放入
`$archives\early`、`$archives\prior`、`$archives\quality`、`$archives\path` 与 `$archives\target`。
`path` 仅用于上一代 25c，`target` 必须使用新一代签名及核对过的摘要。使用绝对路径和经独立渠道固定的十六进制
MSI 发布公钥。只读打开文件数据库，提取内嵌 CAB，对照 15 个文件、守护进程和驱动摘要。
此项不会运行 Windows Installer 的安装、修复或卸载操作。

```powershell
go test -count=1 -tags 'integration,observer_msi_refresh' -run '^TestMSIUpgradeReadback$' ./internal/winsetup -args "-msi-inputs=$archives" "-msi-key=$publicHex"
if ($LASTEXITCODE) { throw 'Signed MSI readback failed.' }
```

在带有正式服务的 Windows Server 上进行只读复核时，由父进程记录现有服务、采集器和恢复记录。
在隔离子进程中核验成品及内嵌文件，只打开诊断、返回和取消。子进程退出后，父进程须同时核对退出码、
逐组结果、原进程和恢复记录、受保护测试目录的清理结果。若测试副本短暂被占用，只能在有限时间内重试，
每次核对同一目录和文件身份，按句柄检查常规文件、单链接、长度和摘要。文件被替换、内容变化或超时即停止。
子检查通过而总命令失败时保留本轮失败记录，复核清理后再做完整复测。

下面的回归只在 Windows 临时目录使用合成文件和真实句柄，覆盖短暂占用、超时、内容变化、同名替换、
硬链接、目录替换及取消。需要测试目录支持硬链接，不运行安装程序或远程命令。

```powershell
go test -race -count=1 -tags 'integration,observer_setup_serverlab,observer_setup_ui,observer_stock_revision' -run '^TestReviewCopyRelease$' ./internal/winsetup
if ($LASTEXITCODE) { throw 'Review copy cleanup failed.' }
```

实际更新分开记录保留原版、已转独立、从零安装三类。验收前核对可用快照和独立控制台。保存程序和登记清单，
核对诊断与重新检查不会切换 VPN。对各安装类型分别验证成功保留、取消、未确认超时、未确认重启和已更新后重开。
核对服务路径及自动启动、同一设备、地址和策略、正常业务、采集授权、最新回执、回退材料与临时服务撤销。
独立安装保留原恢复服务和交接凭据，全新安装不能写入原版迁移记录。拒绝未知来源、占用、混装与不可信目录。
目录副本验证、模拟服务和真实 VPN 运行的结果须分别记录，不得用其中一类替代另一类。

### 同机保留身份的隔离验证

对应 T22、T28、T40、T42、G04、AT11、AT12。按 [ADR-0048](adr/0048-windows-preserve-identity.md)、
[ADR-0049](adr/0049-windows-full-1066-setup.md)和[本轮记录](../test/phase3c/SETUP-2026-12-21.md)，
按 [ADR-0052](adr/0052-windows-prepared-retry.md) 扩展参考版本。在 Windows x64 上使用 Go 1.27.5 和可运行竞态检查的本机编译器。归档来自固定版本的
`go mod download -json` 返回值 `Zip`。使用临时模块缓存取得参考版，不将参考版新增到产品依赖。
将 `$stockZip`、`$previousZip`、`$fullZip` 分别设为 1.104.7、1.106.4 和 1.106.6 的归档绝对路径。
将 `$referenceCache` 设为测试模块缓存的绝对路径。在独立临时模块中将 `GOMODCACHE` 指向此目录，使用启用
校验库的 `go mod download -json tailscale.com@v版本号` 获取
[测试列表](../scripts/build-windows-full/state_roundtrip_windows_test.go)中的另外 11 份归档，再恢复产品的模块缓存。

先运行 `go test -count=1 -run '^TestWinObservation$' ./cmd/observer-migrate`。
候选的版本字符串和 `observer/full` 快照必须同时对应本次 Windows 构建。正例需在读取快照前后
各核对一次身份和首选项。仅替换为上个版本的提交、未知提交或其他节点的快照时都必须拒绝。
接收端兼容旧批次的测试不能替代这个检查。参见[实测记录](../test/phase3c/SETUP-2026-12-21.md#同机试用的快照版本检查)。

```powershell
go test -mod=readonly -count=1 -timeout=28m '-tags=integration,observer_state_roundtrip' -run '^TestWindowsStateRoundTrip$' -v ./scripts/build-windows-full -args "-stock-zip=$stockZip" "-previous-zip=$previousZip" "-full-zip=$fullZip" "-reference-cache=$referenceCache" -provider-race
if ($LASTEXITCODE) { throw 'Cross-version state checks failed.' }
```

该用例校验 14 份归档的实际内容。缺少版本、重复或未通过内容核对均失败。先对照上游存储，再用独立进程执行
原版写入、恢复程序建立交接记录、补丁版存储更新、恢复程序核对并退回原版、原版读写和新版复读。
运行时不需要实际 VPN 或登录凭据。`-provider-race` 另测原子替换、并发写入、写入者互斥及中断。
不得把真实状态放入测试目录。`observer_state_bridge` 只用于该命令临时编译的测试进程。

跨进程用例在两个新建的临时目录中分别模拟原版和恢复存储。原版目录使用 Windows 原生接口设置
与上游一致的可继承 `GENERIC_ALL`，以测试用户替代管理员。必须实际观察到两条授权拆分为四条，
文件继承后仅有两条。恢复目录必须拒绝原版的拆分布局。若环境重写权限，应在原生 Windows
测试环境复现并记录差异，禁止修改真实客户端目录或跳过断言。

按[迁移手册](../deploy/full/WINDOWS-MIGRATION.md#同机保留原节点身份)构建专用候选。
前述 `TestTrialKit` 在 `-args` 后追加 `-preserve-identity`，对独立签名后的 `TestWindowsMigrationRelease`
则追加 `-preserve-release`。两种包应分别拒绝另一种目标，旧版恢复服务不得批准新工具切换。
隔离测试不涵盖真实 TPM、SCM 交接、权限继承效果、控制平面或 RDP。不能据此批准现场切换。

### 图形安装与升级隔离验证

按[安装与恢复说明](../deploy/full/WINDOWS-MIGRATION.md#图形安装与恢复)准备 Go 1.27.5、原生 x64 Windows、
`windres.exe` 和仓库要求的前端构建。`$msiRoot` 为刚构建的无签名测试 MSI 目录绝对路径，
`$trialRoot` 为无签名同机候选根目录绝对路径，候选不能使用重新登录模式。所有输入均保持不变。

```powershell
go test -race -count=1 -mod=readonly ./internal/winsetup ./internal/windowsfull/... ./internal/release ./scripts/build-windows-setup
if ($LASTEXITCODE) { throw 'Launcher checks failed.' }
go test -race -count=1 -timeout=4m -mod=readonly '-tags=observer_migration,integration,migrationlab' ./cmd/observer-migrate
if ($LASTEXITCODE) { throw 'Migration and recovery failed.' }
go test -race -count=3 -mod=readonly -run '^TestWindowsUpgrade' ./internal/lite ./internal/full ./internal/server
if ($LASTEXITCODE) { throw 'Upgrade and queue compatibility failed.' }
go test -mod=readonly -count=1 -timeout=12m -v '-tags=integration,observer_setup_lab' -run '^TestSetupOffline$' ./scripts/build-windows-full -args "-msi-root=$msiRoot" "-preserve-root=$trialRoot"
if ($LASTEXITCODE) { throw 'Offline x64 assembly failed.' }
```

对 [ADR-0127](adr/0127-windows-collector-upgrade.md) 所列的当前 Full 清单，在上述 `-args` 后追加 `-measured-guards`。
测试另建仅供本轮使用的签名身份。核对独立恢复程序与成对构建结果相同、维护程序绑定当前两套清单，
以及非发行恢复组件不能满足完整安装包的固定摘要。不能把测试签名用于发布或外部机器。

单元测试用合成状态、替身文件和临时目录核对权限不足、目标冲突、移交中断、旧弹窗、恢复中再次打开及拒绝确认。
`TestSetupOffline` 只在临时副本签署内层，创建外层公钥后立即清除对应私钥。核对三种内层的验签、
图形入口的 `asInvoker` 声明、外层缺签以及逐个改动文件均被拒绝。正式安装阶段由已验签入口请求 UAC，
配对由原登录用户完成。用例不会启动安装程序或更改系统服务。
只读预检用 `asInvoker`，执行 `--check` 时只输出版本和判定信息。禁止将隔离验签结果作为真实部署凭证。
数据兼容性测试核对新旧批次逐条出队、跨版本采样缺口以及 Linux 对 Windows 新提交的拒绝。
`TestWindowsUpgradePrivateHistory` 在两种私网配置下分别提交两份旧版和两份新版样本，再重发旧版最后一批。
核对最新快照、逐批回执、去重和流量区间。即使新计数值大于旧值，也不得跨不同来源和会话相减。

按 [ADR-0051](adr/0051-windows-setup-steps.md)，检查分步向导时，将 `$resourceExe` 设为本轮本机构建的
`Observer-Preview-x64.exe` 或 `Observer-Setup-x64.exe` 的绝对路径。分别运行以下测试。它只加载对话框资源，
用合成检查结果在隐藏窗口核对全新安装、迁移、恢复及阻断状态，包括两种模式的选项、返回、取消和确认。
在真实模态窗口初始化时另外检查双击、关闭和超时。只有正式模式下的明确执行能返回全新安装选择。
不要把未核实的外部程序传给测试。它不会运行入口、驱动或服务，不能替代实机安装验收。

```powershell
go test -race -count=1 -mod=readonly '-tags=integration,observer_setup_ui' -run '^TestSetupDialogResource$' ./internal/winsetup -args "-setup-resource=$resourceExe"
if ($LASTEXITCODE) { throw 'Windows setup dialog check failed.' }
```

按 [ADR-0052](adr/0052-windows-prepared-retry.md)，额外检查只有锁与心跳时的复用、缺少记录而有备份时的拒绝、
来源不明或权限不足、无人值守关闭或查询失败及没有明确操作许可时零部署、零停服。
在实际对话框模板中，选中不适用的方式应清除原有可执行选择。预览不能调用原版偏好和恢复程序。

### 复核 Windows Full 桌面接入

按 [ADR-0055](adr/0055-windows-full-enrollment.md) 复核 T22、T28、T40、T56、T67 和 AT24。
在 Windows x64 上先按[桌面构建说明](../desktop/README.md#从固定源码构建)准备前端，再从根目录运行以下命令。
分模块使用各自要求的 Go 版本。验证正式安装包时还需使用发行构建固定的 Windows 模块版本。

```powershell
go test -race -count=1 ./internal/windowsfull ./internal/winsetup
if ($LASTEXITCODE) { throw 'Windows installation checks failed.' }
go -C desktop test -race -count=1 -mod=readonly '-tags=desktop,production,ts_omit_logtail,integration,observer_setup_ui' .
if ($LASTEXITCODE) { throw 'Desktop checks failed.' }
go -C integrations/tsnetserver test -race -count=1 -mod=readonly '-tags=ts_omit_logtail,observer_windows_full' -run '^TestDesktop|^TestCollectorJoinAndPinnedReadback$' .
if ($LASTEXITCODE) { throw 'Enrollment checks failed.' }
```

1. 用已核对的安装程序资源覆盖全新安装、已确认迁移和已运行的 Full。「配置监控」与「迁移与恢复」
   应为不同操作，默认跳过监控。临时目录验证快捷方式和签名文件冲突。未确认试用不能暴露采集入口。
2. 用隐藏原生窗口和桌面浏览器测试检查地址、HTTPS 私网绑定、取消、托盘、申请核对与退出。
   不把服务器地址、完整标识、凭据或原始错误传给 WebView 或诊断导出。
3. [首报测试](../integrations/tsnetserver/desktop_chain_windows_test.go)使用内存网络、真实私网 HTTP 处理器、
   当前用户临时配置和临时数据库。首次申请待审批后中断一次匿名验证，确认不发送令牌、不创建采集队列。
   服务端独立批准后核对自动启动一次、首批回执、读取端可见实际方向及撤销后的拒绝。节点和核心读数为合成输入。
4. 另在真实安装环境核对 UAC 前后账号、真实服务、本机接口、批准后最近上报和停止后的连接。
   仅运行成品诊断、模拟恢复或通过合成注册不能计作这项实测。
5. 按 [ADR-0050](adr/0050-private-network-topology.md) 在私网面板检查全网节点详情、仅对端、同名多来源、
   返回后保留视图、键盘筛选、拖动与过期链接。核对 Windows Full 的地址文件、可选文本和命令行切换。

### 复核 Windows 安装器启动提示

依据 [ADR-0060](adr/0060-windows-setup-launch.md) 和 [PRD](../PRD.md) T28、T40、T56，在 Windows x64 核对同名文件。
将 `$customerExe` 设为已完成封装的成品，`$signingInput` 设为签发前的同名入口。两者都使用绝对路径。
`$setupPublicHex` 为从独立渠道取得的 64 位十六进制公钥。测试只读锁定文件，不运行待测程序，不启动提权或安装。

```powershell
go test -race -count=1 -mod=readonly '-tags=integration,observer_setup_launch' -run '^TestLaunchDelivery$' ./internal/winsetup -args "-launch-customer=$customerExe" "-launch-input=$signingInput" "-launch-public=$setupPublicHex"
if ($LASTEXITCODE) { throw 'Setup launch verification failed.' }
```

两次独立打开均须接受成品，且拒绝签发前入口并显示对应的 PKG03 提示。常规单元测试另行核对文件名、硬链接、读取失败、签名及摘要异常、取消和提权参数。
仍须运行完整签名包复核和独立重建。不能以启动提示代替发行核验。

### 复核 Windows 诊断窗口

依据 [ADR-0053](adr/0053-windows-setup-diagnostics.md) 和 [PRD](../PRD.md) T28、T40、T56。
在 Windows x64 使用同一个安装程序。以下操作仅用于构建和发行复核，无须向客户提供测试程序或脚本。
将 `$customerExe` 设为单文件安装包的绝对路径。只加载已核对来源的本机资源，禁止在日常测试机上实际迁移。

```powershell
go test -race -count=1 -mod=readonly ./internal/migrationcheck ./internal/release ./cmd/observer-verify ./internal/windowsfull ./internal/winsetup ./scripts/build-windows-setup
if ($LASTEXITCODE) { throw 'Windows setup checks failed.' }
go test -race -count=3 -mod=readonly '-tags=integration,observer_setup_ui' -run '^Test(SetupDialogResource|DiagnosticResource)$' ./internal/winsetup -args "-setup-resource=$customerExe"
if ($LASTEXITCODE) { throw 'Integrated diagnostics check failed.' }
```

用模拟本机接口检查两次身份、偏好及网卡读数，分别覆盖缺失、变更和多个项目同时失败。
用额外修订号 `1.106.6-1` 核对文件与运行版本分离。仅对 [ADR-0054](adr/0054-windows-stock-revision.md)
规定的精确样本放行。针对已核实来源和签名、从 x64 MSI 提取的原版服务，用其绝对路径 `$stockService` 复核。
测试只读取临时副本和模拟接口，不能执行该服务。需覆盖错误文件摘要、不同版本段、两次读数不一致和没有文件证据。

```powershell
go test -race -mod=readonly -count=1 '-tags=integration,observer_stock_revision' -run '^TestOfficialStockImage$' ./internal/winsetup -args "-stock-image=$stockService"
if ($LASTEXITCODE) { throw 'Stock image check failed.' }
```

失败记录不能因重查成功而消失。核对三页按钮、预览隔离、重新检查、连续点击、取消和关闭中的读取。
安装方式页必须再经原生模态窗口过程验证，保留初始化期间的嵌套控件通知。覆盖从欢迎页进入和从诊断返回，
分别使用全新安装、迁移、仅有准备组件及已有记录四种环境。选择前不得有已选单选框，直接触发「下一步」
不能离开选择页。明确选择后才能进入核对页，取消不能执行任何安装或恢复动作。
测试在自身隐藏窗口中拦截复制消息，检查选区精确覆盖当前脱敏文本，禁止读取或写入用户剪贴板。
确认单个 EXE 可以在没有配套目录的情况下独立验证。截断、改动任一文件、额外条目、错误架构及错误公钥均应拒绝。
脚本参见[发布方封装步骤](../deploy/full/WINDOWS-MIGRATION.md#构建和核对安装入口)。

对包含两种安装方式的私有交付包，再用独立来源的公钥和已签名组件复核。`$delivery` 是发布方保留的七文件目录，
`$clean` 是已签名的 MSI 目录，`$pair` 是含签名 Full、Recovery 的目录。三个 `*Pub` 为各自的公钥
PEM 文件。所有输入均为绝对路径。保持原输入只读，使用同一版源码、Go 1.27.5 和资源编译器。
发行时使用了 `-previous-migration` 的安装包须在下一条命令的 `-args` 后同步追加
`"-previous-migration=$prior"`，其中 `$prior` 是原先已签名配套目录的绝对路径。
使用了 `-stable-migration` 时还应追加 `"-stable-migration=$stable"`，指向后续 14 版本已签名配套目录。

```powershell
go test -race -v -mod=readonly -count=1 -timeout=10m '-tags=integration,observer_setup_release' -run '^TestSetupRelease$' ./scripts/build-windows-setup -args "-delivery=$delivery" "-customer-setup=$customerExe" "-delivery-pub=$setupPub" "-signed-msi=$clean" "-signed-msi-pub=$cleanPub" "-signed-pair=$pair" "-signed-pair-pub=$pairPub"
if ($LASTEXITCODE) { throw 'Signed installation package did not match its inputs.' }
```

[交付复核](../scripts/build-windows-setup/release_windows_test.go)用运行时检查锁定并验证实际入口，
核对 x64 图形子系统和 `asInvoker` 声明。从独立验签目录重新封装，比对客户文件完整摘要及单文件自检结果。
再从内层重新构建无外层签名的副本，比对完整文件摘要清单与发布清单，
完成后移除本次重建结果。逐项核对签名入口中内嵌的桌面文件，在临时目录使用向导的复制与校验逻辑，
确认重复复制失败、原件不变，采集程序单字节变化后拒绝复用。普通测试另检查已有残缺目录不会被合并。
另在临时副本逐一改动七个文件，使用包外 `observer-verify` 检查每次均被拒绝。
使用错误架构、错误目标、其他角色的公钥、额外文件或缺少签名时也必须失败。不得执行安装程序。

携带两批旧清单时另做三套配对复核。使用独立取得的迁移公钥十六进制 `$authority` 和三批签名目录
`$prior`、`$stable`、`$pair`，分别对应首批、扩充到 14 个基础版本的后续批次和本批。
测试应拒绝旧恢复程序开始新部署、旧程序使用仅新版支持的原版以及更改签名。Full 清单不同时，
交叉组合不能通过原配验证。已有事务仍须使用已核验的原配恢复程序。

```powershell
go test -race -count=1 -mod=readonly '-tags=integration,observer_setup_pairs' -run '^Test(PriorOperator|SignedPairs|DiagnosticSignedPairs|PreparedGenerationCompatibility)$' ./internal/winsetup -args "-previous-pair=$prior" "-stable-pair=$stable" "-current-pair=$pair" "-migration-public=$authority"
if ($LASTEXITCODE) { throw 'Recovery pairing check failed.' }
```

### Windows Server 已确认迁移后的安装包复核

[隔离复核](../internal/winsetup/server_review_integration_windows_test.go)依据 [ADR-0054](adr/0054-windows-stock-revision.md)
和 [PRD](../PRD.md) T28、T40、T56、AT12。仅限获准复核的 x64 主机。客户仅领取单个安装包。
不要把测试程序放入客户交付目录，也不要用已确认的事务测试真实切换。

- 使用固定工具链及标签 `integration,observer_setup_serverlab,observer_setup_ui,observer_stock_revision`，
  通过 `go test -c` 构建 `./internal/winsetup` 的测试程序。分别用 `-ldflags` 的 `-X` 为该包的
  `labSetupKey`、`labMigrationKey`、`labImageDigest`、`labManifestDigest`、`labArchiveDigest`
  指定独立取得的入口公钥、迁移公钥、最终 EXE 摘要、安装入口发行清单摘要和完整 ZIP 摘要，均为小写十六进制。
- 在独立目录准备 ZIP。仅含 `Client/Observer-Setup-x64.exe`、`Sample/Service` 原版样本、完整签名的
  `Recovery` 以及 `Full`、`PreviousFull`、`PreviousRecovery` 下的发行清单与签名。核对 16 项清单后按
  8 MiB 顺序分卷，整包上限仍为 160 MiB。设置 `$sha` 为完整 ZIP 的 SHA-256，`$prefix` 为 `observer-check-<批次>-<安装入口发行清单摘要前十位>`。
  分卷后缀从 `.part00` 递增。测试程序名为 `$prefix.test.exe`，放在分卷旁。只传公开样本和验签材料，禁止传输真实状态、账号或密钥。
- 使用下列命令在构建机预演。离线模式从已签名目录复制旧组件，不启动安装程序。正式复核前逐件核对传输文件的类型、大小和摘要。

```powershell
& $program '-test.timeout=80s' '-test.v' '-test.run=^TestServerSetupReview$' '-host-lab' $prefix '-archive-sha256' $sha '-offline-source' $prior
if ($LASTEXITCODE) { throw 'Windows fixture review failed.' }
```

仅当服务器已确认保留首批 Full、恢复服务运行且有管理员权限时，可在其专用临时环境省略最后两个参数
`'-offline-source' $prior`。服务查询只申请读取权限。实际安装器只打开诊断，核对 `FULL`、`REC03` 和
`KIT01`、`KIT02` 后退出，不复制日志、不点安装或恢复。另在临时目录核对原版签名、模拟两次接口读取、
重放仅有准备组件的分支、核验新恢复目录和拒绝重复写入。新旧路径切换用模拟服务，锁使用真实 Windows 文件句柄。
核对原 Full 主进程、子进程、恢复进程及事务分流不变，确认工作目录已清理。按批准范围单独移除传输副本。

### Windows 回退结果的复核

参照[保留身份的 Server 2025 记录](../test/phase3c/PRESERVE-SERVER-2026-12-20.md)分别记录服务启动、
同一事务的恢复结果及远程业务首次可用时间。检查 RDP 时独立记录 IPv4、IPv6 首次握手及每次复测。
只在获准的对端和端口测试。不能从身份一致、端口监听、Tailscale 探测或 TCP 握手推断桌面登录成功。

在 Windows x64 上用模拟服务、真实锁及受保护临时记录执行下列回归，无须真实切换。

```powershell
go test -race -count=12 -timeout=3m -mod=readonly '-tags=observer_migration,integration,migrationlab' -run '^TestWin(RecoveryProgress|OriginalReadiness|RecoveryFollow)$' ./cmd/observer-migrate
```

原版已启动且首次就绪检查超时后，只有独立恢复服务可以继续恢复，前台仅查询同一事务。
检查 12 秒截止点与轮询同时触发、调用取消、登录要求、身份漂移、记录变化、写入失败、
三次恢复耗尽以及 30 秒查询上限。核对原服务没有重复启动，备份未覆盖原状态。

按 [ADR-0116](adr/0116-windows-startup-readiness.md) 在 Windows x64 隔离复核同机迁移、恢复与向导提示（T22、T40、AT12、AT24）。

```powershell
go test -race -count=3 -tags observer_migration -run 'TestWin(ColdStart|SlowHandoff|StartingIdentity)|TestWizard(Notice|PreservesFirst)' ./cmd/observer-migrate ./internal/winsetup
```

用模拟时钟复现第 48 秒就绪，确认新服务和刚恢复的原版都要核验原节点。覆盖首次无响应、中途停答、启动超过 60 秒、
明确要求登录、服务实例变化、身份冲突、调用超时及试用只剩两秒。按 5 秒间隔并发运行守护检查，
核对两次启动等待期间写锁均由原操作持有，守护检查不消耗恢复次数。恢复重试不得重复获得启动等待时间。
检查向导能同时显示首次失败与重新核实的恢复状态。空回执、附加文本和未知分类不得显示为已知原因。此检查不代替实机切换。

### Windows 已恢复事务的兼容检查

按 [ADR-0117](adr/0117-restored-windows-guard.md) 在 Windows x64 上复核已恢复原版的 25d 组合（D03、T22、T40、AT12、AT24）。

```powershell
go test -race -count=1 -tags=observer_migration -run 'TestRestored|TestGuard|TestWinTrialCLI' ./cmd/observer-migrate ./internal/winsetup
```

仅用临时目录和模拟服务验证。覆盖两份机器级 DPAPI 备份、已关闭交接文件、原版正常更新状态、
错误阶段、额外文件、内容或身份不符、锁冲突、只读检查、取消、服务切换中断及失败后的旧服务恢复。
核对已封存的旧记录不会被覆盖，只有确认新试用后才归档原密文。实际安装验收须独立签发，
对最终 EXE 回读校验，再由管理员核对本机原配组件。只读检查不代替恢复服务切换、VPN 迁移及业务验收。

### Windows 路径与中断测试

按 T40、T73 和 AT12 复核 Windows 路径时，在支持 8.3 短名的卷上用同一临时目录的长名和短名
分别设置测试进程的 `TEMP` 和 `TMP`，用 `-count=1` 重跑 Windows Full、Embedded 及私有配置测试。
[测试目录助手](../test/testutil/tempdir.go)只解析测试框架创建的目录。直接传给产品的非规范路径仍应被拒绝。
两轮均须通过 `TestPassiveSmoke` 与 `TestRecoveryPipeline`，核对 Full 和 Embedded 的补传、历史和队列清空。
若两种目录名相同，记录为未覆盖短名对照，无须改动系统卷设置。

Windows x64 在仓库根目录单独运行下列[Windows 中断实验](../test/phase3c/LOCAL-2026-12-15.md#原版迁移预检与中断实验)。只授权测试程序中断自己拉起的子进程。
[补充测试](../test/phase3c/LOCAL-2026-12-15.md#试用时限与最终决定)覆盖 17 个中断位置的两种启动策略和 13 个失败边界。

```powershell
go test -race -count=1 -timeout=3m -mod=readonly '-tags=integration,migrationlab' -run '^TestWindowsMigration(Interrupt|FailureBoundaries)$' ./cmd/observer-migrate
```

额外使用 Windows x64 执行新版服务切换模拟，测试不会安装或切换服务。
Windows CI 的测试命令包含两种模式的子进程中断和专用命令入口。独立实验包不含真实切换入口。

```powershell
go test -race -count=1 -timeout=3m -mod=readonly '-tags=observer_migration,integration,migrationlab' ./cmd/observer-migrate
./scripts/build-windows-migration-lab.ps1 -Name migrationlab01 -IncludeInventory
```

核对以上两种启动策略下的全部中断点及边界场景。保留身份时还要覆盖交接记录关闭后、原版接管前的中断，
以及系统先启动原版的恢复顺序。原版未启动时必须拒绝未知替换，已经启动时不得覆盖它的新写入。
必须看到进程独占、中断后重新获得锁、状态重读、恢复后的幂等和损坏记录拒绝。
只用临时文件与模拟服务。
缺少真实安装、重启、业务和恢复对照时保留 AT12。

在 Windows 上参照 [ADR-0024](adr/0024-windows-full-local.md)、[本机控制约束](adr/0027-windows-local-control.md)和 [开发构建](../desktop/README.md)。
先在 `desktop/frontend` 运行 `npm ci --ignore-scripts`、`npm test`、`npm run build` 和
`npm run test:browser`。Playwright 需要 Chromium 或设置 `OBSERVER_TEST_BROWSER=chrome`
以使用已安装的 Chrome。然后从根目录运行下面的命令。独立模块使用 Go 1.27.5。

```powershell
go test -race -mod=readonly ./internal/full ./internal/lite ./internal/winsetup ./internal/windowsfull ./internal/release ./cmd/observer-verify ./cmd/observer-agent-full ./scripts/...
Set-Location integrations/tsnetserver
go test -race -count=1 -mod=readonly '-tags=ts_omit_logtail,observer_windows_full' -run '^Test(ReadFullCore|FullHistoryFilter|WindowsFullCLI|DesktopFull|DesktopMonitor|DesktopApproval|DesktopRetrySameApprovedApplication|DesktopPendingRestartAndExplicitRenewal|CollectorJoinAndPinnedReadback)' .
Set-Location ../../desktop
go vet -mod=readonly '-tags=desktop,production,ts_omit_logtail' ./...
go test -race -count=1 -mod=readonly '-tags=desktop,production,ts_omit_logtail' ./...
Set-Location ..
```

Windows 包使用自身的临时子进程和仅本机可用的命名管道核对进程归属及退出信号。
桌面包用合成数据检查固定动作的提交字段、同一用户与实例、过期和重复请求、原生确认取消、登录通知
与脱敏。前端覆盖未批准、失联、原版只读和退出后刷新。对照本机活跃路径分桶和未知值，检查启动与停止后的
短时刷新次数、隐藏和再次显示、过期回执与导出脱敏。桌面测试子进程仅收一次绑定消息，收到 EOF 退出。
Windows 采集器测试使用独立的管道、受限目录与合成配置，核对拒绝未验证父进程、取消、批准、撤销、
离线缓冲、背压与异常输入。上述用例不向现有客户端提交任何 VPN 操作。

按 [ADR-0078](adr/0078-windows-path-timeline.md) 复核 Windows 路径时间条。桌面包用合成核心事件覆盖直接起步、中继起步、先直连再回切、只有残缺记录、同一分钟快速切换、环形记录重复读取和隐藏期间的检查。重新打开时应能保留仍可核实的历史，过期的收发计数和行键不得沿用。核对迟到的托盘读取不会覆盖新账号。浏览器测试用隔离数据核对时间格的顺序、缺口、键盘选择、当前路径和标题，切换视图不得发起探测。

下方的 `TestWailsInlineDirectory` 将合成选路记录经 Go 和 Wails 传入真实 WebView2。在「对端连接」中核对首次建立直连、转为中继和恢复直连。点最近一次恢复事件，确认该分钟显示两次切换及「IPv4 直连 → DERP 中继 → IPv4 直连」顺序。切到「网络设备」后，页面不得保留连接列表里的设备名。合成数据不替代真实 VPN 路径切换验证。

按 [ADR-0033](adr/0033-windows-build-status.md) 在构建后复查本机版本。使用自己刚刚从固定源码
构建并核对过摘要的 x64 目录，执行 `tailscale.exe version --json` 和 `tailscaled.exe --version`。
两者应报告 `1.106.6-dev`、`1.106.6-dev-observer-full` 和[当前 Windows 固定上游提交](adr/0049-windows-full-1066-setup.md)。CLI 必须标识为开发版。
核对启动类型、服务报告版本、桌面版本、升级条件、错误与刷新后的导出。
另核对 ARM64 的构建信息，不能以 x64 运行结果代替 ARM64 实机。
[版本复核记录](../test/phase3c/LOCAL-2026-12-15.md#版本和启动状态复核)区分当前开发包与旧版本。

可选的本机实验需在各自授权环境分开运行。以下命令从根目录开始。

```powershell
Set-Location desktop
go test -race -count=1 -mod=readonly '-tags=desktop,production,ts_omit_logtail,integration,desktoplab' -run '^(TestLocalReadOnly|TestTrayWindowLifecycle)$' .
go test -count=1 -timeout 75s -mod=readonly '-tags=desktop,production,ts_omit_logtail,integration,wailslab' -run '^TestWailsLocalBinding$' .
go test -count=1 -timeout 75s -mod=readonly '-tags=desktop,production,ts_omit_logtail,integration,wailslab,directorylab' -run '^TestWailsInlineDirectory$' .
Set-Location ..
go test -count=1 -mod=readonly '-tags=integration,msilab' -run '^TestOfflineMSI$' ./scripts/internal/winmsi -args -kit "$PWD\build\win-full-x64" -archive "$PWD\build\wintun-0.14.1.zip"
```

第一组只查看可读的本机状态并测试隐藏窗口消息，第二组需要已安装的 WebView2，
使用临时配置加载嵌入资源。第三组的 `-kit` 指向包含五个独立 EXE 的 x64 桌面开发目录，
`-archive` 指向固定上游 Wintun 压缩包。只有 MSI 的输出目录缺少此次打包所需的原始文件。
只在临时副本上测试[安装器文件清单](../test/phase3c/LOCAL-2026-12-15.md#安装器文件清单复核)。
检查最终 MSI 和 15 个文件的摘要、长度及文件编号。先验证无签名被拒绝，再用仅在内存中的
测试密钥对清单签名。单独修改 `Observer-Setup-x64.cdx.json` 必须拒绝，恢复后须通过，
再单独修改 MSI 并确认拒绝。按 [ADR-0034](adr/0034-windows-payload-check.md) 另建程序目录，
由[文件核对工具](../desktop/README.md#核对解包后的程序文件)的同一核对函数检查签名材料与目录是否一致。
15 次逐件等长修改必须分别失败，恢复后再核对。签名有效但安装器、清单或外部构建记录
与目录不一致的三种情况也要分别拒绝。测试只用临时副本，不注册服务、加载驱动或运行安装器。
[实测记录](../test/phase3c/LOCAL-2026-12-15.md#签名发行目录与程序文件的核对)另列命令行结果。

在另一台 Windows x64 复核同一份开发 MSI 时，先核对[构建说明](../desktop/README.md)中的
版本和固定 Wintun 来源。只检查自己刚构建、核过摘要的开发包。构建机先用 Go 1.27.5 构建
未签名的 MSI 到 `build/win-msi`。再用 PowerShell 7.3 以上、Go 1.26.12 和项目竞态测试所需的
C 编译器，在仓库根目录运行[准备与自检脚本](../scripts/build-windows-readback-lab.ps1)。

```powershell
./scripts/build-windows-readback-lab.ps1 -Kit win-msi -Name msi-readback
```

两个参数均为 `build` 下的单层目录名，输出目录必须不存在。脚本先验证固定的传输格式，
用一次性测试密钥给开发清单的副本签名，再单独构建不含签名步骤的检查程序。测试私钥只在
构建进程内存中。脚本不执行安装或上传。只有本机自检成功才输出两份传输文件的大小与 SHA-256。

如需跨机验证，仅传输 `build/msi-readback` 下的 `observer-msi-check.exe` 和 `test-only.zip`。
在另一台 Windows 机器上通过独立可信渠道核对两份文件的大小和 SHA-256，另行取得
`test-public.hex` 中本轮的测试公钥。切换到已核对的测试目录，将公钥设为 `$key` 后执行以下命令。

```powershell
$archive = (Resolve-Path -LiteralPath ./test-only.zip).Path
& ./observer-msi-check.exe '-test.run=^TestSignedMSIReadback$' '-test.timeout=160s' '-test.count=1' '-test.v' "-readback-zip=$archive" "-readback-key=$key"
if ($LASTEXITCODE) { throw 'readback failed' }
```

只运行指定测试，确认主测试、`PayloadChange` 和 `CachedDriverTrust` 均通过且无跳过。
错误公钥、改动过的 MSI 和等长变更的文件都应被拒绝。驱动摘要不匹配、吊销状态未知、
本地签名不受信任或查验失败均应停止。见[跨机回读记录](../test/phase3c/MSI-READBACK-2026-12-16.md)。
本实验只读核对已知构建，不能用于处理陌生安装包、导入发行信任或执行安装。

### Windows 安装条件

按 D03、T28、T56、G04、AT11 和 AT12，分别核对文件完整性、系统搜索与真实安装。
[Windows CI](../.github/workflows/ci.yml) 用合成文件执行 `TestReadbackEnvelope`，
再以[一次性测试库](../scripts/internal/winmsi/search_fixture_windows_test.go)执行系统搜索。
后者只包含无可执行内容的占位文件，使用系统目录与不存在的随机路径代表目录有无。
另在[受限维护测试](../scripts/internal/winmsi/maintenance_fixture_windows_test.go)中先验证原生搜索结果，再设置合成的已安装和移除属性。
逐条检查安装表内的服务归属、维护限制、服务动作条件。只对表达式求值，不运行安装序列。
另用 [ADR-0046](adr/0046-windows-server-full.md) 的[系统样本](../test/testutil/windows_targets.go)
分别核对 Go 运行时判断与受限会话中的原生安装条件。检查真实系统时直接比较两者的判定。
合成测试不查找实际 VPN 服务，不生成发行签名，不安装驱动或注册服务。在 Windows x64 执行

```powershell
go test -race -count=1 -mod=readonly '-tags=integration,msisearchfixture' -timeout=2m -run '^TestMSINative(Search|Maintenance|Platform)$' ./scripts/internal/winmsi
```

若另需在已有标准原版客户端的机器上确认拒绝覆盖，须事先取得只读核验许可。
Windows Installer 服务可能按需启动。`stock-workstation` 用于 Windows 10/11 x64，
`stock-server` 用于 Windows Server 2022/2025 x64 桌面体验版，排除域控制器。主机应有运行中的原服务、标准目录和状态目录，
没有安装过此 Full 包。下例在已有原版的工作站构建并先自检。

```powershell
./scripts/build-windows-readback-lab.ps1 -Kit win-msi -Name msi-host-lab -HostCase stock-workstation
```

输出为 `observer-msi-host-check.exe`、`test-only.zip` 和本轮测试公钥。
只在本机检查通过后传输前两项。目标机按上文独立核对可信来源、文件大小和摘要，另行取得
本轮测试公钥。下例在已核对的测试目录用 `$key` 表示该公钥，对端为已有原版的服务器。

```powershell
$archive = (Resolve-Path -LiteralPath ./test-only.zip).Path
& ./observer-msi-host-check.exe '-test.run=^Test(SignedMSIReadback|WindowsHostGate)$' '-test.timeout=160s' '-test.count=1' '-test.v' "-readback-zip=$archive" "-readback-key=$key" '-host-case=stock-server'
if ($LASTEXITCODE) { throw 'host check failed' }
```

`TestWindowsHostGate` 和前述回读用例应全部通过且无跳过。
[受限的原生搜索](../scripts/internal/winmsi/search_windows_test.go)只运行目录解析和 `AppSearch`，
以新装上下文求值实际条件，不执行安装序列或自定义动作。禁止通过预填搜索结果、忽略平台条件或
启动安装来替代该检查。预期两类主机的平台条件均通过，原版客户端令全新安装条件失败。
[早期实测](../test/phase3c/HOST-GATE-2026-12-16.md)记录工作站限定时期的缺表、对照复现、修复和限制。
[Server 兼容验证](../test/phase3c/SERVER-2026-12-20.md)记录新版安装条件和真实预检结果。
真实登录、安装、切换、重启和无人值守仍按
[AT11、AT12 补测步骤](../test/phase3c/LOCAL-2026-12-15.md)执行。

另可从原版压缩包离线核对 amd64 和 arm64 两个文件。此项无需已安装的客户端。
[归档测试](../internal/windowsfull/archive_windows_test.go)先核对整包的大小和摘要，
再读取两个指定成员，检查 PE 架构、DLL 标记、逐文件摘要、Windows 缓存信任、交叉错配和
x64 安装器的架构限制。仅在各自临时目录写入已核对的文件，不动态加载或安装驱动。

```powershell
go vet -mod=readonly '-tags=integration,wintunarchive' ./internal/windowsfull
go test -race -count=3 -v -mod=readonly '-tags=integration,wintunarchive' -run '^TestOriginalArchiveDrivers$' ./internal/windowsfull -args "-wintun-archive=$PWD\build\wintun-0.14.1.zip"
```

## 独立 Android Full 整包核对

CI 先用 [打包器自测](../android/test-full-review.ps1) 检查一个正确样本，以及原生库、DEX、许可文件各自缺失、重复、截短和等长替换共 12 个反例。此步仅需 PowerShell 7.2 以上，不依赖 SDK 或签名。

随后根据 [ADR-0113](adr/0113-android-ci-review.md) 运行 `-ReviewUnsigned`。使用该次受控构建写出的摘要，将测试输入绑定到同一文件。检查 APK 内的原生库与扫描输入一致、DEX 与许可未改变、16 KiB 对齐有效。测试父项和 13 个子项均要有通过回执。只在已有许可下安装固定 NDK，不接受新增许可。不连接手机，也不生成或发布签名。另行验收可安装版本时，按下述要求提供独立来源。

依据 T40、T55、T56、AT28 和 [ADR-0105](adr/0105-android-full-inventory.md)。在 [Android Full 构建](ANDROID-FULL.md)产生的目录中，先独立核对可信来源、包名、开发证书及 APK 摘要。在仓库根目录运行，`$dir` 为本轮构建目录，`$expected` 为独立确认的 APK SHA-256，不能用待检查的文件现场生成期望值。

```powershell
$apk = (Get-Item -LiteralPath (Join-Path $dir 'Observer-Full-android-arm64-dev.apk')).FullName
$report = Join-Path $dir 'Observer-Full-android-arm64-dev.cdx.json'
if ((Get-FileHash -LiteralPath $apk).Hash -ne $expected) { throw 'APK digest differs' }
go run -mod=readonly ./scripts/phase3-bom -android-full $apk -check $report
if ($LASTEXITCODE) { throw 'APK inventory differs' }
go test -mod=readonly '-tags=integration,androidfullapk' -run '^TestStandaloneReadback$' -count=1 -timeout=5m ./scripts/phase3-bom -args -android-apk $apk -apk-sha256 $expected.ToLowerInvariant()
if ($LASTEXITCODE) { throw 'APK negative controls failed' }
```

旧构建没有清单时，可先将 `-check $report` 换成 `-out $report` 生成新文件。反例只在内存中复制开发包，逐个核对未修改的成员，验证缺项、重复、额外库、DEX、资源、许可和成员内容变化。未签中间包仅可做离线对照。该工具不安装、不代替 apksigner 或许可审查，不把本地构建目录写入报告。旧嵌入式 APK 的 `-apk` 入口不接受独立应用。

## Phase 3 开发程序的 Go 组件清单

按 T41、T55、T56、AT24、AT28，先完成相应开发构建，再从根目录调用
[清单工具](../scripts/phase3-bom/main.go)。Linux Full 的 CI 逐一核对压缩包里的 tailscaled、tailscale、observer-agent-full、observer-migrate 和 tailnet-observer。以下示例的输入分别是压缩包内的程序与普通文件。
输出使用新文件，放在开发包目录以外。参数 `-check` 从程序重新生成 JSON 并逐字节比对。

[镜像 Runner](adr/0109-runner-build-inventory.md) 在仓库根目录以当前固定的 Go 工具链运行 `build/phase3-bom -in "build/image-input/$arch/observer-derp-runner" -runner-rebuild "$arch" -out "build/image-$arch-observer-derp-runner.cdx.json"`。`$arch` 分别为 `amd64`、`arm64`。把 `-out` 改为 `-check` 时会再次执行离线依赖核对和重建。只在受信任的源码目录中选择此模式。复核反例包括缺少重建选项、不同目标架构、改动程序字节后生成或复核、同名跨架构清单。其余程序继续执行通用检查。

```powershell
go test -race -count=1 -mod=readonly ./scripts/phase3-bom
go run -mod=readonly ./scripts/phase3-bom -in build/observer-full-linux-amd64.zip -member bin/tailscaled -out build/linux-tailscaled.cdx.json
go run -mod=readonly ./scripts/phase3-bom -in build/observer-full-linux-amd64.zip -member bin/tailscaled -check build/linux-tailscaled.cdx.json
go run -mod=readonly ./scripts/phase3-bom -in build/win-full-x64/Observer-Desktop.exe -out build/desktop-x64.cdx.json
go run -mod=readonly ./scripts/phase3-bom -in build/win-full-x64/Observer-Desktop.exe -check build/desktop-x64.cdx.json
```

对[已验过包的 Android 开发产物](PHASE3B-EMBEDDED.md#独立复核-flclash-android-核心)，另核对两个原生库。
`$aar` 为独立 AAR，`$apk` 为 ARM64 分包。两份清单的模块列表应相同，库摘要按各自实际字节计算。
只读识别固定构建的 `gobind/gobind`、ARM64、CGO、共享库、标签及四处替换目录的关系。
不会打开或导出二进制中记录的本地路径。其他架构、上游版本或构建布局需另行验证。

```powershell
go run -mod=readonly ./scripts/phase3-bom -in $aar -member jni/arm64-v8a/libgojni.so -out build/android-aar.cdx.json
go run -mod=readonly ./scripts/phase3-bom -in $aar -member jni/arm64-v8a/libgojni.so -check build/android-aar.cdx.json
go run -mod=readonly ./scripts/phase3-bom -in $apk -member lib/arm64-v8a/libclash.so -out build/android-apk.cdx.json
go run -mod=readonly ./scripts/phase3-bom -in $apk -member lib/arm64-v8a/libclash.so -check build/android-apk.cdx.json
```

桌面程序还可按 [ADR-0031](adr/0031-windows-frontend-inventory.md) 核对程序中的 Vite 公告和锁文件，
同时保留默认的 Go 清单。使用同一份签出源码中的锁文件，输出选用新路径。

```powershell
foreach ($arch in @('x64','arm64')) {
    $exe = "build/win-full-$arch/Observer-Desktop.exe"
    $report = "build/$arch-desktop-including-frontend.cdx.json"
    $lock = 'desktop/frontend/package-lock.json'
    go run -mod=readonly ./scripts/phase3-bom -in $exe -desktop-lock $lock -out $report
    if ($LASTEXITCODE) { throw 'desktop inventory' }
    go run -mod=readonly ./scripts/phase3-bom -in $exe -desktop-lock $lock -check $report
    if ($LASTEXITCODE) { throw 'desktop check' }
}
```

[桌面联合清单](../test/phase3/GO-INVENTORY-2026-12-15.md#迁移预检后的双架构制品与前端)校验同目录
`Desktop-Notices.txt` 与嵌入内容相同，核对名称、版本、许可标记和 npm 完整性字段的格式。
不会下载 npm 压缩包或执行被检查程序。升级依赖后重新审核组件集合与声明。
每份清单都声明范围不完整。默认模式只核对 Go 模块、替换和程序本身，不能用于证明发行人。
CI 对 Linux 开发包的四个程序、三个 Mihomo 程序及 Windows 两种架构各五个程序分别生成并回读。
Windows 还分别核对两份桌面联合清单。带原版驱动的安装器清单单独在 Windows 离线构建时生成。
独立的官方 JSON Schema 校验、输入摘要和拒绝测试见[本机记录](../test/phase3/GO-INVENTORY-2026-12-15.md)。

### Android 整包清单

按 [ADR-0045](adr/0045-android-package-inventory.md) 和 T40、T55、T56、AT28，
先用 [Android 验包步骤](PHASE3B-EMBEDDED.md#独立复核-flclash-android-核心)
单独核对签名、包名、架构与原生库。令 `$apk` 指向已验证的开发包，
`$apkSha256` 为独立保存的预期摘要。输出使用新路径。

```powershell
$file = (Resolve-Path -LiteralPath $apk).ProviderPath
if ((Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash -ine $apkSha256) { throw 'APK digest mismatch' }
go run -mod=readonly ./scripts/phase3-bom -apk $file -out build/android-package.cdx.json
if ($LASTEXITCODE) { throw 'APK inventory' }
go run -mod=readonly ./scripts/phase3-bom -apk $file -check build/android-package.cdx.json
if ($LASTEXITCODE) { throw 'APK readback' }
go test -mod=readonly '-tags=integration,androidapk' -run '^TestAPKReadback$' -count=1 -timeout=5m ./scripts/phase3-bom -args -android-apk $file -apk-sha256 "$($apkSha256.ToLowerInvariant())"
if ($LASTEXITCODE) { throw 'APK controls' }
```

`-apk` 和 `-in` 二选一。整包模式要求当前受测的十个 ARM64 原生库、DEX、应用清单、
资源表、六份声明和[版本文件](../scripts/phase3-bom/apk-versions.txt)。
首次升级或改变分包布局时先复核新增、移除和变更的内容。
集成测试从原件重建临时副本，每次核对未变动条目，检查 18 种变更。
无须 USB、联网、安装或登录。详细计数和范围见[整包复核记录](../test/phase3/APK-2026-12-20.md)。

### 内嵌看板及 npm 依赖

按 [ADR-0044](adr/0044-dashboard-inventory.md) 核对 Linux 私网服务端。
在干净检出目录使用 Node.js 24、集成模块指定的 Go 版本以及同一次生产构建的
`web/dist` 与 `web/package-lock.json`。以下示例在 Linux 上运行，输出目录应为空。

```bash
set -eu
(cd web && npm ci --ignore-scripts && npm run build)
mkdir -p build/dashboard
go build -mod=readonly -o build/dashboard/phase3-bom ./scripts/phase3-bom
for arch in amd64 arm64; do
    dir="build/dashboard/$arch"
    mkdir -p "$dir"
    (cd integrations/tsnetserver && CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
        go build -trimpath -buildvcs=false -mod=readonly -tags=ts_omit_logtail,observer_web \
        -ldflags='-s -w' -o "../../$dir/observer-server" .)
    build/dashboard/phase3-bom -in "$dir/observer-server" -web-root web -out "$dir/server.cdx.json"
    build/dashboard/phase3-bom -in "$dir/observer-server" -web-root web -check "$dir/server.cdx.json"
done
```

`-web-root` 只接受上述 `observer-server`，与 `-desktop-lock`、`-member` 互斥。
所有参数均只指定一次且值非空。对照七个文件的完整内容和路径、八个随包前端依赖的版本、
声明及锁记录。npm 的完整性字段来自锁文件，不用作生成后 JS 的摘要。
CI 在看板任务中核对 Linux 构建。[双架构实测](../test/phase3/DASHBOARD-2026-12-20.md)
另含格式、错误输入和独立摘要检查。清单仍标为不完整，不替代签名、来源及许可复核。

## Phase 3 本机回环对照

依据 T17、T40、T77 和 AT06，区分注册前连接失败和服务端返回拒绝。
[Lite 发送端](../internal/lite/continuous_test.go)的用例会主动取消以结束本轮。
检查拨号次数、失败次数、超时次数与处理器收件次数。模拟不可达与超时均须保留原目标首批，
HTTP 拒绝用例必须成功建连一次且收到一次注册。重放比较要求初始入库时间非零。
备用授权的每个拒绝场景都要求模拟服务签发一次，同时确认客户端拒绝。
详见[本轮记录](../test/phase3/LOOPBACK-2026-12-16.md#android-目录修复后的全仓复核)。

```powershell
go test -race -count=5 -timeout=2m -run '^(TestContinuousUnreachableBeforeRegistration|TestContinuousRejectionAndBackoff|TestReportPersistsAndRejectsConflictingReplay|TestLocalFallbackRequiresExactBoundApproval)$' ./internal/lite
```

Windows 上遇到回环连接超时，可从根目录单独运行以下用例。只传这两个标签。
每次请求使用同一进程持有的独立临时监听器，不连接运行中的 Observer 或外部服务器。
出现失败时保留结果，与[本机回归记录](../test/phase3/CHECKS-2026-12-15.md)按环境区分。

```powershell
go vet -mod=readonly '-tags=integration,loopbacklab' ./test/phase3
go test -count=5 -timeout=7m -mod=readonly -v '-tags=integration,loopbacklab' -run '^TestOnlyLocalHTTPOwner$' ./test/phase3
go test -race -count=1 -timeout=3m -mod=readonly -v '-tags=integration,loopbacklab' -run '^TestOnlyLocalHTTPOwner$' ./test/phase3
```

另可在只含标准库和测试包的进程中，用相同的 30 秒间隔连续检查八次，每次新建
十个临时回环服务，一条连接只访问其对应的服务。此时额外添加 `soaklab`，
不得与 `resourcelab` 同时编译。出现失败单列 Windows 套接字错误、上下文到期和处理器接收数。
另有固定监听组 `TestFixedClockedLoopback`，对应[采集器的测试监听方式](../test/phase3/LOOPBACK-2026-12-16.md)。
固定 10 个 IPv4 回环服务，在相同八轮中每次新建连接，每轮逐个核对每个服务只收到一次请求。
可在另一进程中运行短时 `TestMixedPipeline`，分别记录起点和每轮结果，不将并发请求逐一配对。

```powershell
go list -deps -test -mod=readonly '-tags=integration,loopbacklab,soaklab' -f '{{if not .Standard}}{{.ImportPath}}{{end}}' ./test/phase3
go test -race -v -count=1 -timeout=7m -mod=readonly '-tags=integration,loopbacklab,soaklab' -run '^TestClockedLoopback$' ./test/phase3
go test -race -v -count=1 -timeout=6m -mod=readonly '-tags=integration,loopbacklab,soaklab' -run '^TestFixedClockedLoopback$' ./test/phase3
go test -race -v -count=1 -timeout=19m -mod=readonly '-tags=integration,loopbacklab,soaklab' -run '^TestClockedConnectionPair$' ./test/phase3
```

最后一项在同一个临时监听器上每 30 秒同时使用原连接和新连接，共 32 轮。
它用标准库直接写入 HTTP 请求、核对带序号的响应，避免自动重连掩盖首次失败。
原连接耗时包括收发，新连接的拨号耗时只算建连。记录新连接失败的阶段、
系统超时、上下文时限和两类请求在处理器的计数。任一次失败均保留。

要在同一时刻比较 IPv4、IPv6 和进程内通信，单独运行[短时对照](../test/phase3/dual_stack_windows_test.go)。
两种 TCP 各有一条保留连接和每轮新建的一条连接，另有一条内存管道。每轮发送并原样回读
一个测试序号。记录开始、拨号、配对完成、写完、对端读完、结束的时间和第一个失败阶段。
不经过 DNS、代理或 SDK。第一个用例每 3 秒一次共 31 次，第二个每 30 秒一次共 8 次。
第三个用例每 10 秒一次共 10 次，每轮为 IPv4 和 IPv6 各并发新建十条连接，保留
每种协议各一条旧连接和内存管道。分别核对各路接收和错误类型，不能用同轮成功覆盖失败。
仅在支持两种回环地址的 Windows 上运行，任一保留连接未建立均判失败。

```powershell
go test -race -v -count=1 -timeout=160s -mod=readonly '-tags=integration,loopbacklab,soaklab' -run '^TestLocalFamilyTiming$' ./test/phase3
go test -race -v -count=1 -timeout=5m -mod=readonly '-tags=integration,loopbacklab,soaklab' -run '^TestSpacedFamilyTiming$' ./test/phase3
go test -race -v -count=1 -timeout=150s -mod=readonly '-tags=integration,loopbacklab,soaklab' -run '^TestConcurrentFamilyBurst$' ./test/phase3
```

若在新建连接时出现 Windows 10060，再单独比较[监听端的时序](../test/phase3/listener_windows_test.go)。
IPv4 和 IPv6 各自区分固定监听与本轮新建监听、拨号成功后再接受与并发接受。
每种组合两路并发，每 4 秒一轮，共 20 轮。所有连接都新建，不重试。两端地址必须彼此匹配，
随后按原顺序回读本轮序号。并发组只确认 Go 接收任务已启动，不推断系统调用先后。
遇到拨号失败时，停止该轮未完成的接收并单独记录是否已接受连接。清理产生的预期超时
不能当作拨号失败的原因。只输出轮次、分组、耗时和结果，任何失败仍会使整个用例失败。

```powershell
go test -race -v -count=1 -timeout=135s -mod=readonly '-tags=integration,loopbacklab,soaklab' -run '^TestListenerLifetime$' ./test/phase3
```

在 Windows x64 构建 16299 及以上，可进一步运行[单次 TCP 握手对照](../test/phase3/initial_rto_windows_test.go)。
该独立标签使用现有的 `x/sys/windows` 读取测试进程的套接字信息，无需管理员权限。只连接测试自建的回环端口。
三组分别使用 Go 标准库、Windows 默认参数和仅对本次套接字关闭 SYN 重传的 ConnectEx，比较建连成败及实际重传。
日志中的 `syn_retrans=-1` 表示没有可用的读数。任一次连接失败仍会使测试失败。详见[实测记录](../test/phase3/INITIAL-RTO-2026-12-22.md)。

```powershell
go test -race -v -count=1 -timeout=135s -mod=readonly '-tags=integration,initialrtolab' -run '^TestInitialRTO$' ./test/phase3
```

## Phase 3 被动采集进程对照

在 Windows x64 根目录分别执行以下命令，对应 T6、T17、T26、T31、T45、AT25、G08。

```powershell
go vet -mod=readonly '-tags=integration,resourcelab' ./test/phase3
go test -race -count=1 -mod=readonly '-tags=integration,resourcelab' -run '^TestPassiveSmoke$' ./test/phase3
go test -count=1 -v -timeout=6m -mod=readonly '-tags=integration,resourcelab' -run '^TestLitePassiveBudget$' ./test/phase3
go test -count=1 -v -timeout=12m -mod=readonly '-tags=integration,resourcelab' -run '^TestPassiveBudget$' ./test/phase3
```

第一项核对编译和静态检查，第二项在竞态检测下对 Full、Embedded、Lite 逐种验证一次实际入库和回读。CI 独立要求三种模式各自的通过记录。Lite 单帧不能推断持续时长。

第三项只运行 Lite，10 个子进程各看到 49 个对端。5 个活跃对端具有已选 IPv4 地址，5 个活跃对端只有归属中继信息，其余空闲。检查 5 次采样、当前版本、队列和 100 条有向历史。没有明确路径的保持未知，不能从归属中继或对端总字节推算当前路径、分路径计数与质量。以绝对工作集核对 30 MiB 目标，约需 3 分钟。仅测状态解析到服务端的链路，不含实际启动原版 CLI 的开销。

最后一项只用本机回环和临时 SQLite，Full 与 Embedded 各启动 10 个同版本子进程，
每个进程先记录未启动采集时的基线，再按原周期上报。约需 6 分钟。采样中请避免并行构建。
核对 50 个合成节点和 100 条活跃方向的连续计数、子进程工作集、进程 CPU 时间、
HTTP 双向字节差和测试接收进程的工作集。读回历史在资源采样窗口之外。
上报估算不含加密隧道、IP/TCP 或探测。单机合成负载不能代替相同宿主 VPN 上的实网对照。
见 [Lite 短测](../test/phase5/LITE-BUDGET.md)与 [Full、Embedded 进程对照](../test/phase3/PASSIVE-2026-12-15.md)的计量范围、数值和误差。

### Full 和 Embedded 队列的容量与过期

按 T17、T64、AT14、AT26 在临时目录运行。以下检查使用默认载荷和文件上限，
以合成时间推进采样，不用改变本机时钟。独立的文件上限单测还会故意让一次事务无法提交。

```powershell
go test -race -count=3 -mod=readonly -run '^TestOutbox(FileLimit|LimitFailureRollsBack|LossAndTargetIsolation)$' ./internal/lite
go vet -mod=readonly '-tags=integration,resourcelab' ./internal/lite
go test -count=1 -v -mod=readonly -timeout=40m '-tags=integration,resourcelab' -run '^TestCoreOutboxCapacity$' ./internal/lite
go test -race -count=1 -v -mod=readonly -timeout=40m '-tags=integration,resourcelab' -run '^TestCoreOutboxCapacity$' ./internal/lite
```

核对每次提交后主文件与队列载荷、过期时间、保留编号、缺口、摘要、重开和迟到确认。
见[容量与边界实测](../test/phase3/CAPACITY-2026-12-15.md)。该组不替代下列真实计时测试。

### Full 和 Embedded 离线队列的持续计时测试

按 T17、T40、T77、T78、AT06、AT14、AT30，在 Windows 上运行以下命令。
两项使用同一套[恢复断言](../test/phase3/recovery_test.go)。常规 CI 只跑短周期。

```powershell
go test -race -count=1 -mod=readonly '-tags=integration,resourcelab,soaklab' -run '^TestRecoveryPipeline$' ./test/phase3
go test -v -count=1 -mod=readonly -timeout=2h12m '-tags=integration,resourcelab,soaklab' -run '^TestTwoHourRecovery$' ./test/phase3
```

持续测试使用真实时钟和每 30 秒一次的生产采集循环，启动即采样，最后一轮再留 5 秒落盘。
测试拨号器只对本次的两个临时实例返回私网不可达，保持系统网络和已经运行的客户端不变。
本机应保持唤醒，不能调快时钟。两小时后逐端要求 241 条待投递记录、没有成功传输。
恢复回环 HTTP 后校验第一条原始观测时间、当次时钟交换、队列排空、新心跳及十条方向的
完整区间与包、字节计数。合成核心帧和单机回环无法验证实际 VPN 故障及外网恢复。
实际时长、首条回执与积压排空情况见[连续两小时离线与恢复](../test/phase3/RECOVERY-2026-12-15.md)。

### 十个采集器的混合运行与分组断连

对应 T17、T26、T40、T45、T67、T77、T78、AT06、AT14、AT25、AT30 与 PRD 12.1。
在 Windows x64 启用 CGO 并配置 Go 竞态检测所需的编译器，先跑短周期，
再预留至少 12 小时连续运行时间。两者均使用[同一个测试](../test/phase3/mixed_test.go)。
[Windows 十二小时记录](../test/phase3/MIXED-2026-12-15.md#十二小时混合断报实测)按写入端和检查点统计在线积压，
将计划阻断与终值分开。两组最终各提交 14,410 批。管道组通过，TCP 组在四个检查点有额外待发，
仍按失败保留。Linux 也可运行相同的测试，
用独立的 [Linux 进程计量](../test/phase3/meter_linux_test.go)采集常驻集和 CPU 时间。

```powershell
go test -v -race -count=1 -mod=readonly -timeout=12m '-tags=integration,resourcelab,soaklab' -run '^TestMixedPipeline$' ./test/phase3
go test -v -race -count=1 -mod=readonly -timeout=12m '-tags=integration,resourcelab,soaklab' -run '^TestMixedPipePipeline$' ./test/phase3
go test -v -count=1 -mod=readonly -timeout=12h15m '-tags=integration,resourcelab,soaklab' -run '^TestTwelveHourMixed$' ./test/phase3
go test -v -count=1 -mod=readonly -timeout=12h15m '-tags=integration,resourcelab,soaklab' -run '^TestTwelveHourMixedPipe$' ./test/phase3
```

- TCP 组只拨本机临时回环监听器。`Pipe` 组在独立进程使用[内存管道](../test/phase3/pipe_test.go)
  代替操作系统套接字，保留相同的 HTTP 请求、认证、存储、回放与时限。
  每条命令独立执行，需要对照同一时间窗时在两个终端分别启动。
- 五个 Full 与五个 Embedded 共用一套临时私网处理器和监控库。各自使用独立合成身份、
  监听器和 SQLite 队列。全网 50 个逻辑节点，每个采集器的活跃方向为 10 个。
- 使用生产采样循环，每 30 秒采样一次。长测每 15 分钟在采样点后 10 秒核对一次。
  第 2 至第 4 小时阻断第一对的测试拨号器，第 8 至第 9 小时阻断第二对。
  同一对包含两种采集器。短测仍按真实 30 秒周期执行，只缩短两次阻断与总时长。
- 检查已收序号、每条 ACK 的时钟顺序、离线积压与期间无收发、其余采集器正常提交。
  补传计时须包含新的心跳。最终回读 100 个方向，每个方向独立核对连续区间与路径计数。
- 内存和 CPU 来自包含十个写入器、接收端、临时数据库和测试代码的同一进程。
  网络计数覆盖测试 HTTP 连接上的收发字节。不能将结果与单个 SDK 或独立服务端的预算直接比较。

如果短测在在线状态出现积压，可在同一短测命令末尾增加 `-args -trace-short-dials`。

```powershell
go test -v -count=1 -mod=readonly -timeout=6m '-tags=integration,resourcelab,soaklab' -run '^TestMixedPipeline$' ./test/phase3 -args -trace-short-dials
```

[诊断窗口](../test/phase3/dial_window_test.go)仅在短测显式启用。每个采集器只保留最近 8 次
完成的拨号。仅在在线积压时输出已完成拨号的序号、相对开始时刻的完成时间、建连耗时、
结果分类和最老积压的年龄。相同拨号可能出现在多个检查点，须按采集器与拨号序号去重。
未完成的连接不在窗口内，序号不等同于上报批序号。间隔可能还包含采样、校验、排队和退避时间。
不记录地址、系统错误原文、凭据或报文。该选项不改变重试、断言与长测行为。

另可在短测上启用[收发时间记录](../test/phase3/short_events_test.go)，与上面的
`TestSpacedFamilyTiming` 分进程运行。每端最多保留 256 条固定类别和时间，超出即报错。
两进程用各自的起始时刻估算启动差，单进程耗时使用单调时钟。人工阻断、实际拨号开始、
结果、接收端收到挑战、注册、上传和核对服务端回执分别记录。服务端回执不能单独证明
客户端已收到或已清空队列，仍须通过原来的逐次检查与历史回读。

```powershell
go test -v -count=1 -mod=readonly -timeout=6m '-tags=integration,resourcelab,soaklab' -run '^TestMixedPipeline$' ./test/phase3 -args -trace-short-dials -trace-short-events
```

### 不重启进程的退避和补传

按 T17、T40、T67、T77、T78、AT06、AT30，用合成输入、临时数据库与内存管道对照
Full 和 Embedded。保持 30 秒采样节奏，前四次尝试在测试拨号器阻断，随后两次分别
延迟一秒并返回模拟的系统超时。等待原进程自行恢复，核对六个重试间隔下界、积压、
恢复后的新心跳、服务端回执、队列清空以及十个方向的连续性。每端预留三分钟。

```powershell
go test -race -v -count=1 -mod=readonly -timeout=230s '-tags=integration,resourcelab,soaklab' -run '^TestRetryQueueInPlace$' ./test/phase3
```

另用[十端短故障对照](../test/phase3/retry_burst_test.go)模拟已成功上报的端同时遇到
三次系统建连超时。第二批在 HTTP 前失败，每次持续一秒。分别用内存管道和本机 TCP
运行，故障注入器不改变目标或传输方式。核对每端落盘、三次退避、原会话补传、无重复的回执、
下一次采样，以及 100 个方向的计数。若首批未能提交，不能记成已完成故障注入。
真实 TCP 额外失败必须单独保留。该测试独立于
[实际 TCP 失败轮次](../test/phase3/TIMING-2026-12-15.md#最后一轮并发建连失败)。

```powershell
go test -race -v -count=1 -mod=readonly -timeout=120s '-tags=integration,resourcelab,soaklab' -run '^TestRetryThreeTimeoutsWithoutRestart$' ./test/phase3
go test -race -v -count=1 -mod=readonly -timeout=120s '-tags=integration,resourcelab,soaklab' -run '^TestRetryThreeTimeoutsLoopback$' ./test/phase3
```

### 积压后的跨进程恢复

按 T17、T40、T67、T77、T78、AT06、AT30，在 Windows 或 Linux 单独运行
[写入进程退出与重启](../test/phase3/queue_restart_test.go)。两个模式都使用合成数据，
每个子进程依次经历四次拨号阻断和两次注入的超时。等待三次 30 秒周期的实际采样，
其中首批立即采集。进程正常退出后，另一进程应能补传三批并按新会话提交一批心跳。
使用内存管道，不需要真实 VPN、操作系统监听端口或外部授权。预留约两分钟。

```powershell
go test -v -count=1 -mod=readonly -timeout=150s '-tags=integration,resourcelab,soaklab' -run '^TestRetryQueueAfterProcessExit$' ./test/phase3
go test -v -race -count=1 -mod=readonly -timeout=150s '-tags=integration,resourcelab,soaklab' -run '^TestRetryQueueAfterProcessExit$' ./test/phase3
```

核对原时间、旧会话与新会话的独立序号、队列清空、重复提交、各方向有效区间及断点。
[复测记录](../test/phase3/MIXED-2026-12-15.md#三批积压跨进程补传)不替代短测或长测的在线检查。

## Phase 2 定向回归

T17、T40、T53、T76、AT13、AT23 的本机回归执行
`go test -race ./pkg/sdk ./internal/lite ./internal/server`。其中
`TestDeliverySwitchAndPrivateRecovery` 使用模拟私网故障和回环 TLS，验证排队、限流退避、
幂等批次及私网恢复。隔离 Linux 容器另见 [Tunnel 实测步骤](../test/phase2/TUNNEL-2026-12-14.md)。
只有在明确授权后才运行公网检查。常规 CI 不申请节点、签发证书或发布路由。

按 T11、T37、T40、T54、T75、T77、T78、AT05、AT06、AT27、AT30，
执行 `go test -race ./internal/diagnostics ./internal/history ./internal/storage ./internal/server ./internal/lite ./cmd/observer-cli`，
再在 `integrations/tsnetserver` 中执行 `go test -race -tags=ts_omit_logtail ./...`。
重点检查方向与凭据隔离、跨小时裁剪、迟到修订、汇总清理、失联与过期、计数器重叠和切换、新旧库升级。
浏览器测试按 [Web 说明](../web/README.md) 验证首次建号、暂停刷新、基础诊断、7 天与自选窗口。
[实网 C](SCHEME-C-FIELD-TEST.md) 须单独核对动态身份、证书、入网和清理。
模拟数据与真实网络结果分开记录。

> 状态：Phase 0 测试体系规划  
> 权威依据：[PRD.md](../PRD.md)（第 12、13 节；`G01–G08`、`AT01–AT35`）

---

## 1. 测试分层与真实性红线

- **核心原则**：严禁使用 UI 模拟数据替代系统级真实集成测试；所有 `AT01–AT35` 验收必须保留环境、版本、输入、步骤、实际输出与失败证据。
- **测试分层**：
  1. **单元测试**：协议编解码、4 时间戳时钟估计（`T77`）、多采集器仲裁与同源计数器去重（`T78`）、HuJSON 局部保留与 ETag 冲突检测、状态机转换（`T80`）、敏感字段白名单（`T40`）、Tailscale 回环入站边界（`T81`）。
  2. **故障注入测试**：队列满载溢出、磁盘缓慢/满载、Server/Manager 失联、Tunnel Origin 越权请求、伪造代理头、TLS 降级拦截、HTTP 412 并发编辑冲突、`T80` 确认超时与进程重启恢复。
  3. **多端联调与真机实测**：Linux/Docker/Windows x64 完整客户端、Android 实机增强版 FlClash APK、真实官方 Tailscale 控制平面与 VPS `derper` + 同机 `tailscaled` 验证。

**Android 真机验收**按 [ADR-0042](adr/0042-android-device-eligibility.md) 执行。已 root 和未 root 真机任选其一，
原版与增强版在同一台手机上以普通应用权限运行。记录设备状态、安装与清理方式、应用身份及受测构建。
单独核心、专用测试包和常规 APK 的结果分开记录。

---

## 2. Phase 0 技术准入追踪（`G01–G08`）

| Gate | 验证聚焦 | 归档路径 |
|---|---|---|
| `G01` | 官方核心与 MetaCubeX 分支实测选路归因与逐对端逐路径计数 | `test/phase0/g01-core-hooks/` |
| `G02` | Mihomo 代理拨号、UDP、多出站、懒启动、重载生命周期与 `T81` 回环入站转发 | `test/phase0/g02-mihomo-lifecycle/` |
| `G03` | Android 实机无 UI 订阅直配、tsnet 上报、防回环、`T81` 反向访问、省电、A/C 验证 | `test/phase0/g03-android-flclash/` |
| `G04` | Windows x64 服务、官方签名 `wintun.dll`、RDP、无人值守、卸载与签名清单 | `test/phase0/g04-windows-full/` |
| `G05` | 官方 Tailscale 控制平面登录、A/C（关闭官方 HTTPS/MagicDNS）、OAuth scope、HuJSON/ETag | `test/phase0/g05-controlplane/` |
| `G06` | Runner 最小权限、同 revision `tailscaled`、DNS-01/自定义端口、`T80` 自动回退 | `test/phase0/g06-derp-runner/` |
| `G07` | Manager 独立 HTTPS/CLI 审批、Origin 隔离、路由验证、时钟/缓存故障注入 | `test/phase0/g07-isolation/` |
| `G08` | 三种接入模式内存/CPU/吞吐/电量/磁盘基准测量并冻结正式定量指标 | `test/phase0/g08-benchmarks/` |

---

## 3. 性能基线测量规范（`PRD 12.1`）

在 50 个逻辑节点、≥ 10 个并发活跃客户端、每活跃客户端 ≤ 10 条活跃链路基准下，采用**同版本开启 vs 关闭 SDK 对照组**实测：
- Agent Lite 常驻内存（目标 ≤ 30 MiB）；
- Full/Embedded SDK 额外内存（目标 ≤ 15 MiB）与稳态额外 CPU（目标 ≤ 单核 1%）；
- Server 常驻内存（目标 ≤ 150 MiB）；
- 网络吞吐损失（目标 ≤ 3%）与队列满/HTTP 超时不阻塞数据面；
- Android 真实设备前后台电量对比与省电自适应验证。

所有 Phase 0 冻结后的量化门槛变更必须通过 ADR 审批，禁止静默放宽或删除测试。

---

## 4. `AT01–AT35` 系统验收追踪矩阵

> 历史验收记录中的项目提交号用于标识当时的测试版本。主干历史整理后，复核旧版本需要对应的历史归档。上游固定提交和制品摘要仍按原记录核验。

| 验收 ID | 级别 | 核心验证层级 | 归属测试域 / 目录 | 关键失败判定证据 |
|---|---|---|---|---|
| `AT01` | P0 | 集成 / 真机实测 | `test/phase0/g05-controlplane/`、`internal/controlplane` | 关闭官方 HTTPS/MagicDNS 时 A 正常、C 公共 CA 正常、三端互通失败即不通过 |
| `AT02` | P0 | 集成 / 网络对照 | `test/phase0/g01-core-hooks/`、`pkg/sdk` | 路径类型与独立抓包/状态不一致或无证据填充 |
| `AT03` | P0 | 单元 / 集成 | `internal/diagnostics`、`pkg/sdk` | 初次协商与直连退化混淆、Mixed 重复计数 |
| `AT04` | P0 | 单元 / 集成 | `internal/diagnostics` | 未知/失联外推为直连或未剔除 Ephemeral 节点 |
| `AT05` | P0 | 单元 / 集成 | `internal/diagnostics` | 凭第三节点编造路径、陈旧 Full 覆盖新鲜 Lite |
| `AT06` | P0 | 单元 / 故障注入 | `pkg/protocol`、`internal/diagnostics` | 合并探测协议、超时当 RTT、离线误判为时钟偏差 |
| `AT07` | P0 | 集成 / 真机实测 | `internal/diagnostics`、`pkg/sdk` | MTU 黑洞或 MagicDNS/FakeIP 冲突未展示真实证据 |
| `AT08` | P0 | 集成 | `upstream/mihomo`、`pkg/sdk` | 多出站共享 `tsnet` 生成重复逻辑节点 |
| `AT09` | P0 | 真机 E2E（Android 普通应用权限） | `test/phase0/g03-android-flclash/` | 改动 FlClash UI、任务泄漏、TUN 递归回环 |
| `AT10` | P0 | 集成 / 安全测试 | `pkg/sdk`、`internal/server` | 换目标自动转发旧凭据/历史队列、未授权公网备用、日志泄漏凭据 |
| `AT11` | P0 | 真机 E2E（Win10/11 x64） | `test/phase0/g04-windows-full/`、`desktop/` | 服务/驱动/`wintun.dll` 失败、要求关闭防护、清单验签失败 |
| `AT12` | P0 | 集成 / 实机 | `cmd/observer-migrate`、`cmd/observer-agent-full`、`desktop/` | 迁移失败未恢复旧服务或强行合并不同节点历史 |
| `AT13` | P0 | 故障注入 | `pkg/sdk`、`internal/server` | 未授权回退公网、认证失败触发回退、队列未有界补传 |
| `AT14` | P0 | 单元 / 故障注入 | `pkg/sdk`、`internal/storage` | 乱序/重启导致重复计数、死锁或无记录缺口 |
| `AT15` | P0 | 集成 / 部署测试 | `deploy/`、`internal/server`、`internal/manager` | Server/Manager 共享凭据库、Manager 接入 Tunnel |
| `AT16` | P0 | 安全渗透 / 单元 | `internal/manager`、`test/arch` | Server 伪造批准、审批重放或计划变更后旧授权生效 |
| `AT17` | P0 | 安全单元 / 集成 | `internal/runner` | Runner 接受任意 Shell/路径/容器操作 |
| `AT18` | P0 | 集成 / VPS 实测 | `test/phase0/g06-derp-runner/`、`internal/runner` | 端口/Map 不一致、非 443 未用 `-certmode=manual`、成员校验失效 |
| `AT19` | P1 | 集成（P1 验收） | `internal/controlplane`（Headscale） | Headscale 验证端不可达时出现 fail-open 匿名中继 |
| `AT20` | P0 | 集成 / API 实测 | `internal/manager`、`internal/controlplane` | 丢失 HuJSON 注释、未用 ETag/`If-Match`、412 未中止 |
| `AT21` | P0 | 故障注入 | `internal/runner`、`internal/manager` | 确认超时未回退、覆盖外部变更或无 `RollbackPending` |
| `AT22` | P0 | 集成 / 单元 | `internal/diagnostics`、`internal/manager` | 未被使用标为已验证、月度流量告警缺失 |
| `AT23` | P0 | 安全单元 / 集成 | `pkg/sdk`、`internal/server` | 允许伪造 CGNAT、TLS 降级 A/HTTP、公网注册未拒绝 |
| `AT24` | P0 | 单元 / 安全扫描 | `pkg/sdk`、`internal/server` | 私钥/Auth Key/Token/业务内容进入遥测或导出 |
| `AT25` | P0 | 性能基准对照 | `test/phase0/g08-benchmarks/` | 超过 `12.1` 冻结阈值或队列满阻塞数据面 |
| `AT26` | P0 | 故障注入 | `internal/storage` | 直接拷贝 WAL、长读/分批删除锁死或磁盘满崩溃 |
| `AT27` | P0 | 端到端 / 前端 | `cmd/observer-cli`、`web/` | A 依赖官方 HTTPS/MagicDNS、HTTP 下复制无降级 |
| `AT28` | P0 | CI / 发布审计 | `.github/workflows/`、`docs/UPSTREAM.md` | 缺失 SHA-256/签名清单/SBOM/GPL 对应源码 |
| `AT29` | P0 | 安全集成 | `internal/server`（Tunnel Origin） | 公网身份访问注册/策略/诊断/Manager |
| `AT30` | P0 | 单元 / 并发压测 | `internal/diagnostics`、`pkg/protocol` | 同源计数器重复累加或冲突未标记 |
| `AT31` | P0 | 单元 / 集成 | `pkg/sdk`、`internal/server` | Passive 发探测、Survey 无预算上限或未取消 |
| `AT32` | P0 | 状态机 / 故障注入 | `internal/runner`、`internal/manager` | 首次无旧版伪造回退、人工 Patch 误触发回滚 |
| `AT33` | P0 | 真机 E2E（Android 普通应用权限） | `test/phase0/g03-android-flclash/` | 原 UI 改动、订阅直配失效、未隔离目标凭据 |
| `AT34` | P0 / P1 | 安全审计 / 集成 | `internal/manager`、`internal/server` | 复用审批会话、明文审批、P1 Webhook SSRF 未拦截 |
| `AT35` | P0 | 单元 / 真机 E2E（Mihomo/FlClash） | `upstream/mihomo/`、`test/phase0/g02-mihomo-lifecycle/`、`test/phase0/g03-android-flclash/` | 新建第二节点、放行非回环/域名/`allow-lan`/Funnel、TUN 递归回环、关闭 `observer` 中断转发、重载句柄泄漏 |

---

## 5. 测试编写、构建标签与覆盖率细则

### 5.1 Go 构建标签隔离

| 运行模式 | 构建标签 | 触发方式 | 适用测试类型 |
|---|---|---|---|
| **默认本地 / CI 测试** | 无标签 | `go test -race ./...` | 纯单元测试、Go AST 边界守卫（`test/arch`）、基于 `httptest` / 内存队列 / 临时目录的快速确定性测试 |
| **集成测试** | `//go:build integration` | `go test -tags=integration -race ./...` | Docker Compose 拓扑、受控本地 `tailscaled`、SQLite 并发压测与真实控制平面沙盒联调 |
| **真机端到端测试** | `//go:build e2e` | `go test -tags=e2e ./...` | Android 实机 FlClash APK、Windows x64 实机驱动/服务安装、VPS 真实 DERP 部署演练 |

> **红线**：不带标签的 `go test ./...` 严禁依赖外网、Tailscale 真实账号、Docker Daemon 或人工交互，必须离线秒级完成。

### 5.2 测试编写工程规范

1. **表驱动与独立上下文**：状态机、协议校验、诊断规则（`R01–R15`）与边界条件优先采用表驱动测试（`t.Run(...)`）；所有并发与异步队列测试必须通过 `go test -race`。
2. **零外部副作用与假时钟**：
   - 文件与 SQLite 测试统一使用 `t.TempDir()` 与独立内存/临时库文件；
   - `T77`（时钟偏移/迟到聚合）与 `T80`（DERP 5 分钟确认超时自动回退）必须通过可注入时钟接口测试，严禁在单元测试中使用长 `time.Sleep`。
3. **核心红线必测项**：
   - 凡涉及遥测、队列、日志、导出的包，必须包含构造含 `tskey-` / `token` / 私钥 / 业务载荷的测试输入并断言输出中零明文泄漏（`T40`）；
   - 凡涉及客户端切换目标或 TLS 校验的包，必须验证「换目标不复用旧凭据/队列」与「错误证书拒绝且不降级 HTTP」。
4. **测试数据脱敏**：测试固件、黄金输出与示例日志严禁出现真实用户的 Auth Key、Agent Token、私钥、生产域名或真实公网 IP（使用 RFC 5737 / `.example.com` / 占位符）。

私网面板测试见 [Web 指南](../web/README.md)。默认 Go 测试覆盖鉴权、原子建号、请求限额、
时效与数据隔离。另行构建前端并使用 `integration,observer_web` 标签，在独立的非安全上下文
测试完整浏览器流程。仅在测试进程中模拟 WhoIs。真实 tsnet 和方案 C 公共 CA 验收另行记录。
按 [ADR-0050](adr/0050-private-network-topology.md)，全网拓扑另核对 50 个采集器的非对称可见性、
重名节点、授权轮换、并发读取和公网拒绝。浏览器核对图中总数独立于清单分页，验证同向多来源的
不同路径、原来源的历史目标、失效、窄屏操作和撤销时切换页面。

节点名称和状态按 [ADR-0014](adr/0014-lite-node-presence.md) 验证。复测时同时核对
本机和对端，按稳定 ID 对照 `tailscale status` 的机器名及 JSON 中的在线和密钥字段。
需要区分在线且空闲、离线且密钥已过期、字段缺失和快照过期。只保留汇总。
见[方案 A 节点名称与状态验证记录](../test/phase2/NODE-PRESENCE-2026-12-14.md)。

T15 按 [ADR-0015](adr/0015-lite-link-views.md) 检查单采集端到多个对端的有向关系。
监控与业务方向分开计数，只有单侧快照时反向保持未观测。切换视图、筛选和翻页不得批量读取历史或触发探测。
实网与合成数据的验证范围见[方案 A 有向链路视图验证记录](../test/phase2/LINK-VIEWS-2026-12-14.md)。

按 [ADR-0016](adr/0016-private-collectors.md) 检查 T1、T2、T35、T54、T67、T78 和 AT05 子集。
根模块使用 `go test -race ./...` 覆盖不同节点同名、独立实例、并发申请、过期、重复提交、
授权撤销与入库的顺序、反向缺失与独立过期。`integrations/tsnetserver` 中运行
`go test -race -tags=ts_omit_logtail -mod=readonly ./...`，验证匿名目标核对失败时不会发送凭据，
确认批准、只写上报与原读取端按来源读回。前端测试见[面板说明](../web/README.md)。
用 `go test -race -count=3 -run '^TestFullLiteRosterAndRotation$' ./internal/server`
检查 50 个同名合成来源的独立写入和视角、受限可见性及满额时的实例轮换。
实网用[接入步骤](PRIVATE-RUNTIME.md#多采集器接入)核对原读取端、第二台 Lite 和撤销结果，
参见[方案 A 多采集器接入验证记录](../test/phase2/MULTI-COLLECTORS-2026-12-14.md)。
多台 Lite 的通过记录不证明 Full、Embedded 同核心冲突仲裁、流量计数器去重或全量 AT05 通过。

### 5.3 模块覆盖率最低基线（自 Phase 1 生效）

| 包路径 | 最低语句覆盖率建议 | 说明 |
|---|---|---|
| `pkg/protocol`、`internal/diagnostics` | **≥ 80%** | 协议编解码、幂等键、时钟估计与诊断规则核心逻辑 |
| `internal/manager`、`internal/runner` | **≥ 80%** | 审批校验、HuJSON/ETag 冲突、`T80` 回退状态机与白名单边界 |
| `pkg/sdk`、`internal/server`、`internal/storage` | **≥ 70%** | 非阻塞队列、拨号隔离、Tunnel Origin 路由过滤、SQLite WAL 热备与分批清理 |

> 覆盖率指标用于发现未覆盖分支，严禁通过无断言占位测试或跳过/放宽断言来刷高覆盖率（`AGENTS.md` 第 1 节）。

## Linux Full 原地升级

按 T18、T30、T40、T42、AT06、AT12 与 [ADR-0122](adr/0122-linux-full-upgrade.md)，先验收双版本投影、旧队列和精确升级清单。
`go test -race ./internal/linuxupdate ./scripts/prepare-linux-update ./cmd/observer-migrate` 覆盖跨阶段中断、不可用的时钟、重复恢复、错误身份、签名、混合版本和持续后台检查。
使用既有 `integration,migrationlab` 隔离容器复测 Linux 真实硬链接、文件权限和目录交换。新装和保留原版的已确认迁移各需按[试用升级](../deploy/full/README.md#试用升级)在一次性客机分别核对未确认重启、自然超时、批准和首报。交叉编译或模拟服务无法替代真实停服、身份和业务验证。

在独立环境核对来源后，用 `go run ./scripts/prepare-linux-update -from OLD/SHA256SUMS -to NEW/SHA256SUMS -from-core 1.106.4 -sequence N -issued START -expires END -out UPDATE.json` 生成待审材料。用实际源核心版本、递增正整数和 UTC Unix 秒替换参数，授权不超过 30 天。审核人需先验证两份完整发行物和所有摘要，离线签署包含末尾换行的原始字节。准备命令不持有签名密钥，不生成可信签名。


