# upstream/ — 上游补丁链管理目录

本目录按四个独立上游仓库分别维护最小观测补丁链与固定 commit 清单，严禁跨仓混合修改（详细规范见 [docs/UPSTREAM.md](../docs/UPSTREAM.md)）：

- `upstream/tailscale/` — 官方 Tailscale 核心（`Agent Full` 与同 revision 验证用 `tailscaled` / `derper`）
- `upstream/metacubex-tailscale/` — MetaCubeX 维护的 Tailscale 分支（Mihomo `tsnet` 最小观测钩子）
- `upstream/mihomo/` — MetaCubeX/mihomo（`Agent Embedded` 适配器与订阅配置透传）
- `upstream/flclash/` — FlClash（**仅限必要非 UI 构建与配置传递集成，严禁修改任何 Flutter UI**）

## 上游许可原文

下表对应[固定版本及补丁顺序](../docs/UPSTREAM.md)。各组仅保存一份内容相同的原文。升级时请与每个新版本逐份比对，若内容不同，按版本分别保留。依据 [PRD 第 11.4 节](../PRD.md) 的 T55 和 AT28，分发构建产物还需按实际组件核对第三方声明及对应源码。

| 补丁涉及的上游 | 固定源码中的文件 |
| --- | --- |
| Tailscale 与 MetaCubeX Tailscale | [BSD 3-Clause](licenses/Tailscale-LICENSE) 和[专利声明](licenses/Tailscale-PATENTS) |
| Mihomo、FlClash 核心与其 Clash.Meta 子模块 | [GNU GPL 第 3 版](licenses/GPL-3.0.txt) |
