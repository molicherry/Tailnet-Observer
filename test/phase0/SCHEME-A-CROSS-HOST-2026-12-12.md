# 2026-12-12 方案 A 跨主机实测

**本轮 Windows Lite 到 Linux 的六项检查通过。** [PRD](../../PRD.md) D06、T40、T54、
T75、AT01、AT23、G05、G07。结论只对应本轮测试，G05、G07 保留 `IN_PROGRESS`。

## 环境与方式

- Windows x64 使用已登录的官方客户端和 Go 1.27.4 构建的 `field-auto`。Linux amd64
  使用先前已上传、核对完整 SHA-256 的 `field-host`。测试二进制均启用了 `ts_omit_logtail`。
- Talus Connect 0.4.0 通过已核对 SSH 主机密钥的私有终端启动普通权限进程。
  用户在本机浏览器授权临时 `observer-server`。临时节点使用独立的内存状态和临时 SQLite。
  已运行的系统 Tailscale 仅用于独立连通性复核。
- 测试前的双终端尝试在配对前超时退出，未计为成功。随后运行的自动配对流程收到
  `PASS`，Windows 退出码为 0。操作步骤见[跨主机指南](../../docs/SCHEME-A-FIELD-TEST.md)，
  设计见 [ADR-0008](../../docs/adr/0008-supervised-field-check.md)。

## 验收结果

| 检查 | 通过依据 |
|---|---|
| A1 身份与路由 | 通过配对指纹、同一 Tailnet 和不同稳定节点 ID 校验，Windows 验证适配器、路由、连接与对端，Linux 在实际入站上验证 WhoIs |
| A2 注册、上报与读回 | 注册成功，实际 Lite 快照回执匹配，使用独立读令牌完整读回唯一节点 |
| A3 权限 | 使用上报令牌或随机错误令牌读取均被拒绝，响应符合 401 约定 |
| A4 幂等 | 重复提交同一批次后原快照和首次接收时间保持一致 |
| A5 持久化 | 重开监听与数据库，验证重启码，通过新连接先读回原快照，再重放并复查 |
| A6 退出 | 收到临时节点注销、数据库与目录清理和 Linux 退出码 0 的回执。复查本次 Linux 进程数为 0，原 Windows 客户端仍为 Running，原服务器节点响应 TSMP |

校验实现见 [Windows 自动配对](../../integrations/tsnetserver/fieldauto.go)、
[两种启动方式共用的核验](../../integrations/tsnetserver/fieldsender.go)和
[真实快照测试](../../integrations/tsnetserver/roundtrip.go)。本记录不含登录链接、
节点标识、地址、配对行、令牌、数据库或终端原文。

## 范围

此次重开应用监听和 SQLite，保留同一临时节点身份。未验证系统重启、长时间运行、
真实 WAN 断网、指定直连或 DERP 路径、关闭 MagicDNS 与官方 HTTPS 证书的专门环境、
方案 C、Tunnel、Full 或 Embedded。A6 只覆盖本次运行时资源，预置程序和文件传输服务
的临时文件由操作者另行管理。
