# BusyBox 上的 Observer Full

适用于 Linux ARM64 的私有开发包。只支持已经审查的 BusyBox rcS、rcK 和 S98tailscale 布局。无需 systemd。
依据 PRD 的 U02、D02、T18–T22、T26、T40、T42、T54、T66、T78 和 ADR-0136。

**远程管理依赖当前 Tailscale 时，只做准备和检查。** 真正接管会短暂中断 VPN。
请先验证独立串口或物理控制台、系统备份和恢复办法，保存工作并安排维护窗口。
不能经由即将被切断的连接做试用。不要删除原版、旧状态、备份或启动链接。

## 1. 准备程序

从可信构建机取得 `observer-full-linux-arm64-busybox-managed.zip`，通过另一条可信渠道取得整包 SHA-256。
开发包没有公开发行签名。管理员先在自己的私有目录核对摘要，通过后才解压并执行。
暂存目录必须不存在。示例中的摘要需替换。

```sh
set -eu
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
umask 077
file=observer-full-linux-arm64-busybox-managed.zip
test "$(id -u)" = 0
test -f "$file" && ! test -L "$file" || exit 1
test "$(sha256sum "$file" | awk '{print $1}')" = '替换为已独立核对的完整摘要'
mkdir /opt/.observer-busybox.stage
unzip -q "$file" -d /opt/.observer-busybox.stage
cd /opt/.observer-busybox.stage
chmod 700 observer-migrate
./observer-migrate prepare
/opt/observer-busybox/observer-migrate plan
```

`prepare` 只放置程序和私有事务目录，保留已核对相符的离线安装。
若该机尚无离线目录，会从嵌入的同一份 ZIP 放置程序。要求目录位于持久本地文件系统并支持不覆盖改名和原子交换。
旧目录不匹配、安装中断或有旧事务时，保留现场并先检查。不要用覆盖解压来修复。
`plan` 只读检查正在运行的原版、启动设置、节点和策略，不发送登录申请。
使用原版的普通终端角色，固定端口 41641 和标准文件状态。自定义角色、密封状态或启动脚本不兼容时保持原 VPN。

## 2. 在独立控制台试用

以下步骤只在维护窗口内执行。每条命令都应确认结果。新终端需要重新设置 `op`。

```sh
op=/opt/observer-busybox/observer-migrate
"$op" status
```

根据原版版本只选一行。先独立确认现有业务可以使用。启动时限为 15 分钟，包含登录和业务复查。

| 原版 | 开始试用 |
| --- | --- |
| 受支持的 1.106.4 | `"$op" begin --recovery-console --baseline-verified --relogin` |
| 与 Full 匹配的 1.106.6 | 先运行 `"$op" plan --preserve`，通过后运行 `"$op" begin --recovery-console --baseline-verified --preserve` |

- 独立登录时，按本机打印的命令使用私密终端登录同一 Tailnet。不要把授权信息写入日志。以管理台确认的新设备标识执行 `"$op" verify RUN_ID EXPECTED_NEW_NODE_ID`。
- 保留身份时，不要登录。核对节点和地址没有变化，执行 `"$op" verify RUN_ID --same-node`。
- `RUN_ID` 为当前 `status` 显示的事务号。确认日常入口、双向通信、DNS 和路由都正常后再执行 `"$op" confirm RUN_ID --business-verified`。
- 未确认重启、超过期限、关键步骤失败会触发恢复。确认后由原有引导顺序启动 Full。保留文件和日志，后续人工回退使用 `"$op" rollback RUN_ID --recovery-console`。如果原文件被改动、看到 `console-required` 或核验失败，停止重试，在独立控制台检查原始环境和备份。不要强行覆盖状态或同时启动两套核心。
- 回退到原版不会注销独立登录产生的新节点。独立核对连接恢复后，在管理台处理不再需要的测试身份和采集授权。不要退出原节点。

## 3. 开启监控

在已确认的 Full 上由管理员建立专用无交互账号。已存在时先核对账号和组，不能复用其他业务的账号或组。
仅当二者均不存在且固件支持对应 BusyBox 参数时创建。

```sh
addgroup -S observer-full
adduser -S -D -H -G observer-full -s /bin/false observer-full
```

从已配对的接收端获取目标的 Tailnet 地址、稳定节点标识和网络标识。核对目标后运行以下命令。用实际值替换大写占位符。

```sh
op=/opt/observer-busybox/observer-migrate
"$op" monitor join SERVER_IP SERVER_NODE_ID TAILNET_ID
"$op" monitor status
```

默认使用核实后的 Tailnet IPv4 和 8080 端口。使用可信域名证书时，在申请命令末尾加 `--https DOMAIN`，仍须提供 Tailnet 地址。
不要填登录链接、Auth Key 或 Agent Token。只在已配对的面板核对目标设备和申请编号后批准。
申请会自动等待审批，通过后开始采样。上报由独立账号运行，使用专用私有队列。禁止复制凭据或重用其他目标的目录。

`monitor status` 显示启用状态、审批等待和**本次进程**最近一次已确认的回执时间。进程运行不保证入库，需对照接收端首报和最新样本。
若显示 `waiting-for-core`，表示核心仍在启动或等待重试。只有重新核验通过，才会恢复就绪状态。
若回执显示 `unconfirmed`，请先核对审批结果和接收端状态，不要重复发起申请。若停用后仍提示原进程在运行，请待其退出后再次检查。
断报会按原有持久队列和限额恢复。暂停使用 `monitor off`，恢复使用 `monitor on`，两者均不切换 VPN。
暂停不撤销服务端授权。确认后启动的采集会随设备开机恢复。切换接收端需要独立的重新绑定流程，不能直接更改本机记录。
