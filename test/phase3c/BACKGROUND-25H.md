# Windows Full 后台采集验收（25h）

依据 [PRD](../../PRD.md) D03、D04、T26、T28、T39、T40、T56、T67、AT11、AT14 和
[ADR-0120](../../docs/adr/0120-windows-background-collector.md)。当前处于开发验证。真实服务账号、Windows 开机和整机重启结果须另行记录。

## 同机离线复测

`TestDesktopEchoSelectedDuringApproval` 核对审批状态先于已选中的测量预览送达，两个对端的顺序保持，状态流关闭后丢弃待发预览。`TestDesktopEchoNegotiation` 另用 Go 内存管道验证旧格式、单对端和双对端。

`TestDesktopApprovalThroughFirstSnapshot` 使用内存中的申请、审批和上报服务。首次待批后模拟匿名核验暂不可用，检查未发送带凭据的请求，恢复后核对只启用一次和首份采样。`TestDesktopApprovalPollTemporary` 在模拟时间中核对最小间隔、服务器限流和原有十分钟截止时间。`TestSupervisorServerHoldAndBackoff` 与 `TestSupervisorCancellationDuringServerHold` 单独核对服务退避和停用。

在 Windows x64 的仓库根目录、独立模块分别使用项目指定的 Go 工具链。测试目录和数据都是一次性的。
以下测试不安装服务、不连接现用接收端、不操作用户 VPN。

~~~powershell
go test -race -count=3 ./internal/wincollector
go test ./internal/windowsfull ./internal/winsetup
# 以下跨进程测试与 Full 独立模块使用 Go 1.27.5
node scripts/ci/go-test.mjs servicepipe '-tags=integration,observer_background_lab' -timeout=12m -run '^TestWindowsBackgroundFeedLab$' ./scripts/build-windows-full
Push-Location integrations/tsnetserver
go test -race '-tags=ts_omit_logtail,observer_windows_full' -run 'Background|Desktop|WaitForWriter' .
node ../../scripts/ci/go-test.mjs heartbeat '-tags=ts_omit_logtail,observer_windows_full,integration' -timeout=160s -run '^TestBackgroundThreeIntervals$' .
Pop-Location
Push-Location desktop
go test -race -tags=ts_omit_logtail ./...
Push-Location frontend
npm.cmd test
npm.cmd run build
npm.cmd run test:browser
Pop-Location
Pop-Location
~~~

- 模拟 VPN 迟到、网络失联、审批等待、首次回执、重试和授权撤销。只有收到回执才更新时间。
- 服务控制请求使用通道模拟。检查停止、关机、阻塞超时和有限恢复动作，不能据此宣称 SCM 已执行重启。
- 使用真实 Windows 临时目录、单写入锁和当前测试用户的 DPAPI。测试子进程突然退出，父进程重新取锁、读取合成标记并拒绝另一代目录。此项不验证虚拟服务用户。
- [专用通道](../../docs/adr/0126-windows-collector-feed.md)用两份独立编译的测试程序、实际 Windows 命名管道和双向 PID 核对。核对五种投影、访问范围和读取中途换账号。测试以当前用户的临时管道代替虚拟服务账户与 SCM 的实际授权，不启动 VPN。
- 在接收端已提交、写入端尚未收到回执时让测试子进程退出。恢复后先模拟接收端暂不可用，再检查同批重放、第二批新数据、历史去重与撤销后停报。重启分隔的两个样本不能被计为连续流量。对照[私网收报记录](../../docs/adr/0129-private-report-receipts.md)，重放前后应只有一条，采样和接收时间均保持。收到新样本后才出现第二条，标注会话变化。
- 使用持续运行的正常 30 秒采样器和临时 SQLite。旧授权有效时新申请不能获批，显式交接后四次新上报必须覆盖三个连续区间。逐条核对管理员收报记录与只读接口的采样时间，最早一条须来自本轮，随后三条的采样和接收时间均应推进。合成路径累计发 660 字节、6 包，收 900 字节、9 包，不得发生计数重置或空洞。
- 过期心跳、PID 不匹配、异常字段均须隐藏实时成功状态。申请编号仅由本机管理员原生窗口核对。
- 已安装版本升级在换目录前检查并暂停原有后台服务。仅在新安装或原目录重新核实通过后恢复原有运行状态。已经停用的服务不得自动启用。

