# 原生 systemd 服务

Phase 2 提供 [Server 单元](observer-server.service) 和[首次安装脚本](install-server.sh)。
脚本与部署包的校验清单配套使用。操作步骤和恢复边界见[部署指南](../../docs/SYSTEMD.md)
和 [ADR-0010](../../docs/adr/0010-persistent-lite.md)。安装后仍需显式配对、启用和启动。

其他单元尚在规划中。

- `observer-agent-lite.service`
- `observer-agent-full.service`（需按平台提供 `TUN` 与路由必要能力）
- `observer-derp-manager.service`（独立用户、独立状态目录与独立 Tailnet 身份）
- `observer-derp-runner.service`（仅授权白名单本机受管 DERP 动作与同机验证 `tailscaled`）
