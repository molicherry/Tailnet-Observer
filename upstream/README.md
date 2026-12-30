# upstream/ — 上游补丁链管理目录

各上游仓库分别维护最小观测补丁与固定版本。补丁顺序和许可见 [docs/UPSTREAM.md](../docs/UPSTREAM.md)。

- `upstream/tailscale/` — 官方 Tailscale 核心（`Agent Full` 与同 revision 验证用 `tailscaled` / `derper`）
  - [0014](tailscale/0014-cached-network.patch) 在 0013 后加入本机可选的已有网络摘要，详见 [ADR-0096](../docs/adr/0096-cached-network-check.md)。
  - [0015](tailscale/0015-path-progress.patch) 在 0014 后加入本机自动判断进度，详见 [ADR-0103](../docs/adr/0103-path-decision-evidence.md)。
  - [0016](tailscale/0016-security-deps.patch) 更新 Full 为固定的安全依赖组合，详见 [ADR-0106](../docs/adr/0106-security-builder-pins.md)。
  - [0017](tailscale/0017-path-failback.patch) 按同一条件累计直连回切轮数，详见 [ADR-0112](../docs/adr/0112-path-failback.md)。
  - [0018](tailscale/0018-linux-full-revision.patch) 仅给 1.106.6 Linux Full 增加本机版本标记，详见 [ADR-0122](../docs/adr/0122-linux-full-upgrade.md)。
  - [0019](tailscale/0019-windows-background-feed.patch) 为 Windows Full 提供与桌面 LocalAPI 隔离的本机后台读取通道，详见 [ADR-0126](../docs/adr/0126-windows-collector-feed.md)。
- `upstream/wireguard-go/` — 仅 Full 构建使用的固定传输依赖，认证后观察接收序号缺口，见 [ADR-0075](../docs/adr/0075-passive-link-quality.md)
- `upstream/metacubex-tailscale/` — MetaCubeX 维护的 Tailscale 分支（Mihomo `tsnet` 最小观测钩子）
- `upstream/mihomo/` — MetaCubeX/mihomo（`Agent Embedded` 适配器与订阅配置透传）
- `upstream/flclash/` — FlClash（**仅限必要非 UI 构建与配置传递集成，严禁修改任何 Flutter UI**）

## 上游许可原文

下表对应[固定版本及补丁顺序](../docs/UPSTREAM.md)。各组仅保存一份内容相同的原文。升级时请与每个新版本逐份比对，若内容不同，按版本分别保留。依据 [PRD 第 11.4 节](../PRD.md) 的 T55 和 AT28，分发构建产物还需按实际组件核对第三方声明及对应源码。

| 补丁涉及的上游 | 固定源码中的文件 |
| --- | --- |
| Tailscale 与 MetaCubeX Tailscale | [BSD 3-Clause](licenses/Tailscale-LICENSE) 和[专利声明](licenses/Tailscale-PATENTS) |
| Tailscale 的 wireguard-go 分支 | [MIT](licenses/WireGuard-LICENSE) |
| Mihomo、FlClash 核心与其 Clash.Meta 子模块 | [GNU GPL 第 3 版](licenses/GPL-3.0.txt) |
