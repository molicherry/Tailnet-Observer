# Tailnet Observer `<tag>`

**{{channel}}** · {{date}} · {{changes}}

<!-- Keep one row per product. The release preflight expands <arch>, links
only signed names and removes absent optional rows. Review upgrade notes,
real downloads and publication permissions before using the draft. -->

## 常用下载 · Quick downloads

| 我要使用 | 选择文件 | 安装提示 |
|---|---|---|
| **Windows Full** | `Observer-Setup-<tag>-x64.exe` | x64 桌面向导，支持全新安装或迁移现有 Tailscale |
| **Linux Full** | `observer-agent-full_<tag>_linux_<arch>.tar.gz` | 使用增强核心，查看每个对端的收发情况 |
| **Android** | `FlClash-Observer-<tag>-arm64-v8a.apk` | ARM64 手机，保留 FlClash 界面 |
| **Observer Server** | `observer-server_<tag>_linux_<arch>.tar.gz` | 首次部署监控面板，选择接收端所在主机的架构 |

{{platformAdvice}}

## Docker · 多架构镜像

{{containers}}

<details>
<summary><strong>高级下载 · {{advanced}}</strong></summary>

| 用途 | 选择文件 | 适用场景 |
|---|---|---|
| **Lite** | `observer-agent-lite_<tag>_linux_<arch>.tar.gz` `observer-agent-lite_<tag>_windows_amd64.zip` | 保留已有 Tailscale，只读采集 |
| **Windows MSI** | `Observer-Setup-<tag>-x64.msi` | 仅适用于干净安装，迁移请使用 EXE |
| **Mihomo** | `mihomo-observer_<tag>_linux_<arch>.tar.gz` `mihomo-observer_<tag>_windows_amd64.zip` | 单独使用增强代理核心 |
| **DERP Manager** | `observer-derp-manager_<tag>_linux_<arch>.tar.gz` | 独立授权的中继管理服务 |
| **DERP Runner** | `observer-derp-runner_<tag>_linux_<arch>.tar.gz` | 仅用于受管中继主机 |
| **CLI** | `observer-cli_<tag>_linux_<arch>.tar.gz` `observer-cli_<tag>_windows_amd64.zip` | 命令行查询、诊断与自检 |

</details>

<details>
<summary><strong>校验、源码与合规文件 · Verification and source</strong></summary>

| 内容 | 文件 |
|---|---|
| 发布清单与签名 | `RELEASE_MANIFEST.txt` `RELEASE_MANIFEST.txt.sig` `SHA256SUMS` |
| 验证公钥与溯源 | `RELEASE_PUBLIC_KEY.pem` `PROVENANCE.json` |
| 镜像索引 | `IMAGES.json` |
| GPL 对应源码及构建脚本 | `gpl-source-<tag>.tar.gz` |
| 软件物料清单 | `SBOM.cdx.json` |
| 许可与第三方声明 | `LICENSE` `NOTICE` `THIRD_PARTY_NOTICES.txt` |
| 安全与贡献 | `SECURITY.md` `CONTRIBUTING.md` |

</details>

## 升级与验证 · Before installing

{{guides}}

先核对支持范围，备份状态和数据，确认回退路径。使用独立可信渠道取得的发布公钥验证清单签名，再核对文件摘要。保留系统安全防护。

<!-- Before publishing, document scope, new changes, known issues, upgrade order,
downtime, tested platforms, recovery and feedback. Include key verification
instructions, application signing status, Wintun, Android signing and upstream
sources where applicable. Follow PRD T30, T40, T55–T57 and A05. -->
