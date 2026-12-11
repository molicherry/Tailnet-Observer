# Phase 0 技术准入验证报告（G04：Windows 完整客户端）

- **Gate ID**：`G04`
- **日期**：2026-12-11
- **执行人**：Phase 0 Track 2（Windows Full / 发布物流）
- **状态**：`IN_PROGRESS`（**离线可验证部分已完成**：Windows `amd64`/`arm64` 交叉编译链路、`wintun` 版本与上游锁定值核对、`wintun.dll` 数字签名独立验证、SHA-256 发布清单生成脚本（未签名 JSON，正式发布前需按 `A05` 叠加独立分离签名）；**`AT11` 全部实机项未执行**，且 `cmd/observer-agent-full` 当前仍为 12 行占位，尚未包含服务、GUI 与 TUN 能力）
- **关联 PRD ID**：`D03`, `T18`, `T19`, `T28`, `T55`, `T56`, `AT11`, `G04`

> 本报告的作用是把 `G04` 从「没有任何记录」变为「有可复现证据 + 明确的实机验证计划」。它不宣称 Windows 客户端已可用。

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `wintun` 发行包 | `https://www.wintun.net/builds/wintun-0.14.1.zip` | `0.14.1` | `SHA-256 = 07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51`，与 `tailscale` 上游 `tsconst/wintun` 锁定值一致 |
| `wintun.dll`（amd64） | 上述 zip 内 `wintun/bin/amd64/wintun.dll` | `0.14.1` | `SHA-256 = e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce`，427552 B |
| `wintun.dll`（arm64） | 上述 zip 内 `wintun/bin/arm64/wintun.dll` | `0.14.1` | `SHA-256 = f7ba89005544be9d85231a9e0d5f23b2d15b3311667e2dad0debd344918a3f80`，222488 B |
| Go 工具链 | `go1.27.5 linux/amd64` | — | 交叉编译 `GOOS=windows`，见 3.1 |
| 构建宿主 | Debian 12 / `linux/amd64` | — | **无 Windows 实机**，本节全部为离线验证 |

`wintun` 版本不是自选：`tailscale v1.106.4` 的 `tsconst/wintun/wintun.go` 以 `Version` / `URL` / `SHA256` 三元组把该发行包固定为单一事实来源（该包注释原文：*single source of truth for the pinned wintun.dll release*）。本项目直接对齐该锁定值，避免自行挑选驱动版本。

---

## 2. 验证步骤与复现命令

```bash
# 1. Windows 交叉编译（当前入口仍为 Phase 0 占位）
GOOS=windows GOARCH=amd64 go build -o /tmp/g04-artifacts/observer-agent-full.exe ./cmd/observer-agent-full
GOOS=windows GOARCH=arm64 go build -o /tmp/g04-artifacts/observer-agent-full-arm64.exe ./cmd/observer-agent-full

# 2. wintun 版本锁定与校验
curl -sSL -o wintun-0.14.1.zip https://www.wintun.net/builds/wintun-0.14.1.zip
sha256sum wintun-0.14.1.zip   # 期望 07c25618...2f24ef51
unzip -j wintun-0.14.1.zip wintun/bin/amd64/wintun.dll -d amd64

# 3. 数字签名独立验证（Linux 侧，无需 Windows）
apt-get install -y osslsigncode
osslsigncode verify -in amd64/wintun.dll

# 4. 生成签名发布清单
pwsh -NoProfile -File scripts/gen-release-manifest.ps1 \
    -ArtifactDir /tmp/g04-artifacts -OutFile /tmp/g04-artifacts/release-manifest.json
```

---

## 3. 实测数据与原始证据

### 3.1 Windows 交叉编译链路

```text
BUILD_AMD64_OK
/tmp/observer-agent-full.exe: PE32+ executable (console) x86-64, for MS Windows, 16 sections
    2497536 bytes
BUILD_ARM64_OK
    2343936 bytes
```

两个目标架构均可从 Linux 宿主直接产出 PE32+。**这只证明构建链路可用**：`cmd/observer-agent-full` 当前与仓库其余入口一样是 12 行占位（打印一行提示并 `os.Exit(2)`），不含服务、GUI、TUN 或 `wintun.dll` 加载逻辑，因此不能据此推断任何 `T18`/`T19`/`T28` 能力。

### 3.2 `wintun` 版本锁定与发行包校验

```text
expected=07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51
actual  =07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51
SHA256_MATCH
```

发行包共 750540 B，内含 `amd64` / `arm64` / `x86` / `arm` 四套 `wintun.dll`，与本仓库只计划发布的 `amd64`（正式支持）与 `arm64`（构建验证）对应。

### 3.3 `wintun.dll` 数字签名独立验证

在 Linux 宿主上用 `osslsigncode` 直接验证（不需要 Windows 与 `signtool`）：

```text
Subject: /jurisdictionC=US/jurisdictionST=Ohio/businessCategory=Private Organization/
         serialNumber=4227913/C=US/ST=Colorado/L=Boulder/O=WireGuard LLC/CN=WireGuard LLC
Issuer : /C=US/O=DigiCert Inc/OU=www.digicert.com/CN=DigiCert EV Code Signing CA (SHA2)
The signature is timestamped: Oct 16 20:39:21 2021 GMT
Hash Algorithm: sha256
Timestamp Server Signature verification: ok
Signature verification: ok
Number of verified signatures: 1
Succeeded
```

