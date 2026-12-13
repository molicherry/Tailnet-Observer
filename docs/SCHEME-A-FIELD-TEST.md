# 方案 A 跨主机测试方案

**Windows x64 采集，Linux 接收。** 目标是验证同一 Tailnet 内两台真实机器之间的身份核验、
快照入库、读写权限、重复投递和服务重连。预计 10～15 分钟。两端从启动起各限时 20 分钟，
Linux 登录授权限时 10 分钟。本轮使用临时节点和临时数据库。

## 优先使用自动配对

有 Talus Connect 0.4.0 专用适配器时，Windows 一次启动即可。你在系统浏览器中核对并
批准同一 Tailnet 下的临时设备 `observer-server`。如启用了设备审核，还要完成管理台审批。
程序自动完成配对、校验、重开、重放和清理。看到 `PASS`、退出码为 0，并核对原客户端
仍在线后，本轮通过。无需在两个终端之间复制任何内容。未安装适配器可使用下文手动流程。

### 首次准备

- 在可信 Windows 设备上安装官方 Tailscale 并登录，准备 Node.js 24 和带有
  `server/field-terminal.mjs` 的可信 Talus Connect 插件目录。插件与其私有配置不随测试包分发。
  在插件本机配置中开启 SSH。需要 `servers:read`、`servers:terminal` 和目标服务器权限。
  核验 SSH 主机密钥，并确认没有额外终端录制。测试按仓库 PRD D06、T40、T54、
  AT01、AT23 和 ADR-0008 执行。验证自有域名 HTTPS 请使用[方案 C 指南](SCHEME-C-FIELD-TEST.md)。
- 测试包中的 `start-field-auto.ps1` 在本机校验 Windows、Linux 文件及各自的 SHA-256。
  使用下方命令加上 `-CheckOnly` 可离线核对文件并打印远端路径，不会连接服务器。
  Linux 默认为 amd64，arm64 需追加 `-LinuxArch arm64`。
- 仅首次或更换 Linux 程序时，由操作者在可信服务器上准备与所示路径相同的二进制。
  路径以 Linux 程序 SHA-256 的前 12 位小写字符结尾。使用可信上传方式，核对完整摘要，
  禁止覆盖已有文件。普通 SSH 账号要求该文件归当前账号与其主组所有，权限为 `0700`。
  若 Talus 登录账号为 root，文件需为 UID 0、GID 65534、权限 `0710`，并有
  UID 65534 的 `nobody` 和 `/usr/bin/setpriv`。程序以受限身份运行，不修改系统 Tailscale。
  两种方式都要求单个普通文件、无链接，且该目录允许执行。受限环境请保留原安全设置，改用手动流程。

### 每次复测

从解压目录执行。只填写服务器编号、名称和本机插件目录，不要在命令或聊天中提供任何密钥。

```powershell
$serverId = [long](Read-Host 'Talus 服务器编号')
$serverName = Read-Host 'Talus 服务器名称'
$pluginDir = Read-Host 'Talus Connect 插件目录'
.\start-field-auto.ps1 -ServerId $serverId -ServerName $serverName -PluginDir $pluginDir
```

程序通过已验证的专用终端启动 `field-host`。本机只允许打开官方登录站点的设备授权页。
配对行、登录链接、短码和原始终端内容不进入进度日志。读写令牌留在两端内存中。
权限不足、身份或摘要不符时会停止。未看到清理确认时，请先核对本轮临时节点和目录，
不要直接重试，也不要在系统 Tailscale 上执行 `logout`。只授权访问一次真实 Lite 快照所需的数据。

## 手动双终端流程

```text
窗口 A · Windows PowerShell                窗口 B · 受信任的 SSH 终端
现有 Tailscale 客户端 + Lite              Linux 上的临时 observer-server
         └─── Tailnet 私网 IPv4 / TCP 8080 ───→ 私有 HTTP 接口 → SQLite
```

## 1. 开始前

- **Windows** 已登录官方 Tailscale，使用 PowerShell 7，能执行 `ssh` 和 `scp`。在测试包目录
  打开两个 PowerShell 窗口。后文的 A、B 分别指这两个窗口。整轮保持两个窗口开启。
- **Linux** 使用普通账号，支持 x86_64 或 aarch64，能用 SSH 登录，家目录可执行文件，
  临时目录可写，允许出站访问 Tailscale。服务器无需安装 Go、Docker 或系统版 Tailscale。
