# upstream/ — 上游补丁链管理目录

本目录按四个独立上游仓库分别维护最小观测补丁链与固定 commit 清单，严禁跨仓混合修改（详细规范见 [docs/UPSTREAM.md](../docs/UPSTREAM.md)）：

- `upstream/tailscale/` — 官方 Tailscale 核心（`Agent Full` 与同 revision 验证用 `tailscaled` / `derper`）
- `upstream/metacubex-tailscale/` — MetaCubeX 维护的 Tailscale 分支（Mihomo `tsnet` 最小观测钩子）
- `upstream/mihomo/` — MetaCubeX/mihomo（`Agent Embedded` 适配器与订阅配置透传）
- `upstream/flclash/` — FlClash（**仅限必要非 UI 构建与配置传递集成，严禁修改任何 Flutter UI**）
