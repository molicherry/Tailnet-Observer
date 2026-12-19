# 方案 C 跨主机 HTTPS 测试

Windows Lite 通过同一 Tailnet 访问 Linux 临时节点上的 HTTPS 服务。测试复用
[方案 A 的自动配对](SCHEME-A-FIELD-TEST.md)，一次只验证一个地址族。测试不会申请证书、
修改 DNS、开启公网监听或改变现有 VPN 配置。仓库依据为 ADR-0009 和 PRD
D06、T40、T54、T75、AT01、AT23、G05、G07。

[双栈实测记录](../test/phase2/SCHEME-C-2026-12-14.md)列出运行身份、逐项结果和未覆盖条件。

## 申请证书前

**公开信任证书中的域名和 SAN 可能永久留在证书透明度（CT）公共日志中。**
撤销或停用证书不会消除历史记录，公共 DNS 记录也可能被查询。请选择适合公开的自有域名。
建议使用专用测试证书。请勿把私钥、登录链接、配对行、令牌或终端截图发给他人。

## 准备 Linux

1. 使用专用的普通 Linux 账号，或选择下文的临时身份流程。普通账号模式下 Talus 的 SSH 连接以该账号登录。
   Talus Connect 0.4.0 会把 root 会话降到共享账号 `nobody`，这两种身份都不能加载
   测试私钥。请勿扩大私钥权限。若只有普通 SSH 可用，见下方双终端流程。
2. 预置与 Windows 同一测试包的 Linux 程序。自动配对按[方案 A 的首次准备](SCHEME-A-FIELD-TEST.md)
   核对摘要、路径与文件权限，使用普通账号的 `0700` 规则。旧版接收端不支持 C。
3. 将完整证书链和匹配的私钥放在下表指定位置。仅使用普通文件，不接受软链接或硬链接。
   工具只使用系统信任根，运行环境不能设置 `SSL_CERT_FILE` 或 `SSL_CERT_DIR`。
   证书须在有效期内、可用于服务器认证，且被 Windows 和 Linux 的系统信任库接受。

| 路径 | 所有者与权限 |
|---|---|
| `/etc` 和 `/etc/tailnet-observer` | root 所有，组和其他用户不可写 |
| `/etc/tailnet-observer/field-c` | 测试账号所有，`0700` |
| 目录内的 `fullchain.pem` | 测试账号所有，`0400` 或 `0600`，叶证书在前，最多 256 KiB |
| 目录内的 `privkey.pem` | 测试账号所有，`0400` 或 `0600`，最多 64 KiB |

在 Linux 上用同一账号运行预检。示例使用占位域名和解压后的文件名，运行时换成实际值。
命令只检查本地证书、域名、密钥配对和权限，不申请登录或启动监听。

```sh
./observer-check-linux-amd64 field-cert-check observer.example.com
```

## 已有受信 root 终端的临时身份

依据 [ADR-0019](adr/0019-transient-field-identity.md)，Talus Connect 0.6.0 与新版同批测试包
支持下述替代流程。只用于已经具备受信 root 连接的测试主机。请勿为此开启 root 登录。
需要 systemd 的动态用户、运行时目录、凭据加载、`setpriv` 和允许执行测试文件的 `/tmp`。
不要把证书私钥、账号授权信息或任何配对消息放进测试包、终端记录或插件附件。

在 Linux 本机验证公开证书后，由管理员让 systemd 在短期服务中加载现有的完整链和私钥。
示例路径为占位符，只在本机调整。先确认没有同名账号、组、目录或服务。

```sh
systemd-run --quiet --collect --unit=observer-field-identity \
  -p DynamicUser=yes -p User=observer-field -p Group=observer-field \
  -p RuntimeDirectory=observer-field -p RuntimeDirectoryMode=0700 \
  -p RuntimeMaxSec=45min -p PrivateNetwork=yes -p PrivateDevices=yes \
  -p NoNewPrivileges=yes -p UMask=0077 \
  -p LoadCredential=fullchain.pem:/private/example/fullchain.pem \
  -p LoadCredential=privkey.pem:/private/example/privkey.pem \
  /bin/sh -ec 'cd /run/observer-field &&
    /usr/bin/install -m0400 /run/credentials/observer-field-identity.service/fullchain.pem fullchain.pem &&
    /usr/bin/install -m0400 /run/credentials/observer-field-identity.service/privkey.pem privkey.pem &&
    exec /usr/bin/sleep 2600'
```

