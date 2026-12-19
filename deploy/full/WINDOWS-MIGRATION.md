# Windows Full 原版迁移与限时恢复

开发验证版。对应 [PRD](../../PRD.md) U02、D03、D04、T22、T28、T30、T40、T42、T56、AT11、AT12、G04。
参见 [ADR-0030](../../docs/adr/0030-windows-migration-preflight.md)、
[ADR-0039](../../docs/adr/0039-windows-migration-trial.md)和[本轮证据](../../test/phase3c/MIGRATION-2026-12-16.md)。

现有原版无需卸载。只考察兼容性时使用只读预检。检验回退代码时使用离线验证包。
普通安装器仅用于干净安装。真实试用需要独立签名、预先部署的恢复服务、可恢复快照、
维护窗口和独立于 VPN、远程桌面的控制台。缺少任一项时不要切换。

## Windows Server 可执行的检查

Windows Server x64 可以补测本机文件权限、DPAPI、进程中断与恢复逻辑。Windows 10/11 x64
的服务、界面、驱动、系统网络、无人值守和卸载仍需分别验收。服务器已有的 Tailscale 和远程桌面保持原状。

1. 构建机使用 Windows x64、PowerShell 7.3 或更高版本、Go 1.26.1 和根模块依赖。
   仓库根目录执行下列命令。输出目录名和归档名均须未占用。省略 `-IncludeInventory` 可只生成隔离测试。

   ```powershell
   ./scripts/build-windows-migration-lab.ps1 -Name winlab01 -IncludeInventory
   ```

2. 仅在获准的私有测试机使用此未签名验证包。通过独立可信渠道核对构建机给出的 ZIP 和程序 SHA-256。
   同包的 `SHA256SUMS` 只能辅助检查内容。发现任何差异立即停止，不能关闭系统防护。
   在新的私有目录解压，使用普通用户运行。无需安装 Go、驱动或服务。

   ```powershell
   Get-FileHash -LiteralPath .\observer-migration-lab.exe -Algorithm SHA256
   .\observer-migration-lab.exe '-test.run=^TestWin' '-test.count=1' '-test.timeout=180s' '-test.v'
   if ($LASTEXITCODE -ne 0) { throw 'Isolated migration checks failed.' }
   ```

3. 只有看到两组进程中断实验和最终 `PASS`、退出码为 0、没有跳过才算隔离验证通过。
   程序仅中断自己启动的合成子进程，在用户临时目录测试权限、保护、损坏记录和独占锁。
   禁止将真实备份或配置放入测试目录。结束后可移除这次的测试目录和归档。
4. 仅当需要并获准检查本机时，另行核对 `observer-migrate.exe` 摘要并运行
   `.\observer-migrate.exe check-original`。它检查安装和状态文件属性，不读取原版状态内容。
   退出码 3 表示已生成受阻报告，Server 应包含 `workstation_required`。1 表示检查失败，
   2 表示参数不支持。Server 上预检不会检查运行映像、版本和缓存签名，前两项显示 `unknown`，
   签名显示 `not_checked`。请保留这些结果，不能据此认定文件签名无效或版本超限。
   报告不能授权切换。这个包不含迁移试用入口。

## 单独构建迁移候选

本节供维护者在隔离构建机使用。按[桌面开发说明](../../desktop/README.md)准备前端和固定驱动归档。
用 Go 1.27.4 在 Windows x64 执行，示例只生成不可切换的无签名开发文件。

```powershell
go run -mod=readonly ./scripts/build-windows-full -out trial01 -desktop -migration-wintun build/wintun-0.14.1.zip
```

- 生成 `build/trial01/Full` 和 `build/trial01/Recovery`。两份清单目标分别是
  `v0.0.0-dev.migration` 和 `v0.0.0-dev.recovery`。禁止混入普通 MSI 或仅供验证的二进制。
  实际试用还须在构建时提供 `-migration-pub PUBLIC_PEM`，只接受单份 Ed25519 PKIX 公钥 PEM。
  缺少信任根时真实命令不可用。构建机不接收私钥。
- 发行方独立核对后分别为两份 `RELEASE_MANIFEST.txt` 提供分离签名。
  用目录外独立验证器和独立取得的同一公钥（32 字节的 64 位十六进制表示）逐一验证。
  发行签名和驱动签名都要核对。临时测试签名不得用来授权主机操作。

```powershell
observer-verify.exe -public-key PUBLIC_HEX -version v0.0.0-dev.migration -arch amd64 .\build\trial01\Full
if ($LASTEXITCODE) { throw 'Candidate verification failed.' }
observer-verify.exe -public-key PUBLIC_HEX -version v0.0.0-dev.recovery -arch amd64 .\build\trial01\Recovery
if ($LASTEXITCODE) { throw 'Recovery verification failed.' }
```

