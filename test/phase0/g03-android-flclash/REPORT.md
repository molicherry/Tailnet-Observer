# Phase 0 技术准入验证报告（G03：FlClash Android 零 UI 订阅直配与上报）

- **Gate ID**：`G03`
- **2026-12-17 更新**　[ADR-0042](../../../docs/adr/0042-android-device-eligibility.md) 确认已 root 真机可用。[开发 APK](../../phase3b/ANDROID-2026-12-16.md) 已完成组装，另用[专用测试包](../../phase3b/ANDROID-FOREGROUND-2026-12-16.md#第九次入网尝试)完成方案 A 注册、补传、撤销和注销。常规 APK 仍需按[评审清单](../../../docs/PHASE0-EXIT-REVIEW.md)补测，`G03` 保持 `IN_PROGRESS`。

[同日订阅对照](../../phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md)使用包含常规核心的开发 APK，
从原界面完成 4 次配置读取和 8 次回显。模拟控制环境下无上报。
旧版在官方网络直配注册通过，首次上传遇到预置 503 后没有重发，入库 0 批。
[临时出站重载](../../../docs/adr/0043-ephemeral-outbound-reload.md)修复后，
[0009 常规开发包](../../phase3b/ANDROID-SUBSCRIPTION-2026-12-17.md#0009-常规-apk-方案-a-实网复测)
经辅助包首次登录和同签名更新，在普通应用 UID 下完成方案 A 实网直配。写入前和提交后
各注入一次 503，5 次上传提交 3 批，撤销后 401 且 34 秒无新增写入请求。
本轮无入站、无系统 VPN，未覆盖方案 C、真实断网或切换目标。

以下为原验证环境与当时的结论。

- **2026-12-12 补充**　[设备条件检查](../LOCAL-2026-12-12.md)识别到 Android 10 ARM64 目标，未能确认当时要求的设备 root 状态。完整 APK 与真机验收仍待完成。
- **日期**：2026-12-10（2026-12-11 增补 `T81` 入站端口转发叠加补丁验证）
- **执行人**：Phase 0 Track 1（Core Hooks / Mihomo Lifecycle / FlClash Diff）
- **状态**：`IN_PROGRESS`（`FlClash v0.9.5` 订阅透传源码链路核查、`core/Clash.Meta @ fea29264` 与 `mihomo v1.19.34` 关键文件零差异验证、[`0001-tailscale-observer-lifecycle.patch`](../../../upstream/mihomo/0001-tailscale-observer-lifecycle.patch) 与 [`0002-tailscale-inbound-forwarding.patch`](../../../upstream/mihomo/0002-tailscale-inbound-forwarding.patch) 叠加 `git apply --check`、`CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -tags with_gvisor` 与 `-tags "with_gvisor,no_tailscale"` `./adapter ./adapter/outbound` 交叉编译、**NDK r28c 下 `gomobile bind` 成功产出 45 MB `core.aar`（`jni/arm64-v8a/libgojni.so`）**以及 Go 工具链版本对齐核查已通过；当时的 NDK 验证机缺少 Flutter SDK，且未连接 Android 真机，完整 Flutter 层 APK 封装、Release Keystore 签名及真机实测含 `AT35` 入站仍待执行）
- **关联 PRD ID**：`D07`, `T33`, `T38`, `T39`, `T44`, `T73`, `T81`, `AT09`, `AT10`, `AT33`, `AT35`, `G03`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `FlClash` | `https://github.com/chen08209/FlClash.git` | `v0.9.5` (`deba70d80d2af509171f9c6465de9d14719f0399`) | `.gitmodules` 固定子模块 `core/Clash.Meta`；`build_config.yaml` 声明 `tags: with_gvisor`（未启用 `no_tailscale`） |
| `FlClash` 内嵌 `core/Clash.Meta` | `https://github.com/chen08209/Clash.Meta.git` | `fea29264f541cba170bb8b7dda84697aa1dbcc3b` | `go.mod` 声明 `go 1.20`；关键文件与 `mihomo v1.19.34` 零字节差异，支持 `0001` 与 `0002` 无修改顺序应用 |
| `mihomo`（基线对照） | `https://github.com/MetaCubeX/mihomo.git` | `v1.19.34` (`0455d0d28c4526937380505153e65a843d8612e8`) | 补丁 [`0001-tailscale-observer-lifecycle.patch`](../../../upstream/mihomo/0001-tailscale-observer-lifecycle.patch) + [`0002-tailscale-inbound-forwarding.patch`](../../../upstream/mihomo/0002-tailscale-inbound-forwarding.patch) 均严格限定 `adapter/` |
| `metacubex-tailscale` | `https://github.com/metacubex/tailscale.git` | `ff0ecd81818198276db45f60d6912b4ef518fac4` | `FlClash` `core/go.mod` 直接固定相同版本 `v0.0.0-20260821153257-ff0ecd818181`，兼容 G01 [`0001-magicsock-observer-hooks.patch`](../../../upstream/metacubex-tailscale/0001-magicsock-observer-hooks.patch) |
| 验证环境 A（3.1–3.2 源码核查与交叉编译） | Linux `linux/amd64` | `go1.24.3`（`GOTOOLCHAIN=auto` 下验证 `go1.27.4`）、Flutter `3.50.0` / Dart `3.14.0` | 存在 `/opt/android-sdk` 与 `adb`，无 `/opt/android-ndk`、无连接 Android 真机 |
| 验证环境 B（3.3 `gomobile bind` 验证） | Debian 12 / `linux/amd64` | `go1.27.5`、Android NDK `28.2.13676358`（`r28c`）、`gomobile v0.0.0-20260908204917` | 成功产出 45 MB `core.aar`；环境无 Flutter SDK、无连接 Android 真机 |

### 1.1 Go 工具链与 `build_config.yaml` 对齐核查

| 组件 | 声明 Go 版本 | 构建配置与对齐说明 |
|---|---|---|
| `Tailnet-Observer` 主仓（`go.mod`） | `go 1.26.1` | 仓库根模块基线（G05/G06/G07 与边界守卫测试） |
| `mihomo v1.19.34` / `Clash.Meta @ fea29264` / `metacubex-tailscale @ ff0ecd81` | `go 1.20` | G01/G02/`0002` 补丁代码仅使用 Go 1.20 兼容标准库特性（`sync/atomic`、`net/netip`、`context`），在 `go 1.20` 模块约束下顺利完成 `linux/amd64` 与 `android/arm64` 编译 |
| `FlClash v0.9.5` `core/go.mod` 与 `.github/workflows/build.yaml` | `go 1.27.0`（CI `GO_VERSION: '1.27.1'`） | `core/go.mod` 通过 `replace github.com/metacubex/mihomo => ./Clash.Meta` 引用内嵌内核；`build_config.yaml` 声明 `tags: with_gvisor`、`core_version: v1.19.34`、`go_ldflags: "-w -s"`，确保 `//go:build with_gvisor && !no_tailscale` 路径默认启用；`android/core/build.gradle.kts` 通过 `gomobile bind -tags=with_gvisor -androidapi=24` 产出 `core.aar`（`gomobile` 固定打包共享库 `jni/arm64-v8a/libgojni.so`，区别于桌面/FFI 侧 `libFlClashCore.so` 命名） |
| `tailscale v1.106.4`（对照） | `go 1.27.4` | 本机可通过 `GOTOOLCHAIN=auto` 自动拉取 `go1.27.4` 工具链（已实测）；未来执行完整 `FlClash` APK `gomobile` 构建需同时提供 Go `>= 1.27.0` 与 NDK `28.2.13676358`（`r28c`） |

### 1.2 订阅零 UI 直配与防回环源码核查链路

**核查结论**：确认**不丢弃订阅参数、不改动 FlClash Flutter UI / Dart 模型（遵守 `D07`, `T33`, `T44`, `T73`, `T81` 红线）**，且 Android `Protect` 与 `proxies[].inbounds` 环回直连防回环机制已就位：

1. **订阅拉取与校验后落盘（`FlClash` `lib/models/profile.dart:185-215`）**：
   - `ProfileExtension.update()` 下载订阅字节流后调用 `saveFile()`，经 `validate()` 调用 `core.handleValidateConfig` 校验通过后原样保存为配置 YAML 文件，未做字段白名单裁剪。
2. **校验解析（`FlClash` `core/config.go:50-89` + `core/short_id.go:12-24`）**：
   - `handleValidateConfig` 调用 `readRawConfig` → `unmarshalRawConfig` → `config.UnmarshalRawConfig(buf)`，将 `proxies` 解析为 `[]map[string]any`，同时原样保留嵌套映射键 `proxies[].observer` 与 `proxies[].inbounds`（`T81`）。
3. **配置合并与重载（`FlClash` `core/profile_base.go:22,101-160` + `core/config.go:131-167`）**：
   - `profileBaseSections = []string{"proxies", "proxy-groups", "sub-rules"}` 在 `mergeProfileBase()` 中以 `*yaml.Node` AST 节点原样复制整个 `proxies` 块至运行期 `config.yaml`（相比会被合并忽略的顶层 `listeners:`，方案 A 挂载于 `proxies[].inbounds` 可零改动透传）；再通过 `config.ParseRawConfig(raw)` → `adapter.ParseProxy(mapping)` 创建 `outbound.Tailscale`；若 `observer.Validate()` 或 `validateTailscaleInbounds()` 报错（例如凭据冲突、配置 `funnel`/`allow-lan` 或非环回目标），`applyConfig` 记录脱敏错误后回落默认配置且不泄露秘密，随后 `hub.ApplyConfig(cfg)` 触发旧出站 `Close()`（同步关闭入站监听并零泄漏释放）。
4. **Android Socket 防回环与入站直连环回（`FlClash` `core/lib.go:113-128` + `core/protect.go:11-96` + `tailscale_inbound.go`）**：
   - `core/lib.go` `init()` 注册 `dialer.DefaultSocketHook` 调用 `socketProtection.guard(conn)`，`TunHandler.start()` 激活 `th.callbacks.Protect`（经 `StartTun` 对接 Android `VpnService.protect`），供公网备用上报防回环复用。
   - `T81` 入站转发目标严格限定字面量 `127.0.0.0/8` / `::1`，通过独立 `&net.Dialer{Timeout: 5 * time.Second}` 直接发起本机回环连接，绕过 Mihomo 代理链与 Android `VpnService` TUN 路由，防止环回死循环。

---

## 2. 验证步骤与复现命令

```bash
# 1. 比对 FlClash core/Clash.Meta (fea29264) 与 mihomo v1.19.34 (0455d0d2) 的关键文件差异
for f in adapter/outbound/tailscale.go adapter/outbound/tailscale_stub.go adapter/parser.go common/structure/structure.go go.mod constant/path.go; do
  diff -u <(git -C /tmp/phase0-upstream/mihomo show HEAD:$f) /tmp/phase0-upstream/flclash-clashmeta/$f || true
done

# 2. 验证 0001 + 0002 补丁依次干净应用到 FlClash Clash.Meta @ fea29264
git -C /tmp/phase0-upstream/flclash-clashmeta apply --check /path/to/repo/upstream/mihomo/0001-tailscale-observer-lifecycle.patch
git -C /tmp/phase0-upstream/flclash-clashmeta apply /path/to/repo/upstream/mihomo/0001-tailscale-observer-lifecycle.patch
git -C /tmp/phase0-upstream/flclash-clashmeta apply --check /path/to/repo/upstream/mihomo/0002-tailscale-inbound-forwarding.patch
git -C /tmp/phase0-upstream/flclash-clashmeta apply /path/to/repo/upstream/mihomo/0002-tailscale-inbound-forwarding.patch

# 3. 验证 Android ARM64 (with_gvisor 与 with_gvisor,no_tailscale, CGO_ENABLED=0) 交叉编译
go -C /tmp/phase0-upstream/flclash-clashmeta mod edit -replace=github.com/metacubex/tailscale=../metacubex-tailscale
CGO_ENABLED=0 GOOS=android GOARCH=arm64 GOTOOLCHAIN=auto go -C /tmp/phase0-upstream/flclash-clashmeta build -tags with_gvisor ./adapter ./adapter/outbound
CGO_ENABLED=0 GOOS=android GOARCH=arm64 GOTOOLCHAIN=auto go -C /tmp/phase0-upstream/flclash-clashmeta build -tags "with_gvisor,no_tailscale" ./adapter ./adapter/outbound
```

---

## 3. 实测数据与原始证据

### 3.1 `FlClash core/Clash.Meta` 与 `mihomo v1.19.34` 差异核查输出

- `adapter/outbound/tailscale.go`：无差异（空输出）
- `adapter/outbound/tailscale_stub.go`：无差异（空输出）
- `adapter/parser.go`：无差异（空输出）
- `common/structure/structure.go`：无差异（空输出）
- `go.mod`：无差异（空输出）
- `constant/path.go`：仅 `features.CMFA` → `features.Android` 与 `GEOIP.metadb` / `GEOIP.dat` / `GEOSITE.dat` 大小写后缀补充，与 `Tailscale` / `Observer` 路径无交叉冲突。

### 3.2 补丁叠加应用与 Android ARM64 交叉编译实测结果

```text
FLCLASH_STACKED_APPLY_OK
FLCLASH_ANDROID_ARM64_WITH_GVISOR_OK
FLCLASH_ANDROID_ARM64_NO_TAILSCALE_OK
```

- `git -C /tmp/phase0-upstream/flclash-clashmeta apply --check` 及 `apply` 依次执行 `0001-tailscale-observer-lifecycle.patch` 与 `0002-tailscale-inbound-forwarding.patch`：均退出码 `0`（无冲突，干净应用）。
- `CGO_ENABLED=0 GOOS=android GOARCH=arm64 GOTOOLCHAIN=auto go build -tags with_gvisor ./adapter ./adapter/outbound`（联合挂载 G01 补丁后的 `metacubex-tailscale`）：退出码 `0`，确认 `GOOS=android`、`GOARCH=arm64`、`with_gvisor` 全量编译通过。
- `CGO_ENABLED=0 GOOS=android GOARCH=arm64 GOTOOLCHAIN=auto go build -tags "with_gvisor,no_tailscale" ./adapter ./adapter/outbound`：退出码 `0`，确认关闭 Tailscale 特性编译时不破坏裁剪构建。

### 3.3 `gomobile bind` 实测：Android ARM64 原生库产出（2026-12-11）

3.2 只证明了 Go 源码能在 `GOOS=android` 下编译（`CGO_ENABLED=0`，纯 Go 链接）。本节进一步执行 FlClash 实际使用的 `gomobile bind` 链路，产出可被 Android 工程消费的 `.aar`。

**环境**：Android NDK `28.2.13676358`（r28c）、`gomobile v0.0.0-20260908204917`、`Clash.Meta @ fea29264`（已依次叠加 `0001` 与 `0002`）、`core/go.mod` 以 `replace` 指向挂载 G01 补丁的 `metacubex-tailscale`。

**命令**（等价于 `android/core/build.gradle.kts` 中 `bind` 任务的参数，该任务源码注明 gomobile 固定把库名定为 `gojni`）：

```bash
go build -o /tmp/gomobile-bin/ golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
cd core
ANDROID_HOME=/opt/android-sdk ANDROID_NDK_HOME=/opt/android-sdk/ndk/28.2.13676358 \
  gomobile bind -trimpath -target=android/arm64 -androidapi=24 \
  -javapkg=com.follow.clash.core -tags=with_gvisor -o core.aar ./mobile
```

**产出**：

```text
core.aar                                    45 MB
  AndroidManifest.xml
  classes.jar                               12389 B
  jni/arm64-v8a/libgojni.so              101907160 B

jni/arm64-v8a/libgojni.so: ELF 64-bit LSB shared object, ARM aarch64, version 1 (SYSV),
                           dynamically linked, with debug_info, not stripped
SHA-256(core.aar) = c228f5c5fcc4133bbad8fa60f60f924eab25dd041162f3d2618a3b1fbf90e526
```

**由此确认**：含 `observer` 与 `inbounds` 两份补丁的 Go 内核，能在 NDK r28c 下成功编译为 `arm64-v8a` 原生共享库并通过 gomobile 打包成 `.aar`。`AT09` / `AT35` 依赖的「内核可交付到 Android」这一前提成立。

**本节未覆盖**：完整 `FlClash-Observer-arm64.apk` 仍未产出——打包 Flutter 层需要 Flutter SDK（`3.50.0`）与 Gradle，当前环境不存在 `flutter` 可执行文件；独立 Release Keystore 签名与 APK 组装均未执行。

---

## 4. 准入结论与遗留风险

- **结论**：`IN_PROGRESS`（内核兼容性、订阅直配、方案 A `proxies[].inbounds` 叠加编译、Android ARM64 Go 编译与 **NDK r28c 下 `gomobile bind` 产出 `.aar`** 均已验证；缺 Flutter 层完整 APK 组装与Android 真机实测含 `AT35`，暂不得标为 `PASS`）
- **已验证项**：`Clash.Meta @ fea29264` 与 `mihomo v1.19.34` 关键入口零分叉、`0001` 与 `0002` 补丁依次可直接应用、`android/arm64` `-tags with_gvisor` 与 `-tags "with_gvisor,no_tailscale"` 双标签编译通过、**`gomobile bind -target=android/arm64 -androidapi=24` 成功产出 45 MB `core.aar`（内含 `jni/arm64-v8a/libgojni.so`，ELF ARM aarch64）**、FlClash `mergeProfileBase` 原样透传（`proxies[].observer` 与 `proxies[].inbounds`）及 Zero-UI 约束、Android `socketProtection` 接口链、入站直连环回绕过 TUN 以及 Release Keystore 签名构建入口（`android/app/build.gradle.kts` `keystore.jks`）核查。
- **未验证项与剩余风险**：
  1. **完整 `FlClash-Observer-arm64.apk` 未组装**：Go 内核侧（`.aar`）已打通，但组装 APK 需要 Flutter SDK 与 Gradle——当前环境不存在 `flutter` 可执行文件，因此 Flutter 层编译、APK 打包与独立 Release Keystore 签名均未执行（`T39`）。
  2. **Android 真机实网与 `AT35` 反向入站验收未执行**：容器无连接物理 Android 设备，尚未实机验证订阅自动导入后 `tsnet` 上报、方案 A/C（含 `server_tailnet_ip` 绕过 FakeIP/DNS Rebinding）、公网备用经 `VpnService.protect` 防回环、同 Tailnet 节点经 `proxies[].inbounds` 反向访问手机本机回环服务且绕过 TUN、息屏/Doze 保活功耗与断连降级行为、以及切换订阅目标后的凭据/队列彻底隔离（`AT09`, `AT10`, `AT33`, `AT35`）。
- **后续处理 / 关联 ADR**：[`docs/adr/0001-pin-upstream-commits.md`](../../../docs/adr/0001-pin-upstream-commits.md)、[`docs/adr/0002-tailscale-inbound-forwarding.md`](../../../docs/adr/0002-tailscale-inbound-forwarding.md)、[`docs/UPSTREAM.md`](../../../docs/UPSTREAM.md)、[`docs/TESTING.md`](../../../docs/TESTING.md)
