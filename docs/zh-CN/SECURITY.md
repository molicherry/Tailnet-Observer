[English](../../SECURITY.md) | [简体中文](SECURITY.md)

# 安全策略与威胁模型概要（SECURITY.md）

本文档概述 Tailnet Observer 的安全信任边界、数据保护原则及漏洞响应规范，完整规范见 [PRD.md](../../PRD.md) 第 8 节与第 11.4 节。

---

## 1. 核心信任边界

| 组件 / 域 | 身份与网络边界 | 关键安全约束 |
|---|---|---|
| **Observer Server** | 独立 Tailnet `tsnet` 节点；默认方案 A（Tailnet HTTP）或可选方案 C（自有域名公共 CA HTTPS） | 默认无公网监听；方案 A 仅限经验证 Tailnet 通道 + 预期 `server_node_id` 绑定；不持有任何控制平面写凭据或 DERP 审批权（`T52`, `T54`） |
| **Tunnel Origin（可选）** | 仅在用户显式启用公网 Web 或公网备用遥测时开启；通过隔离网络 `observer-origin` 仅供 `cloudflared` 访问 | 与 `tsnet` Listener 分离路由与鉴权；公网备用仅限已注册 Agent 提交有界遥测，禁止初始注册、凭据签发、策略拉取或诊断命令下发；不信任伪造代理头（`T76`） |
| **DERP Manager** | 独立进程/容器、独立数据库、独立 Tailnet 身份 | **严禁暴露公网或接入 Tunnel Origin**；高风险审批仅允许独立 Tailnet 自有域名公共 CA HTTPS 页面或主机本机 CLI，不接受 Server 会话或转发授权（`D10`, `T70`） |
| **DERP Runner** | 受管 DERP VPS 上的受限执行器；优先从 Manager 拉取任务 | **严禁公网管理端口**；仅执行白名单动作，绑定资源 ID、版本、摘要与截止期；内置 `T80` 限时确认超时自动回退（`T48`, `T71`, `T80`） |
| **Agent Embedded（Mihomo/FlClash）** | 复用宿主要求的现有 `tsnet` 实例；用户主动选择的私有订阅/配置直接提供 `observer` 与可选 `inbounds` 参数 | **订阅信任边界（`D07`/`T73`/`T81`）**：由用户信任的私有订阅提供独立 Agent Token 与可选 TCP 回环入站规则，不承诺隔离恶意订阅源；**强隔离红线**：已绑定凭据与历史队列按目标 Server/Tailnet/节点隔离，变更目标绝不自动转发旧凭据或旧数据；`inbounds` 强制限定字面回环地址（`127.0.0.0/8`/`::1`），严禁域名/私网/`allow-lan`/Tailscale Funnel，回环拨号绕过代理组与 TUN（`T81`, `AT35`） |

---

## 2. 凭据与隐私保护（`T40`, `T54`, `8.3`）

- **凭据最小化与隔离**：Tailscale Auth Key、Observer Agent Token / `bootstrap_token`、Server 管理员密码/TOTP、Manager 审批凭据、OAuth Client 密钥及 DNS-01 Zone API Token 各自独立管理，严禁复用。
- **敏感字段白名单**：私钥、Auth/Preauth Key、代理账号密码、订阅 URL/凭据、完整原始配置、业务内容与未脱敏日志严禁进入遥测事件、通用队列、监控数据库或诊断导出包。
- **TLS 与降级防护**：方案 C 与所有公网入口必须严格校验证书链、主机名（SNI）与有效期，禁止 `InsecureSkipVerify`（由 [test/arch/boundary_test.go](../../test/arch/boundary_test.go) 自动化守卫）或跨协议降级至 HTTP；不新增 Observer 私有 CA，不要求 Android 安装系统 CA。
- **第三方处理与 CT 披露**：使用方案 C 自有域名公共 CA 证书会进入证书透明度（CT）公共日志；显式启用 Cloudflare Tunnel 或 P1 公网 Webhook 时，对应流量将经过第三方基础设施。上述风险必须在启用前向用户明确披露。

---

## 3. 安全漏洞响应流程与 SLA（`PRD 11.4`）

- **请勿在公开 GitHub Issue 中直接披露未修复的高危安全漏洞。**
- 在仓库正式启用 GitHub Private Vulnerability Reporting 前，请通过随正式发布公布的维护者私密安全渠道提交漏洞详情、复现步骤与影响范围。
- **响应与修复目标（SLA）**：
  - **24 小时内**：确认收到报告并完成初步影响评估；
  - **尽快披露缓解措施**：公布受影响版本、临时缓解或禁用开关方案；
  - **7 天内（目标）**：提供可验证的安全修复版本与补丁说明（涉及上游 Tailscale / Mihomo / FlClash 漏洞时取决于上游可用补丁进度）；若无法在 7 天内修复，公开记录原因及临时缓解措施，不虚构安全保障。