## 真实试用前置条件

以下为待实机验收的维护步骤。本包不自动注册恢复服务，无可用的正式发行签名时仅做隔离验证。

| 对象 | 要求 |
|---|---|
| 工作站 | Windows 10 或 11 原生 x64，具备本机管理员权限、独立控制台和已验证的快照还原方式。先实测原有 RDP、应用、DNS、路由及无人值守，保存非敏感基线 |
| 原版 | 标准 `Tailscale` 服务，独立 LocalSystem 进程，手动或普通自动启动，已登录稳定 1.x 客户端且不高于 1.106.4。需要可核验的缓存签名、版本、标准文件位置、运行实例与内核地址 |
| 业务限制 | 普通节点，不带附加路由发布、退出节点、代理角色等定制。使用同一网络的新身份重新登录。依赖固定 IP、原节点 ID、原身份授权或额外服务的设备另行评估 |
| 候选目录 | 系统 Program Files 下的 `Tailnet Observer Full` 仅包含签名候选目录。系统 ProgramData 下的 `Tailnet Observer Full\VPN` 须为空或尚不存在，不接受重解析、复用原路径或手动覆盖参数 |
| 恢复目录 | 系统 Program Files 下的 `Tailnet Observer Recovery` 仅包含签名恢复目录。ProgramData 下同名私有目录限 SYSTEM 与本机管理员，工具检查所有者和受保护的权限。保留加密备份，禁止上传或导出 |
| 独立恢复服务 | 运维先单独核验程序和权限，再预置 `TailnetObserverRecovery`，独立 LocalSystem 进程、自动启动、无延迟和依赖。绝对路径加双引号，参数为 `windows guard`。失败动作须为 30 秒内重启，包含非崩溃失败。先验证开机启动和恢复能力 |

原版及候选的核心和工作进程须可唯一识别。维护期间冻结软件更新、其余采集器及手工服务变更。
不能仅依赖活动的 SSH、VPN 或 RDP 会话。不能复制原版状态到候选、改为宽松权限或导入旧上报队列。

## 限时试用与人工确认

以下命令只由独立控制台中提升的管理员，在已验签的 Recovery 安装目录中逐条运行。
不得整段自动执行。`RUN_ID` 指本轮事务号，`EXPECTED_NEW_NODE_ID` 指独立核对的新稳定节点 ID。

1. `.\observer-migrate.exe windows plan` 检查信任根、备份条件、签名、原版身份、候选和恢复心跳。
   不切换服务。检查失败先查明原因。不通过任何信任例外继续。
2. 核实快照、控制台和业务基线后，执行
   `.\observer-migrate.exe windows begin --recovery-console --baseline-verified --relogin`。
   工具在停止原版前后分别保存受保护的备份，候选试用期间禁用自动启动。
   用 `.\observer-migrate.exe windows status` 核对事务号、步骤和 UTC 截止时间。
3. 在独立控制台中使用已验签候选目录的 `tailscale.exe` 走官方登录及节点批准流程。
   按提示保持原 DNS、接受路由、入站屏蔽和无人值守设置。不得把授权链接或凭据写入工单。
   从独立可信来源核实同一 Tailnet 和新身份后执行
   `.\observer-migrate.exe windows verify RUN_ID EXPECTED_NEW_NODE_ID`。
4. 必须在 15 分钟时限内重新核对 RDP、实际应用、网络策略和目标节点。
   全部符合时才运行 `.\observer-migrate.exe windows confirm RUN_ID --business-verified`。
   核实 `committed` 后保留原程序、独立状态、两份备份和恢复服务。另行验证跨重启及监控注册。
5. 放弃试用或回退已确认的事务，在独立控制台运行
   `.\observer-migrate.exe windows rollback RUN_ID --recovery-console`。
   恢复服务每 5 秒检查一次。超时、启动标记改变、时钟早于起点、身份不符或未完成的切换会触发恢复。
   恢复过程中只在原状态确实缺失、目录可信且服务已停时从受保护备份补回。原文件已变化时禁止覆盖。
6. `restored` 表示已核对原服务、启动方式和身份。继续实测业务及既有登录。
   三次恢复失败后进入 `console-required`。若停止候选前发现备份、目录或原状态无法核验，
   会保留仍在运行的实例。此时没有批准试用，禁止将其视为恢复成功。保留证据，在独立控制台检查，
   必要时从事先验证的主机快照恢复。不得删除记录、放宽签名或强行改写原版状态。

正式验收须另行记录干净安装、显式回退、超时、掉电、真实权限与业务恢复结果。