## 只读检查

在 64 位 Windows PowerShell 或 PowerShell 7 中，先用合成数据检查脚本本身。单次快照只反映当前状态。默认 30 秒上报周期建议连续观察至少 125 秒，长周期应相应延长并分段核对。

~~~powershell
& ./test/phase3c/check-background.ps1 -SelfTest
& ./test/phase3c/check-background.ps1
& ./test/phase3c/check-background.ps1 -WatchSeconds 125
~~~

脚本不读取配置、凭据和队列，不改变服务或 VPN。只在内存中比较进程与启动时间，检查虚拟服务账号、会话 0、公开心跳和已配置的远程桌面端口。输出不含用户、地址、路径或进程号。

- `service=absent` 表示服务未安装。`unverified`、`unavailable`、`stale` 表示证据不足。远程桌面连接数为 -1 时结果未知，不能据此安排重启。
- 根据[后台进程核对规则](../../docs/adr/0130-windows-collector-core-identity.md)，`checking-core`、`checking-feed`、`checking-receiver` 分别表示核对 Full 进程、读取本机状态、核对接收端。退避时保留尚未通过的步骤。三种状态均不能作为待批或新上报的证明。检查「核对申请」只在 `pending` 时出现，已有授权未完成交接时不得提前撤销。
- `continuouslyReporting` 要求整个观察期只有单个采集器、桌面已退出、VPN 进程相同、连续心跳有效且本地回执至少推进三次。单次快照无法证明连续运行。若中途重启，应看到实例改变并在恢复后另起一次连续观察。
- `reportingAfterInstanceChange` 只说明在一次进程更替前有连续的新回执、更替后又观察到至少三次回执推进。期间允许服务短暂缺失，不能出现第二个采集器、桌面、VPN 进程更替、时钟倒退或超过 60 秒的观察缺口。默认周期可用 `-WatchSeconds 300` 覆盖前后两段。服务的有意重启也会触发同样结果，须另核对异常注入和 SCM 事件。
- `bootToCurrentInstanceSeconds` 表示本次启动与当前后台实例创建之间的秒数。负值为未知。该差值和会话 0 都不能单独证明未登录或自动启动。
- 本地回执可能来自离线补传。必须另外检查接收端同一授权的采样时间和接收时间都在推进，采样仍在有效期内，队列排空后有新的连续区间。历史补传不得被认作刚采到的样本。

### 可选的异常退出旁证

只有在授权覆盖本轮受控进程异常测试和系统事件读取时，才添加 `-CheckCrashLog`。这个参数不会触发故障或重启。测试人员单独发起异常动作，采集器之外的进程必须保持不变。

~~~powershell
& ./test/phase3c/check-background.ps1 -WatchSeconds 300 -CheckCrashLog
~~~

