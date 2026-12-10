# Phase 0 技术准入验证报告（G03：FlClash Android 零 UI 订阅直配与上报）

- **Gate ID**：`G03`
- **日期**：2026-12-10
- **执行人**：Phase 0 Track 1（Core Hooks / Mihomo Lifecycle / FlClash Diff）
- **状态**：`IN_PROGRESS`（`FlClash v0.9.5` 订阅透传源码链路核查、`core/Clash.Meta @ fea29264` 与 `mihomo v1.19.34` 关键文件零差异验证、[`0001-tailscale-observer-lifecycle.patch`](../../../upstream/mihomo/0001-tailscale-observer-lifecycle.patch) `git apply --check`、`CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -tags with_gvisor ./adapter ./adapter/outbound` 交叉编译与 Go 工具链版本对齐核查已通过；因容器缺少 `ANDROID_NDK_HOME` 与真实未 root Android 设备，完整 `gomobile bind` APK 封装及真机实测待执行）
- **关联 PRD ID**：`D07`, `T33`, `T38`, `T39`, `T44`, `T73`, `AT09`, `AT10`, `AT33`, `G03`

---

## 1. 固定上游与构建环境

| 仓库 / 组件 | 仓库 URL / 来源 | 固定 Commit / 版本 | 校验和 / 备注 |
|---|---|---|---|
| `FlClash` | `https://github.com/chen08209/FlClash.git` | `v0.9.5` (`deba70d80d2af509171f9c6465de9d14719f0399`) | `.gitmodules` 固定子模块 `core/Clash.Meta`；`build_config.yaml` 声明 `tags: with_gvisor`（未启用 `no_tailscale`） |
| `FlClash` 内嵌 `core/Clash.Meta` | `https://github.com/chen08209/Clash.Meta.git` | `fea29264f541cba170bb8b7dda84697aa1dbcc3b` | `go.mod` 声明 `go 1.20`；关键文件与 `mihomo v1.19.34` 零字节差异 |
| `mihomo`（基线对照） | `https://github.com/MetaCubeX/mihomo.git` | `v1.19.34` (`0455d0d28c4526937380505153e65a843d8612e8`) | 补丁 [`0001-tailscale-observer-lifecycle.patch`](../../../upstream/mihomo/0001-tailscale-observer-lifecycle.patch) 可无修改直接应用到 `fea29264` |
| `metacubex-tailscale` | `https://github.com/metacubex/tailscale.git` | `ff0ecd81818198276db45f60d6912b4ef518fac4` | `FlClash` `core/go.mod` 直接固定相同版本 `v0.0.0-20260821153257-ff0ecd818181`，兼容 G01 [`0001-magicsock-observer-hooks.patch`](../../../upstream/metacubex-tailscale/0001-magicsock-observer-hooks.patch) |
| 测试硬件 / OS / 工具链 | Linux `linux/amd64` | `go1.24.3`（`GOTOOLCHAIN=auto` 下验证 `go1.27.4`）、Flutter `3.50.0` / Dart `3.14.0` | 存在 `/opt/android-sdk` 与 `adb`，缺失 `/opt/android-ndk`（`FlClash` CI 使用 NDK `r28c` / `28.2.13676358`）且无连接 Android 真机 |

### 1.1 Go 工具链与 `build_config.yaml` 对齐核查

| 组件 | 声明 Go 版本 | 构建配置与对齐说明 |
|---|---|---|
| `Tailnet-Observer` 主仓（`go.mod`） | `go 1.26.1` | 仓库根模块基线（G05/G06/G07 与边界守卫测试） |
| `mihomo v1.19.34` / `Clash.Meta @ fea29264` / `metacubex-tailscale @ ff0ecd81` | `go 1.20` | G01/G02 补丁代码仅使用 Go 1.20 兼容标准库特性（`sync/atomic.Pointer`、`atomic.Uint64`、`net/netip`、`context`），在 `-lang=go1.20` 约束下顺利完成 `linux/amd64` 与 `android/arm64` 编译 |
| `FlClash v0.9.5` `core/go.mod` 与 `.github/workflows/build.yaml` | `go 1.27.0`（CI `GO_VERSION: '1.27.1'`） | `core/go.mod` 通过 `replace github.com/metacubex/mihomo => ./Clash.Meta` 引用内嵌内核；`build_config.yaml` 声明 `tags: with_gvisor`、`core_version: v1.19.34`、`go_ldflags: "-w -s"`，确保 `//go:build with_gvisor && !no_tailscale` 路径默认启用；`android/core/build.gradle.kts` 通过 `gomobile bind -tags=with_gvisor -androidapi=24` 输出 `libFlClashCore.so` |
| `tailscale v1.106.4`（对照） | `go 1.27.4` | 本机可通过 `GOTOOLCHAIN=auto` 自动拉取 `go1.27.4` 工具链（已实测）；未来执行完整 `FlClash` APK `gomobile` 构建需同时提供 Go `>= 1.27.0` 与 NDK `28.2.13676358`（`r28c`） |

### 1.2 订阅零 UI 直配与防回环源码核查链路

**核查结论**：确认**不丢弃订阅参数、不改动 FlClash Flutter UI / Dart 模型（遵守 `D07`, `T33`, `T44`, `T73` 红线）**，且 Android `Protect` 防回环基础设施已就位：

1. **订阅拉取与校验后落盘（`FlClash` `lib/models/profile.dart:185-215`）**：
   - `ProfileExtension.update()` 下载订阅字节流后调用 `saveFile()`，经 `validate()` 调用 `core.handleValidateConfig` 校验通过后原样保存为配置 YAML 文件，未做字段白名单裁剪。
