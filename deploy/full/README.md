# Linux Full 开发验证包

依据仓库 PRD v1.4 的 D02、D04、T18–T27、T35、T40、T42、T54、T66–T68、T78、AT01–AT06、AT12 与 ADR-0021。
本包是 Tailnet Observer 的开发构建。它基于修改过的 Tailscale 开源核心，不是 Tailscale 官方发行版。
仅在可恢复的 Linux x86_64 测试机验证。未完成真实 TUN、迁移回退、互通和性能验收。
不含服务端升级、登录凭据、域名、可复用的节点身份或公网回退。

## 验证来源

从可信构建机取得 ZIP 整体 SHA-256，核对后在全新目录解压。执行 `sha256sum -c SHA256SUMS`。
包内摘要只能检测损坏，不能证明发布者身份。`BUILD.txt` 包含上游 commit、补丁摘要和构建依赖。
原始许可与第三方清单见 `licenses/`。本包仅供私有开发验证，重新分发前需完成发布许可与签名核对。

## 新测试机使用 systemd

先准备 Linux 内核 TUN、systemd、iproute2、procps、CA 根证书、适用的防火墙工具和独立救援控制台。
以下命令由本机管理员分步执行。仅在确认使用新测试机且没有冲突时执行安装。
从当前解压目录运行 `sh ./preflight.sh`。检查会拒绝正在运行或仍将自动启动的原客户端。
如果有旧身份或旧目录，先阅读下方迁移说明。下面的安装步骤只适用于全新的目录和账号。

```sh
set -eu
test ! -e /opt/observer-full && test ! -L /opt/observer-full || exit 1
test ! -e /var/lib/observer-tailscaled && test ! -L /var/lib/observer-tailscaled || exit 1
test ! -e /var/lib/observer-agent-full && test ! -L /var/lib/observer-agent-full || exit 1
for unit in observer-tailscaled.service observer-agent-full.service; do
  test "$(systemctl show "$unit" -p LoadState --value)" = not-found
done
sh ./preflight.sh
useradd --system --user-group --no-create-home --home-dir /var/lib/observer-agent-full --shell /usr/sbin/nologin observer-full
install -d -o root -g root -m 0755 /opt/observer-full
install -d -o root -g root -m 0700 /var/lib/observer-tailscaled
install -d -o observer-full -g observer-full -m 0700 /var/lib/observer-agent-full
cd /opt/observer-full
```

在 `/opt/observer-full` 内用管理员账号重新解压**同一个已验证的 ZIP**，确认所有文件仅管理员可写。
请勿复制整个下载目录。再次执行以下检查后，仅启动 VPN。暂不设为开机自启。

```sh
set -eu
cd /opt/observer-full
sha256sum -c SHA256SUMS
./preflight.sh start
install -m 0644 systemd/observer-*.service /etc/systemd/system/
systemctl daemon-reload
systemctl start observer-tailscaled.service
./bin/tailscale up
```

在官方页面完成登录和审批。不要把认证链接、授权码或状态文件复制到工单、终端历史或 CI。
从管理端核对稳定节点 ID 和 Tailnet ID。替换下文的大写参数，均为标识或路由参数。
检查、申请、启动由不同步骤完成，首次检查和申请都以采集账号执行。

```sh
cd /opt/observer-full
runuser -u observer-full -- ./check-full.sh NODE_ID TAILNET_ID
runuser -u observer-full -- ./bin/observer-agent-full full-join /var/lib/observer-agent-full SERVER_IP SERVER_NODE_ID TAILNET_ID
```

服务端需使用本分支的私网运行包。默认方案 A 使用已核实的 Tailnet IPv4。方案 C 在申请命令末尾加
`--https DOMAIN`，用相同的 Tailnet IP 固定拨号并校验自有域名和公共 CA。所有路径均不需要额外公网入口。
在管理员看板核对设备、Full 模式和完整申请 ID，10 分钟内批准。若已超时请按新申请处理，保留原目录并核对目标。
看板导出的命令适合非 root 用户前台验证，使用该用户的专用主目录。与本节的 systemd 注册方式二选一。

```sh
runuser -u observer-full -- ./bin/observer-agent-full full-check /var/lib/observer-agent-full
systemctl start observer-agent-full.service
```

`full-check` 只检查本机写入配置，`full-inspect` 验证本机核心与身份。两者都不能证明服务端可达。
实际检查需等待看板显示上报，至少两次连续采样后查看有向链路历史，分别核对收发字节和包数。
停止 `observer-agent-full.service` 应保留 `observer-tailscaled.service` 和业务连接。
只有验证通过后才按需设置开机启动。不要将采集器加入管理员组或设为 VPN 的 operator。

## 隔离 Docker 验证

在解压目录内操作，使用新的 Compose 项目名和空卷。需要 Docker Compose v2、Linux TUN 与本机管理权限。
仅核心容器取得 `NET_ADMIN`、`NET_RAW` 和 TUN。VPN 路由只服务该网络命名空间，不接管宿主网络。
采集容器以 UID 10001 运行，不增加能力，只共享核心网络命名空间和 LocalAPI 套接字目录。
只读挂载不能限制 Unix Socket 的请求方法，须保留独立 UID 和上游 LocalAPI 权限检查。
不要接入宿主套接字、已有 VPN 状态或 Docker 管理接口。测试镜像使用 Debian bookworm-slim，
首次构建需要受信任的镜像源和包源。

```sh
docker compose --profile monitor config --quiet
docker compose --profile monitor build
docker compose up -d core
docker compose exec core tailscale up
docker compose run --rm collector full-inspect NODE_ID TAILNET_ID
docker compose run --rm collector full-join /var/lib/observer-writer/profile SERVER_IP SERVER_NODE_ID TAILNET_ID
```

在管理端单独批准 Full 后执行 `docker compose --profile monitor up -d`。用 `docker compose stop collector`
单独停采，复核核心仍可通信。重建核心容器后同步重建采集容器以重新关联网络命名空间。
`docker compose --profile monitor down` 停止测试服务并保留卷。临时身份要按授权在管理端撤销。
不要将本示例接入现有生产项目或公开端口。

## 旧客户端与回滚

1. 在独立控制台记录旧服务名、版本、是否启用、稳定节点和 Tailnet 标识以及既有业务基线。保留原版软件。
   只记录核对结果，避免记录原始状态、地址、密钥或登录信息。远程唯一连接是被迁移 VPN 时停止操作。
2. 先做受保护的状态与配置备份，确认可恢复。核对原版状态后端、版本、TPM 或其他加密方式。
   **当前包不自动导入旧身份。** 缺少已验证的兼容矩阵时保留原目录不动，按新节点重新登录并重新审批。
   若业务要求稳定身份完全不变，停止迁移。请勿让两个核心同时使用同一状态目录。
3. 仅在独立授权的维护窗口，由本机管理员停止原服务并防止自动重启，完成一致性备份。
   运行预检。确保原客户端不再使用设备或套接字后，才能在独立目录启动本包。任何冲突都应中止。
4. 登录后核对预期身份、原有访问权限、普通应用双向通信、路由与名称解析。重启后再核对，
   停止采集并重复通信验证。新节点不能直接继承原有授权和历史。
5. 任意一步失败，先停新采集器，再停新核心，确认设备与套接字已释放，恢复原客户端的启用状态并启动。
   使用原目录，只有在旧状态确实损坏且备份已验证时才由管理员恢复备份。核对原身份和业务。
   保护新旧状态和备份，按授权撤销不再使用的测试节点与采集授权，禁止直接删除旧状态。
