# ADR-0113 在现有 Windows CI 中核对独立 Android Full 整包

2026-12-28。依据 [PRD](../../PRD.md) D02、D07、T29、T40、T55、T56、T57、AT24、AT28 和 [ADR-0105](0105-android-full-inventory.md)、[ADR-0106](0106-security-builder-pins.md)。

## 缺口

Java 状态机测试、上游补丁回放和桌面二进制扫描都不能证明独立安卓应用包含可用的 JNI、DEX、资源与许可。手动重组一份测试 APK 还可能遗漏开发包实际构建步骤。

## 决策

- 保留现有的合并检查和只读权限。在 Windows 构建作业复用独立应用脚本，以显式、互斥的未签名核验模式生成 ARM64 审查件。开发签名两种模式不变。未签名模式不读本机签名配置，不创建密钥，不安装、不启动、不上传 APK。
- 沿用 JDK 17、平台 34、构建工具 34 和 37、NDK r28c 及既有 Go 固定版本。按[运行器清单](https://github.com/actions/runner-images/blob/main/images/windows/Windows2025-Readme.md)检查环境。缺少固定 NDK 时仅在托管作业中使用官方 [sdkmanager](https://developer.android.com/tools/sdkmanager) 请求该版本。不能在已有许可下完成、版本不符或工具缺失均失败，不代为接受新许可。
- 用 [zipalign](https://developer.android.com/tools/zipalign) 复查 16 KiB 对齐。由构建入口核对应用标识、目标版本、清单、唯一 ABI、包内库与编译产物、DEX 和许可证内容，再生成并回读 CycloneDX。要求现有整包反例逐项执行成功，并把该原生库纳入现有安全扫描。命中公告仍阻断正式版预检。
- 不增加发布权限或私钥，不引入 Android 商店发布和 SDK 许可管理。此项不能替代上机、实网、整包签名验证、第三方许可审核或独立发行验收。保留 Embedded 适配器的原有边界。

## 验证

在已有工具链上复核未签名构建、包内成员比对、包摘要与清单、负例及扫描输入。检查互斥开关、必需工具缺失及回执缺失。只有运行过 GitHub 作业后才能确认托管环境结果。
