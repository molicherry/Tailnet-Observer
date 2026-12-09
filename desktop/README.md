# desktop/ — Windows 完整客户端（Observer Desktop）

> 当前阶段：Phase 0 占位（将于 Phase 0 `G04` / Phase 3C 验证与开发）  
> 权威依据：[PRD.md](../PRD.md)（`D03`、`T18–T22`、`T28`、`T56`；第 7.4 节）

## 关键交付约束

- **发布基线**：Windows 10/11 x64（ARM64 仅构建验证，是否正式支持视实机与驱动测试而定）。
- **分层签名策略（`T56`）**：
  - 应用层安装器（`Observer-Setup-x64.exe` / MSI）、GUI、服务与 CLI **允许未签名发布**，但必须提供独立签名发布清单、可信验证公钥、SHA-256 校验和与构建溯源，并在安装文档明确 SmartScreen 提示；**禁止要求用户关闭 Windows 安全防护**；
  - 内核网络驱动层**必须复用经核对许可的上游微软 WHQL 签名 `wintun.dll`**。
- **能力边界**：不支持 Tailscale SSH 服务端、Taildrop GUI / Taildrive 文件共享及 Fast User Switching（详见 `PRD.md` 7.4 节对照表）。
