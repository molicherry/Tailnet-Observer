# G03 / G04 本机构建条件清点

在仓库根目录运行 [只读脚本](../../scripts/check-phase0-tools.ps1)。它不启动构建工具、不下载依赖、不访问设备、服务或签名密钥。退出码 0 只表示清点结束。依据 [PRD §13.1](../../PRD.md#131-phase-0-技术准入正式开发前优先验证)，实机验收须另行记录。

```powershell
./scripts/check-phase0-tools.ps1

# 本地已有其他工作目录时，按实际位置替换
./scripts/check-phase0-tools.ps1 -FlClashDir ./build/FlClash -MetaTailscaleDir ./build/metacubex-tailscale -ArtifactDir ./build/artifacts
```

- 源码默认查找 `upstream/flclash/src`、`upstream/metacubex-tailscale/src`。制品只查 `dist/` 顶层文件名，另查 FlClash 的 `core/core.aar`。签名清单命名见 [版本规范](../../docs/VERSIONING.md)。
- 路径可用 `-FlutterRoot`、`-AndroidSdk`、`-AndroidNdk`、`-JavaHome`、`-GoRoot`、`-GoBin` 指定，对应 `FLUTTER_ROOT`、`ANDROID_HOME`、`ANDROID_NDK_HOME`、`JAVA_HOME`、`GOROOT`、`GOBIN`。SDK/NDK 也支持 `ANDROID_SDK_ROOT`、`ANDROID_NDK_ROOT`。未指定工具目录时查找 PATH，Go 额外依次识别仓库内临时工具链 `build/tools/go127/go` 和 `build/tools/go`，`gomobile` 和 `gobind` 也查找 `GOPATH/bin`（默认 `$HOME/go/bin`）。
- `FOUND` 只说明找到相应标记。`MISSING` 表示在检查范围内未找到，先核对路径。`GAP`、`SCAFFOLD`、`REVIEW` 分别表示版本差距、占位入口、需人工复核。脚本不核对源码提交、完整补丁、可执行性或制品签名。

## 下一步

1. **G03** 按 [ADR-0001](../../docs/adr/0001-pin-upstream-commits.md) 核对 FlClash、Clash.Meta 子模块和 MetaCubeX Tailscale 的固定版本。按 [G03 报告 §2、§3.3](g03-android-flclash/REPORT.md) 准备 G01 和 Mihomo 两个补丁、核对 `core/go.mod` 的本地替换，使用 Go ≥ 1.27、NDK r28c 复现 ARM64 AAR。再用 Flutter、JDK 和 Gradle Wrapper 组装独立签名 APK，保持原 UI。按 [ADR-0042](../../docs/adr/0042-android-device-eligibility.md) 在 Android 真机上另验订阅上报、A/C、防回环、反向入站、Doze 与换目标隔离（AT09、AT10、AT33、AT35）。
2. **G04** 有 Windows x64 宿主也须先具备 Full 服务、GUI 和安装器。按 [G04 报告 §3–4](g04-windows-full/REPORT.md) 核对上游 Wintun 0.14.1 原始驱动的哈希与签名、独立签名发布清单及许可证。再在 Windows 10/11 x64 验证安装、驱动加载、开机自启、无人值守、TUN、双向 RDP、能力表一致性和卸载残留（AT11）。

补齐缺项后用相同参数复查。实际验收结果及脱敏证据按 [验证模板](TEMPLATE.md) 归档。