2. **校验解析（`FlClash` `core/config.go:50-89` + `core/short_id.go:12-24`）**：
   - `handleValidateConfig` 调用 `readRawConfig` → `unmarshalRawConfig` → `config.UnmarshalRawConfig(buf)`，将 `proxies` 解析为 `[]map[string]any`，保留嵌套映射键 `proxies[].observer`。
3. **配置合并与重载（`FlClash` `core/profile_base.go:22,101-160` + `core/config.go:131-167`）**：
   - `profileBaseSections = []string{"proxies", "proxy-groups", "sub-rules"}` 在 `mergeProfileBase()` 中以 `*yaml.Node` AST 节点原样复制整个 `proxies` 块至运行期 `config.yaml`，再通过 `config.ParseRawConfig(raw)` → `adapter.ParseProxy(mapping)` 创建 `outbound.Tailscale`；若 `observer.Validate()` 报错（例如凭据冲突），`applyConfig` 记录脱敏错误后回落默认配置且不泄露秘密，随后 `hub.ApplyConfig(cfg)` 触发旧出站 `Close()`（衔接 G02 零泄漏释放）。
4. **Android Socket 防回环（`FlClash` `core/lib.go:113-128` + `core/protect.go:11-96` + `core/mobile/mobile.go:53-55`）**：
   - `core/lib.go` `init()` 注册 `dialer.DefaultSocketHook` 调用 `socketProtection.guard(conn)`，`TunHandler.start()` 激活 `th.callbacks.Protect`（经 `StartTun` 对接 Android `VpnService.protect`），并在关闭期间缓存/保护底层直连 Socket，供未来公网备用上报防回环复用。

---

## 2. 验证步骤与复现命令

```bash
# 1. 比对 FlClash core/Clash.Meta (fea29264) 与 mihomo v1.19.34 (0455d0d2) 的关键文件差异
for f in adapter/outbound/tailscale.go adapter/outbound/tailscale_stub.go adapter/parser.go common/structure/structure.go go.mod constant/path.go; do
  diff -u <(git -C /tmp/phase0-upstream/mihomo show HEAD:$f) /tmp/phase0-upstream/flclash-clashmeta/$f || true
done

# 2. 验证 G02 补丁干净应用到 FlClash Clash.Meta @ fea29264
git -C /tmp/phase0-upstream/flclash-clashmeta apply --check /path/to/repo/upstream/mihomo/0001-tailscale-observer-lifecycle.patch

# 3. 隔离验证 Android ARM64 (with_gvisor, CGO_ENABLED=0) 交叉编译
git clone --local /tmp/phase0-upstream/flclash-clashmeta /tmp/phase0-verify-flclash
git -C /tmp/phase0-verify-flclash apply /path/to/repo/upstream/mihomo/0001-tailscale-observer-lifecycle.patch
go -C /tmp/phase0-verify-flclash mod edit -replace=github.com/metacubex/tailscale=/tmp/phase0-upstream/metacubex-tailscale
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go -C /tmp/phase0-verify-flclash build -tags with_gvisor ./adapter ./adapter/outbound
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

### 3.2 补丁应用与 Android ARM64 交叉编译实测结果

```text
FLCLASH_APPLY_CHECK_OK
FLCLASH_ANDROID_ARM64_BUILD_OK
```

- `git -C /tmp/phase0-upstream/flclash-clashmeta apply --check .../upstream/mihomo/0001-tailscale-observer-lifecycle.patch`：退出码 `0`（无冲突，干净应用）。
- `CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -tags with_gvisor ./adapter ./adapter/outbound`（联合挂载 G01 补丁后的 `metacubex-tailscale`）：退出码 `0`，确认 `GOOS=android`、`GOARCH=arm64`、`with_gvisor` 条件编译全部通过。

---

## 4. 准入结论与遗留风险

- **结论**：`IN_PROGRESS`（内核兼容性、订阅直配与 Android ARM64 Go 编译已验证；缺完整 NDK `gomobile bind` APK 封装与未 root Android 真机实测，暂不得标为 `PASS`）
- **已验证项**：`Clash.Meta @ fea29264` 与 `mihomo v1.19.34` 关键入口零分叉、G02 补丁可直接应用、`android/arm64` `-tags with_gvisor` 编译通过、FlClash `mergeProfileBase` 原样透传及 Zero-UI 约束、Android `socketProtection` 接口链与 Release Keystore 签名构建入口（`android/app/build.gradle.kts` `keystore.jks`）核查。
- **未验证项与剩余风险**：
  1. **完整 Android APK（`gomobile` + NDK `r28c` + Gradle）编包未执行**：容器环境缺少 Android NDK（`28.2.13676358`）及 Go `1.27.0+` 完整 `core/mobile` 打包链路，尚未生成带独立 Release Keystore 签名的 `FlClash-Observer-arm64.apk`（`T39`）。
  2. **未 root Android 真机实网验收未执行**：容器无连接物理 Android 设备，尚未实机验证订阅自动导入后 `tsnet` 上报、方案 A/C（含 `server_tailnet_ip` 绕过 FakeIP/DNS Rebinding）、公网备用经 `VpnService.protect` 防回环、息屏/Doze 保活功耗以及切换订阅目标后的凭据/队列彻底隔离（`AT09`, `AT10`, `AT33`）。
- **后续处理 / 关联 ADR**：[`docs/adr/0001-pin-upstream-commits.md`](../../../docs/adr/0001-pin-upstream-commits.md)、[`docs/UPSTREAM.md`](../../../docs/UPSTREAM.md)、[`docs/TESTING.md`](../../../docs/TESTING.md)