签名主体为 **WireGuard LLC**（`serialNumber=4227913`，EV 代码签名证书），签发链为 DigiCert EV Code Signing CA (SHA2)，并带 RFC3161 时间戳。这为 `T56` / `AT11` 的「复用合法上游签名 Wintun」提供了可独立复核的上游证据：本项目不对该 DLL 做任何重签或修改。

### 3.4 SHA-256 发布清单生成脚本（未签名 JSON，需叠加 `A05` 分离签名）

新增 [`scripts/gen-release-manifest.ps1`](../../../scripts/gen-release-manifest.ps1)，对产物目录逐个计算 SHA-256 并记录构建溯源（Go 版本、`git` commit、工作树是否 dirty）；以下为 2026-12-11 实测采集样本：

```json
{
  "schema_version": 1,
  "generated_at": "2026-12-11T06:58:01Z",
  "build": {
    "go_version": "go version go1.27.5 linux/amd64",
    "git_commit": "9fcfaf5b92c4b21949422f460d3d53e16e1bb947",
    "git_dirty": true
  },
  "signing": {
    "application_layer": "may be unsigned; authenticity is established by this manifest only",
    "driver_layer": "wintun.dll is consumed unmodified from the upstream signed release"
  },
  "artifacts": [
    { "name": "observer-agent-full-arm64.exe", "size": 2343936, "sha256": "b9ea4c27...bb68e" },
    { "name": "observer-agent-full.exe",       "size": 2497536, "sha256": "10b4e848...68d94a" },
    { "name": "wintun.dll",                    "size": 427552,  "sha256": "e5da8447...220dafce" }
  ]
}
```

脚本对空目录、目录不存在均直接报错退出，不做静默产出。`git_dirty: true` 是因为生成时工作树尚含未提交改动；正式发布必须为 `false`。随后已按评审意见加固 [`scripts/gen-release-manifest.ps1`](../../../scripts/gen-release-manifest.ps1)：当 `-OutFile` 位于 `-ArtifactDir` 内时自动排除输出文件自身避免重跑自包含哈希、改用无 BOM UTF-8 写入并校验外部命令 `$LASTEXITCODE`、移除不存在的 `verify-release-manifest.ps1` 注释引用，同时将 `signing.application_layer` 修正为明确声明该 JSON 仅提供 SHA-256 完整性校验、正式发布须按 `PRD` `A05` 另附独立分离签名。

> 清单只声明「应用层可以未签名」，不构成发布者认证——`PRD` `A05` 明确区分「SHA-256 校验和」与「发布者签名」，本清单属于前者。

---

## 4. 准入结论与遗留风险

- **结论**：`IN_PROGRESS`（离线部分完成，`AT11` 实机项全部未执行；**不得标记为 `PASS` 或 `CONDITIONAL_PASS`**）
- **已验证项**：
  1. Windows `amd64` / `arm64` 交叉编译从 Linux 宿主产出 PE32+ 的完整链路。
  2. `wintun 0.14.1` 发行包 SHA-256 与 `tailscale` 上游 `tsconst/wintun` 锁定值一致；各架构 DLL 单独哈希已记录。
  3. `wintun.dll` 数字签名由 `osslsigncode` 独立验证通过（WireGuard LLC + DigiCert EV + RFC3161 时间戳）。
  4. SHA-256 发布清单生成脚本可执行并产出机器可验证的 JSON（未签名基线，正式发布前须按 `A05` 补充独立分离签名）。
- **未验证项与剩余风险（`AT11` 差距清单）**：
  1. **安装器与服务安装**：无 `MSI`/`EXE` 安装器；未验证 x64 安装、服务注册、开机自启与卸载残留（`T28`）。
  2. **GUI 与 Shell 集成**：`desktop/` 仅有 `README.md`，无 Wails 工程，无托盘/登录/RDP 入口（`T28`）。
  3. **系统级 TUN/VPN 与 RDP 双向连通**：未在 Windows 上验证普通应用走 Tailnet、RDP 入站/出站（`T19`）。
  4. **`wintun.dll` 运行时加载**：仅验证了文件与签名，未验证安装器落盘位置、`tailscaled` 加载行为及驱动安装权限（`T18`/`T19`）。
  5. **未签名应用的 SmartScreen 指引**：`A05` 要求提供独立指引，当前文档未落地。
  6. **SBOM 与许可证义务**：`T55` 要求 SBOM、第三方声明与驱动分发义务核对，未启动。
  7. **能力表一致性**：`AT11` 要求 GUI/服务/能力表一致，需实机逐项比对。
- **实机验证计划**：需一台 Windows 10/11 x64 真机（或具备嵌套虚拟化的 Windows VM），按上述七项逐条执行并归档脱敏证据；`AT11` 通过前，`Phase 3C` 不得启动。
- **后续处理 / 关联 ADR**：[`docs/adr/0001-pin-upstream-commits.md`](../../../docs/adr/0001-pin-upstream-commits.md)、[`docs/UPSTREAM.md`](../../../docs/UPSTREAM.md)、[`docs/ROADMAP.md`](../../../docs/ROADMAP.md)、[`docs/TESTING.md`](../../../docs/TESTING.md)