核对服务已经运行且主进程的 UID 和 GID 与 `/run/observer-field` 一致。两者必须相等，
位于 61184–65519。目录必须为 0700，两个文件须归该用户所有，权限 0400，无链接。
使用 Windows 的 `-CheckOnly` 取得确切远端文件名，核对文件摘要。管理员将这个测试文件
设为 root 所有，组设为刚才核对的动态 GID，权限 0710，只允许单个硬链接。
在 Linux 的 `/` 目录进行以下预检。变量 `uid` 为核对过的动态 UID，`binary` 为已验证的绝对路径。

```sh
/usr/bin/setpriv --reuid="$uid" --regid="$uid" --clear-groups --no-new-privs --reset-env \
  "$binary" field-cert-check-c observer.example.com
```

预检通过后按下一节运行 Windows 自动配对。专用身份仅执行 `field-host-c`，
拒绝没有域名的方案 A 配对。任一环节失败都不能将密钥交给 nobody。
试验结束后立即停止 `observer-field-identity.service`，确认运行时目录、凭据副本及临时节点
均已清理，并收回测试文件的动态组访问权限。不得把本机 ACME 原始证书当作临时文件清理。

## Windows 自动配对

使用已登录的官方 Tailscale Windows x64 客户端、Node.js 24+ 和 Talus Connect 0.4.0。
确认 SSH 主机密钥、终端不录制、允许新增临时节点和访问其 Tailnet TCP 8080。
只在可信的设备和网络运行。快照包含本机与可见对端的节点标识、地址及路径状态。

从解压目录运行以下命令。域名只填写小写 ASCII 主机名，国际化域名用 A-label，
不含协议、端口、路径或通配符。客户端从 SSH 配对取得实际拨号 IP，无需为临时节点修改 DNS。

```powershell
$field = @{
    ServerId = [long](Read-Host 'Talus 服务器编号')
    ServerName = Read-Host 'Talus 服务器名称'
    PluginDir = Read-Host 'Talus Connect 插件目录'
    HttpsDomain = Read-Host '自有证书域名'
}
.\start-field-auto.ps1 @field -CheckOnly
```

本地预检会核对程序摘要、插件入口和参数，打印预期远端程序路径。它不会接触服务器。
Linux ARM64 需在上面的参数表中添加 `LinuxArch = 'arm64'`。确认准备完成后发起一次测试。

```powershell
.\start-field-auto.ps1 @field
```

在本机浏览器核准同一 Tailnet 的临时 `observer-server`。若管理员启用了设备审批，
还需批准新设备。看到清理确认、`PASS` 和退出码 0 后，另起一轮验证 IPv6。

```powershell
.\start-field-auto.ps1 @field -IPv6
```

每轮最多 20 分钟，授权最多 10 分钟。两端同一地址族不可用时该轮失败。
省略 `-HttpsDomain` 会选择原方案 A，不能作为 C 的重试方式。

## 手动双终端

在可信专用账号的 SSH 终端运行 `./observer-check-linux-amd64 field-host`。
在 Windows 的 PowerShell 运行以下命令，IPv6 另加 `--ipv6`。

```powershell
.\observer-check-windows-amd64.exe field-send --https observer.example.com
```

按[双终端流程](SCHEME-A-FIELD-TEST.md)交换请求、响应、指纹与重启码。只在核对过的
终端操作。手动模式的 Windows `PASS` 不代表清理完成，仍需在 Linux 输入 `quit`，
确认临时节点注销、数据库和目录删除、程序正常退出。测试不删除预置证书和程序。

## 验收记录

| 检查 | 每个地址族分别记录 |
|---|---|
| C1 身份与通道 | 域名与地址族绑定成功，Windows 校验 Tailnet、节点、网卡、路由和实际连接，Linux 逐请求核对 WhoIs |
| C2 TLS | 指定 Tailnet IP 直拨，保留 Host、SNI 和端口，使用系统根校验证书链和域名 |
| C3 数据与权限 | 注册、快照回执、独立读令牌读回成功，上报令牌和错误令牌均不能读 |
| C4 重放与恢复 | 重复提交不刷新首次接收时间，重开监听和 SQLite 后通过新 TLS 连接先读取再重放 |
| C5 收尾 | 确认本次临时节点、目录和进程已清理，原客户端仍在线 |

失败时先区分 Linux 本地预检、节点批准、路由与 TLS。保持 HTTPS，不放宽证书、
网卡或身份校验。不要对现有系统客户端执行 `logout`。只记录地址族、阶段、结果和
脱敏错误。离线负例覆盖域名错误、过期、不受信任、重启后更换签发者和 HTTP 重定向，
这些结果不能代替实网验证。一次通过也不能证明 DNS、Tunnel、长期运行或整个 G05、G07 通过。
