# ARM64 BusyBox 上离线安装 Linux Full

依据 PRD D02、D04、U02、T18–T27、T30、T40、T42、T54、T78 和 ADR-0135。仅供私有开发验证。

适合已经用 Tailscale 远程管理、暂不切换网络的 ARM64 设备。安装结果是独立的程序目录。
保留原版守护进程、节点、启动项和配置。不依赖 systemd，不会新建节点或自动开始上报。
不要从这份包中单独运行网络程序操作原客户端。

## 首次放置

在可信构建机运行 `go run ./scripts/build-linux-full -busybox-dir arm64-review`。取新目录中的
`observer-full-linux-arm64-busybox.zip` 并通过可信渠道另行核对完整 ZIP 的 SHA-256。
内部 SHA256SUMS 用于检查文件完整性。当前开发包没有正式发行签名。

在管理员私密终端，先核实当前目录中 ZIP 为自己控制的普通文件，替换下方摘要占位符后执行。
安装目录和暂存目录必须均不存在。要求 /opt 是本机可信目录，文件系统支持不覆盖改名。

```sh
set -eu
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
umask 077
zip=observer-full-linux-arm64-busybox.zip
expected=REPLACE_WITH_VERIFIED_SHA256
stage=/opt/.observer-full-arm64.stage
test "$(uname -m)" = aarch64
test "$(id -u)" = 0
test "$(stat -c '%u:%g:%a' /opt)" = 0:0:755
test ! -L /opt
test ! -e /opt/observer-full
test ! -L /opt/observer-full
test -f "$zip" && test ! -L "$zip" || exit 1
test "$(sha256sum "$zip" | awk '{print $1}')" = "$expected"
mkdir -m 700 "$stage"
unzip -nq "$zip" -d "$stage"
cd "$stage"
sha256sum -c SHA256SUMS
chmod 700 bin/tailscaled bin/tailscale bin/observer-agent-full bin/tailnet-observer
./bin/tailnet-observer check
./bin/tailnet-observer prepare
/opt/observer-full/bin/tailnet-observer status
```

准备失败时不要覆盖、清理或反复运行。先核对两个目录的内容。已有安装只需用
`/opt/observer-full/bin/tailnet-observer verify` 复查。安装入口拒绝替换目录，也不执行登录或切换。

## 功能边界

交付文件含打过 Observer 补丁的 tailscaled、配套 tailscale、observer-agent-full 和离线管理入口。
网络核心版本为 1.106.6，采集器和安装入口的 Observer 版本见 BUILD.txt。
安装不读取原版身份文件，不接入原版套接字，不启用启动服务或管理端口。
不包含 x86_64 迁移工具、自动回退、图形桌面和接收端。
不能据此认定支持 BusyBox 上的在线迁移、开机自启或 Full 监控。
切换前还需要与当前 VPN 无关的控制台、可恢复备份、维护窗口，以及针对目标系统的权限、登录和恢复验证。
只凭远程通路可用或已有 TUN，不能判断具备切换条件。