- **网络权限** 可以在当前 Tailnet 授权一个临时节点，允许 Windows 节点访问它的 TCP 8080。
  只需已有 SSH 通路。不要给公网、云安全组或路由器增加 8080 入站规则。
- **数据范围** 选可信的服务器。一次真实 Lite 快照会包含本机和可见对端的节点标识、
  Tailnet 地址及路径状态等信息。只在已核对服务器主机密钥、没有会话录屏或日志转存的 SSH
  终端中配对。不要分享登录链接、配对行或截图。测试不需要粘贴密码、Auth Key 或 API Token 到程序。
- **版本** 使用同一个测试包内的两个程序。`2067f7a` 没有本次的 `field-host` 和 `field-send`。
  这是未签名的本地测试包。校验和用于检测文件损坏，拿到来源不明的文件请停止。

## 2. 窗口 B 先启动 Linux 服务

在测试包目录的 **PowerShell** 执行下面一段。输入 `用户名@服务器地址` 或已有 SSH 别名。
若使用非默认端口或专用密钥，建议先在 SSH 配置中定义别名。脚本会识别架构，只上传对应的
Linux 程序及其校验文件。首次连接请通过可信渠道核对 SSH 主机密钥。

```powershell
$Target = Read-Host 'SSH 目标'
if ($Target -notmatch '^[A-Za-z0-9_][A-Za-z0-9_.@-]*$') { throw '请使用 SSH 别名、IPv4 或主机名' }
$Machine = ssh -T $Target 'uname -sm'
if ($LASTEXITCODE -ne 0) { throw '无法读取 Linux 架构' }
$Bin = switch (($Machine | Select-Object -Last 1).Trim()) {
    'Linux x86_64'  { 'observer-check-linux-amd64' }
    'Linux aarch64' { 'observer-check-linux-arm64' }
    'Linux arm64'   { 'observer-check-linux-arm64' }
    default         { throw '测试包仅支持 Linux x64 和 ARM64' }
}
$Dir = 'observer-check-' + [guid]::NewGuid().ToString('N')
Write-Host "本次服务器目录 ~/$Dir"
ssh -T $Target "mkdir -m 700 ./$Dir"
if ($LASTEXITCODE -ne 0) { throw '未能创建独立目录' }
scp "./$Bin" "./$Bin.sha256" "${Target}:$Dir/"
if ($LASTEXITCODE -ne 0) { throw '上传失败' }
ssh -t $Target "cd ./$Dir && sha256sum -c $Bin.sha256 && chmod 700 $Bin && ./$Bin field-host"
```

**预期** Linux 校验显示 `OK`，随即出现 `Paste Windows request (TO1W.)`。让窗口 B 留在这里。
程序尚未入网。此时无需手动执行 `tailscale up`。

## 3. 窗口 A 启动 Windows Lite

在同一测试包目录的第二个 **PowerShell** 执行。不要用管道、`Tee-Object` 或输出重定向启动。

```powershell
$Client = 'observer-check-windows-amd64.exe'
$Expected = ((Get-Content -LiteralPath "$Client.sha256" -Raw) -split '\s+')[0]
if ((Get-FileHash -LiteralPath $Client -Algorithm SHA256).Hash -ne $Expected) {
    throw 'Windows 校验失败'
}
.\observer-check-windows-amd64.exe field-send
```

## 4. 配对、上报与重启

| 顺序 | 操作位置 | 做什么 | 预期 |
|---|---|---|---|
| 1 | A → B | 复制 A 中 `TO1W.` 开头的整行，粘贴到 B，按回车 | B 显示 Tailscale 登录链接 |
| 2 | 浏览器 | 在可信设备打开该链接，核对官方登录域名和 `observer-server`，选择 Windows 所在 Tailnet。若启用了设备审核，再批准这台临时设备 | B 显示 `Field host ready on private TCP 8080` |
| 3 | B → A | 复制 B 中 `TO1L.` 开头的整行到 A，按回车。按提示再输入 B 的 `Fingerprint` 后面 8 个小写十六进制字符 | A 校验双方身份并自动采集、注册、上报和读回 |
| 4 | A | 等待 `Registration, ACK, snapshot readback, authorization and replay checks passed.` | A 提示在 Linux 输入 `restart` |
| 5 | B → A | 在 B 输入 `restart`，按回车。看到 `Restart complete` 后，把 `Restart code` 后面的 8 个字符输入 A | A 在再次上报前先读出原快照，再重放同一批次 |
| 6 | A | 确认出现单独一行 `PASS`，回到 PowerShell 后执行 `$LASTEXITCODE` | 退出码为 0 |
| 7 | B | 输入 `quit`，按回车。SSH 返回后立即执行 `$LASTEXITCODE` | 看到下方两条清理提示，退出码为 0 |

