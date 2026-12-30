# ADR-0126 Windows Full 后台服务使用专用只读采集通道

2026-12-30。依据 [PRD](../../PRD.md) D03、D04、T17、T26、T28、T39、T40、T45、T56、T67、T78、AT11、AT14。
补充 [ADR-0120](0120-windows-background-collector.md)。限开发和隔离验证，实际安装和无人登录验收另行批准。

## 问题

固定 Windows 上游的 [ipnserver](https://github.com/tailscale/tailscale/blob/bd219a1824803eebe7d61aa7454d94c684f2d22d/ipn/ipnserver/server.go)
会把普通 LocalAPI 请求的调用用户告知 [LocalBackend](https://github.com/tailscale/tailscale/blob/bd219a1824803eebe7d61aa7454d94c684f2d22d/ipn/ipnlocal/local.go)。
后台服务是独立 SID。跨用户查询可能被拒绝，也可能触发重新选择用户配置。只发 GET 并不足以证明无副作用。
不能放宽这条检查、用交互用户的令牌或改用 LocalSystem 运行采集器。

## 设计

- 桌面在本用户上下文检查 Full 能力，原有 LocalAPI 权限、路由和账号选择逻辑不变。旧核心仍能桌面采集。
  只有新版 Windows Full 核心、原有无人值守设置已开启且管理员明确启用服务时，才有后台数据。
  缺少能力时提示阶段，禁止服务回退到交互管道。不会自动启用无人值守。
- 核心使用本机受保护的专用命名管道。其 [访问控制](https://learn.microsoft.com/en-us/windows/win32/ipc/named-pipe-security-and-access-rights)
  只给系统与指定虚拟服务 SID 访问，后者没有创建管道实例的权限。
  按 [客户端进程](https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-getnamedpipeclientprocessid)
  和 [SCM 运行中状态](https://learn.microsoft.com/en-us/windows/win32/api/winsvc/nf-winsvc-queryservicestatusex)
  复核服务、账号及启动路径，采集器反向核对 Full 进程及所属服务。管理配置由管理员写入，服务只能读。
- 每条请求只有固定的操作码和本次本机配置代次，不接收任意 URL、参数、路径、任意对端或写入指令。
  在投影前后均核实同一接收端、网络、本机身份、授权代次和无人值守状态。服务仅获得运行及控制端范围、本机与可见设备的必要状态、
  指定接收端的直接归属证明及原有被动计数。禁止导出密钥、登录链接、完整配置、用户资料、设备公钥、外网端点。
  保持逐连接的接收端验证与单独上报审批。投影仅使用已有快照，限并发、时限和响应大小，不在数据面或核心锁内进行管道 I/O。
- 补丁仅加入 Windows Full 专用构建链，保留既有签名包的有序记录和回退路径。旧签名不能证明新增能力。
  新完整包必须重新构建和验签核心、首次安装 MSI 与配套组件，不能只发布新的桌面入口。

## 必测

验证其他账号或进程、过期或切换身份、未启用无人值守、错误代次、共享节点、非归属地址、请求越界均不返回数据。
通过合成夹具核对后台管道的五种只读请求与上报解析一致，复核管道占用、退出和重连。实机验收仍按
[后台验收清单](../../test/phase3c/BACKGROUND-25H.md)单列，不能用模拟用户替代虚拟服务账号的验证。
