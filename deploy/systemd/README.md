# deploy/systemd/ — 原生 systemd 部署模板占位

本目录将在 Phase 2 / Phase 3A / Phase 4 补充以下服务的受限 `systemd` 单元文件与最小权限配置：

- `observer-server.service`
- `observer-agent-lite.service`
- `observer-agent-full.service`（需按平台提供 `TUN` 与路由必要能力）
- `observer-derp-manager.service`（独立用户、独立状态目录与独立 Tailnet 身份）
- `observer-derp-runner.service`（仅授权白名单本机受管 DERP 动作与同机验证 `tailscaled`）