配对行可能显示为多行，请一次复制完整内容，保留前缀。指纹和重启码用途不同。
`restart` 和 `quit` 要在窗口 B 的测试程序中输入。若已经回到命令行，请勿把它们当作系统命令。
若失败，先退出本轮，再用全新的配对行重新开始。

## 5. 判定标准

| 编号 | 应验证的事实 | 通过依据 |
|---|---|---|
| A1 | 双方属于同一 Tailnet，两个稳定节点 ID 不同，实际流量绑定 Tailscale 适配器 | Windows 通过身份检查，Linux 按真实连接源地址完成 WhoIs，随后注册成功 |
| A2 | 注册、快照上报、数据库写入和查询 | 注册返回 204，回执匹配批次与序号。读令牌查询 200，唯一节点的完整快照与 Windows 采集值一致 |
| A3 | 读写权限独立 | 上报令牌和随机错误令牌读取节点均返回 401 |
| A4 | 重复提交幂等 | 同一批次重发后节点数、快照及首次接收时间不变 |
| A5 | 服务和 SQLite 重开后状态保留 | Linux 重开前后核对数据库记录才显示重启码。Windows 新连接先查询，再重放，看到 `PASS` 且退出码 0 |
| A6 | 清理完成 | B 显示 `Temporary node logout acknowledged` 与 `Temporary database and directory removed`，退出码 0。确认原 Windows 客户端仍在线 |

A1～A5 由程序检查。**仅打开登录页、看到 8080 就绪或看到首轮上报成功，均不足以判定整轮通过。**
最后还要核对 A6。此轮只重开应用监听与数据库，保留节点身份和进程。不验证操作系统重启、
真正断网、长时间稳定性、特定直连或 DERP 路径、方案 C、Tunnel、Full 或 Embedded。

## 6. 收尾与排查

B 的 `quit` 会注销本轮临时节点并清理测试数据库。上传的两个文件留在窗口 B 打印的专用目录。
如需移除，先核对该目录，只清理本次上传的文件。不要对已有的系统 Tailscale 执行 `logout`。
若 SSH 断开，重新登录后复核临时设备、进程及本次测试的 `observer-field-` 临时目录。
节点注销回执不代表管理台的历史记录已删除。

| 现象 | 处理 |
|---|---|
| `Permission denied` 或校验失败 | 核对 SSH 权限、文件完整性和可执行目录。不要关闭系统防护 |
| 要求交互终端 | 使用普通 PowerShell 窗口和 `ssh -t`，避免管道、后台运行或录制 |
| 登录后一直等待 | 核对是否还需设备审批，以及服务器能否出站访问 Tailscale。不要把授权网址发给他人 |
| 配对或指纹不匹配 | 两端退出，确认登录同一 Tailnet，使用同一轮的完整两行及 8 位指纹 |
| 节点不可见、路由验证失败、初次上报超时 | 核对 Windows 客户端、节点审批、双方可见性和到临时节点的私网 TCP 8080 访问规则。不要用公网 IP 或普通 HTTP 绕过校验 |
| Linux 找不到快照 | 等 A 提示 `restart`。若 A 已失败，先在 B 退出再排查 |
| 中途需要停止 | B 等待指令时输入 `quit`，其他阶段可按 Ctrl+C。检查清理结果，避免强制结束进程 |

## 7. 反馈模板

只需复制下列模板，填写结果即可。请勿粘贴完整控制台记录。

```text
日期和 Linux 架构 =
A1 双方身份与路由 =
A2 注册、上报与完整读回 =
A3 错误令牌与越权拒绝 =
A4 重复上报 =
A5 重开、读回与重放 =
A6 注销与清理 =
Windows / SSH 退出码 =
若失败，停在哪一步及脱敏错误 =
```