脚本先核对本轮只有一次有效进程更替、前后都有持续上报、VPN 进程未变。满足条件才在观察时段内按[事件筛选条件](https://learn.microsoft.com/en-us/powershell/scripting/samples/Creating-Get-WinEvent-queries-with-FilterHashtable)读取最多两条服务控制管理器的 [7031 事件](https://learn.microsoft.com/en-us/troubleshoot/exchange/administration/frontend-transport-service-terminate-run-set-servercomponentstate)，仅匹配后台采集服务的显示名。只返回固定的 `crashEvent` 状态。

- `matched` 要求只有一条且出现在最后观察到旧进程和新进程启动之间。还应核对本轮故障操作和恢复动作，不能凭事件断言系统已成功拉起新进程。
- `not-checked` 未查询。未找到、存在多条、时间不符、无权限或来源不符时均无肯定结论，不得作为异常恢复通过的证据。自测只用构造的事件，不查询本机日志。

## 与接收端核对

仅在支持 [ADR-0129](../../docs/adr/0129-private-report-receipts.md) 的私网接收端，用管理员账号打开「采集器 → 对应采集器 → 上报详情 → 最近四次采样」。选择本机核对过的申请对应的采集器，以免混入同名设备或旧授权。查询仅在点击时进行，刷新页面上其他数据显示不会刷新这四条。需要新记录时点「更新采样记录」。关闭详情后记录从面板清除。

1. 启动前记录一次查询时间与最晚采样时间，确认采集端和接收端时钟可比。时钟不可信时先核对时钟，禁止用两端时间差推断链路时延。
2. 首报后等三个完整上报周期，再取一次。只核对同一采集会话内连续产生的新样本，最老一条也应晚于本轮测试起点。要求采样与接收时间按周期推进、队列恢复、没有新增丢弃或采样失败。离线积压可以在几秒内补传多条旧样本，不能据此通过。
3. 同时对照本机脚本。开机用例须有本轮系统启动时间、无人手动启动、会话 0 和单一实例的证据。故障用例须看到采集进程变更、VPN 进程不变，再核对新实例产生的记录。面板的会话变化本身不能证明服务恢复或系统重启。
4. 记录仅限最近七天内保留的快照。缺失、乱序、复用旧批次、无法区分补传或授权切换都不能计为通过。检查历史仍可查询，同一时段与方向没有两份计数。不导出身份、原始诊断、请求或带地址的屏幕截图。

## 实机验收次序

仅使用有可还原快照、独立控制台和有效维护窗口的验证设备。提前核对无未保存工作、无正在使用的会话。
独立验签和实机操作必须分别有授权。正式客户端未完成验证前不升级其他设备。

1. 记录现有 Full 版本、节点与地址是否匹配、网络业务、旧采集器最近三次回执、服务启动方式与历史可查询范围。不得记录具体节点、命令行、令牌和网络地址。不接管旧用户目录。
2. 核对本轮重新签发的 Full 核心、恢复程序与桌面组件。现有 25g 或更早核心没有服务专用读取能力。仅更新桌面时应提示需要更新核心，不应启动后台安装。实际更新网络核心前要单独批准可中断的维护窗口并备份，准备回退。核实服务进程、身份、地址、无人值守、业务和原上报均恢复后才能继续。核对后台服务尚不存在。若存在旧采集器，先按既有启动方式正常停止，保留配置。同一个节点只能有一份有效同类授权。
3. 在「监控采集」启用后台服务，复核原生窗口的目标。检查服务账户为虚拟服务账号、启动类型自动、服务路径精确、仅一个后台实例。用「核对申请」和接收端核对设备与申请。已有同节点、同模式授权时，使用面板的旧授权入口核实记录。跳转只定位，停止旧进程也不会释放授权。必须先得到对旧授权处理的单独批准，再撤销旧授权、批准新申请，禁止以重复授权绕过。撤销不删历史，旧进程恢复上报需要重新批准。未审批前确认没有首报。
4. 退出桌面窗口及托盘。连续核对至少三轮新批次、当前采样时间、连接与收发增量，确认不是仅重放历史。检查客户端时间戳与接收端实际落库。停止后无新增样本，恢复后沿用同一后台身份。
5. 单独授权后正常重启。先从独立控制台和接收端确认服务自动启动和新上报，再登录桌面。若系统自动登录，不把重启后在线当成无人登录证明，另验没有桌面实例时的上报。
6. 仅在核验后台服务进程、隔离影响并获授权后模拟这一个进程异常退出。确认 SCM 启动了新实例，授权不变，未确认批次可重放。后台服务重启不得重启 VPN，身份、网络和历史均须保持。
7. 仅在合成接收端测试拒绝与撤权。拒绝后不能继续采样或自动领取新的授权。撤销服务本身不会撤销服务端授权，二者分别核对。

无法批准、绑定不符、回执陈旧或重启未恢复时停在当前检查点，保留旧目录和授权记录。若旧授权已被撤销，不得用旧凭据恢复，须重新申请并经人工批准。
