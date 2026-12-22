# ADR-0019 临时方案 C 的独立运行身份

2026-12-14。依据 [PRD](../../PRD.md) D06、T40、T54、T75、AT01、AT23、AT27 和 [ADR-0009](0009-scheme-c-field-check.md)。

## 背景与选择

部分受信终端以 root 登录，已有方案 A 使用共享 nobody 降权。该账号不能读取证书私钥。
长期创建有登录能力的账号或把密钥传给 Windows 会扩大权限。采用专门的临时身份与
systemd 受管的运行时目录，不把管理权限交给测试程序。

## 决策

- 增加显式的 Linux 测试命令 `field-host-c` 和 `field-cert-check-c DOMAIN`。前者只接受
  方案 C 请求。使用固定目录 `/run/observer-field` 内的 `fullchain.pem` 和 `privkey.pem`，
  继续验证所有目录、文件类型、属主、权限、证书名、系统信任链及本机密钥匹配。原有
  `field-host`、`field-cert-check` 仍使用原目录，不在两个目录间自动切换。
- 仅管理员可准备测试用系统服务 `observer-field-identity.service`。启用 DynamicUser、
  固定账户名 `observer-field`、私有运行时目录及有限生存期。由 Linux 本机凭据机制
  加载临时副本，测试结束立即停止该服务。登录节点、配对行及密钥均不经过插件公开接口。
- Talus Connect 仅对 root 所有、当前专用组、0710、单硬链接且摘要匹配的测试文件
  启用专用分支。核对运行时目录与活动服务身份后清空附加组并降权。禁用共享身份读密钥，
  不将域名或可执行命令作为终端自由参数。普通账号与原方案 A 保持原有行为。

## 影响

旧插件无法使用该独立身份。任一预检失败均须中止，不能自动退回 HTTP 或改用 root。
本改动限临时测试，不修改常驻服务、VPN 或 CA，不代替 DNS-01 签发续期测试。
