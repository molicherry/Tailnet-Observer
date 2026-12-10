# Phase 0 技术准入验证报告（G03：FlClash Android 零 UI 订阅直配与上报）

- **Gate ID**：`G03`
- **日期**：2026-12-10
- **状态**：`IN_PROGRESS`（源码透传核查已通过，待未 root Android 实机 APK 编译与实测）
- **关联 PRD ID**：`D07`, `T33`, `T38`, `T39`, `T44`, `T73`, `AT09`, `AT10`, `AT33`

---

## 1. 固定上游与环境

| 仓库 / 组件 | 来源 | 固定版本 / Commit |
|---|---|---|
| `FlClash` | `https://github.com/chen08209/FlClash.git` | `v0.9.5` (`deba70d80d2af509171f9c6465de9d14719f0399`) |
| `FlClash` 内嵌 `core/Clash.Meta` 子模块 | `git@github.com:chen08209/Clash.Meta.git`（见 `.gitmodules`） | `fea29264f541cba170bb8b7dda84697aa1dbcc3b` |
| 调研方式 | 本地浅克隆源码静态核查（未执行 Flutter/Gradle 编译及 Android 实机测试） | — |

---

## 2. 源码核查结论（订阅 YAML 是否会被丢弃？）

**核查结论：不会丢弃，订阅中的 `proxies[].observer` 可原样直达 Mihomo 内核，无需任何 Flutter UI 或 Dart 模型改动。**

具体链路证据如下：
1. **订阅下载与保存（`lib/models/profile.dart:185–215`）**：
   - `ProfileExtension.update()` 拉取订阅原始字节流后直接调用 `saveFile()`，经 `_core.validateProfile()` 验证后原样落盘为 `<appData>/<id>.yaml`。
2. **订阅校验（`core/config.go:83–89` + `core/short_id.go:12–19`）**：
   - `handleValidateConfig` 调用 `config.UnmarshalRawConfig(buf)`，将 `proxies` 解析为 `[]map[string]any`，保留所有自定义嵌套键值（如 `observer: {...}`）。
3. **配置合并与应用（`core/profile_base.go:22`, `101–160`）**：
   - `mergeProfileBase()` 定义 `profileBaseSections = []string{"proxies", "proxy-groups", "sub-rules"}`，直接以原始 `*yaml.Node` AST 节点将订阅文件中的整个 `proxies` 列表注入最终 `config.yaml`，再经 `document.Decode(raw)` → `config.ParseRawConfig(raw)` → `adapter.ParseProxy(mapping)` 传递给 `NewTailscale(option)`。
4. **Android Socket 防回环机制（`core/protect.go:11–96`）**：
   - `core/protect.go` 提供 `socketProtector`（`protect(fd int) bool` + 未激活期间 `pending` 队列），可用于公网备用遥测开启时在底层保护拨号 Socket 不回环进入自身 TUN。

---

## 3. 待实测风险与下一步事项

- [ ] 拉取 `FlClash` 子模块 `core/Clash.Meta`（`fea29264`）并比对其与 `mihomo v1.19.34` 的 `adapter/outbound/tailscale.go` 差异；
- [ ] 在未 root Android 真机上构建并安装独立 Release Keystore 签名的 `FlClash-Observer-arm64.apk`，实测：
  1. 订阅更新/配置重载后 `proxies[].observer` 成功启停且原 Flutter UI 零变化；
  2. `tsnet` 上报、方案 A/C（含 `server_tailnet_ip` 绕过 FakeIP/DNS Rebinding）、公网备用防回环与息屏省电心跳；
  3. 更改订阅目标后凭据与队列严格隔离，日志/诊断导出零明文凭据泄漏。
