# 2026-12-13 方案 C 离线测试与双栈预检

**尚未进行公共 CA 跨主机 HTTPS 验收。** [PRD](../../PRD.md) D06、T40、T54、T75、
AT01、AT23、G05、G07。[方案 C 操作指南](../../docs/SCHEME-C-FIELD-TEST.md)与
[ADR-0009](../../docs/adr/0009-scheme-c-field-check.md)说明证书、账号与配对要求。

## 离线验证

Windows x64，Go 1.27.4，在 `integrations/tsnetserver` 下运行以下命令。

```powershell
go test -count=1 -mod=readonly -tags=ts_omit_logtail ./...
go test -race -count=1 -mod=readonly -tags=ts_omit_logtail ./...
```

两轮均通过。测试使用进程内临时证书、内存网络、模拟身份和临时 SQLite，未更改系统信任库。

| 测试 | 结果 |
|---|---|
| [配对及服务重开](../../integrations/tsnetserver/fieldtarget_test.go) | 域名与地址族绑定。篡改、降级、缺少 TLS 均被拒绝。IPv6 私有监听重开后读回原快照并重放成功 |
| [客户端与服务端](../../integrations/tsnetserver/roundtrip_c_test.go) | IPv4、IPv6 显式直拨保留 Host 和 SNI，未调用域名解析。拒绝错误对端、错误 SAN、过期或不受信任的证书、HTTP 重定向和重开后不受信任的签发者 |
| [证书预检](../../integrations/tsnetserver/fieldcert_test.go) | 验证链、有效期、密钥配对及 SNI。拒绝信任库环境变量覆盖 |
| [自动配对](../../integrations/tsnetserver/fieldauto_test.go) | A、C 的模拟终端均完成配对、重启与清理确认。另用模拟终端数据验证 Talus Connect 0.4.0 接受 A IPv4、C IPv4 及 C IPv6 三种消息序列 |

已生成 Windows amd64、Linux amd64 和 Linux arm64 测试程序并核对解压内容。
Windows PowerShell 5.1 对 A、C IPv4 和 C IPv6 的 `-CheckOnly` 均通过，拒绝五组
错误参数。PowerShell 7 另核对了 C IPv6。该开关只做本地预检。

## Linux amd64 复验

在 Windows 上交叉编译测试程序，使用 `CGO_ENABLED=0`、`GOOS=linux`、`GOARCH=amd64`
和 Go 1.27.4。通过 Talus 上传后复核完整 SHA-256，以无特权身份执行下列测试。
Linux 测试程序打包后，Windows 端另补了地址族显示和错误分类，最终版已在 Windows 上复测。

```sh
go test -tags=ts_omit_logtail -mod=readonly -c -trimpath -buildvcs=false -ldflags '-s -w' -o scheme-c-linux-amd64.test .
./scheme-c-linux-amd64.test -test.count=1 -test.timeout=45s -test.v -test.run '^(TestFieldCertificate(Directory|File|Preflight|Validation)|TestFieldSchemeCRoundTrip|TestFieldSessionReopensWithTLS)$'
```

共 6 组测试，含子测试 23 项，通过 23 项，退出码 0，无失败或跳过。
覆盖 Linux 专属的目录所有者和权限判定、私有普通文件读取、软硬链接、FIFO、空文件和超限文件拒绝，
以及模拟证书校验、HTTPS 往返和 SQLite 重开。测试只使用临时文件和内存网络，未打开真实私钥。

## 实际网络预检

按[本机验证指南](../../docs/PHASE2-LOCAL.md)核对本机官方客户端和活动对端。
首次没有符合条件的活跃直连对端，WhoIs 和两个地址族的路由检查均为 `SKIP`。
随后向已授权的 Linux 服务器分别发送一次 IPv4、IPv6 TSMP，两次均成功。
重跑后 `TestInstalledLocalWhoIs`、`TestPinnedWindowsInterface` 和
`TestPinnedWindowsRoutes` 下的 IPv4、IPv6 检查均通过。测试按活动对端抽样，
仅核对 Windows 选择的网卡、源地址、路由和当前身份，不据此判断 HTTPS 服务可达。

## 限制

当前测试服务器的自动终端会将 root 会话降权到共享账号，无法安全加载专用测试私钥。
未申请新证书、未授权新节点、未启动真实方案 C 服务。实网仍需专用普通账号、自有域名
及公共 CA 证书，分别执行两个地址族的检查。G05、G07 保持 `IN_PROGRESS`。
