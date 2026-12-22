# Phase 0 技术准入验证报告（G07：信任边界、Origin 隔离、时钟质量与队列隔离）

- **Gate ID**：`G07`
- **2026-12-14 补充**　[方案 C 公共 CA 双栈实测](../../phase2/SCHEME-C-2026-12-14.md)通过，未连接 Tunnel。
- **2026-12-13 补充**　[方案 C 预检](../SCHEME-C-LOCAL-2026-12-13.md)覆盖离线 HTTPS 防降级、重开后证书校验及实际 Windows 双栈路由复核。未验证真实 HTTPS 服务或 Tunnel。
- **2026-12-12 补充**　[本机 LocalAPI 比对](../LOCAL-2026-12-12.md)使用模拟端口。方案 A 的[同机实测](../SCHEME-A-2026-12-12.md)与 [Windows Lite 到 Linux 的跨主机实测](../SCHEME-A-CROSS-HOST-2026-12-12.md)均通过真实 tsnet 入站身份校验、读写隔离、重放和服务重连检查。当时尚未执行 Tunnel 验收，后续实测见下文。
- **日期**：2026-12-10
- **状态**　`IN_PROGRESS`（本地所有信任边界、TLS/SNI 覆盖、直调防降级、Origin 路径归一化防火墙、SessionGuard、Manager 审批隔离、T77 时钟估计、有界队列、目标切换隔离、公网回退策略与脱敏测试已在 `-race` 下全部通过。方案 A 已验证真实 `tsnet` 入站 `WhoIs`，方案 C 已通过双栈实测。[独立 Origin 四种开关组合和真实 Tunnel 链路](../../phase2/TUNNEL-2026-12-14.md)通过。限制为临时受控转发、合成数据和模拟私网故障信号。专用连接器直连、真实断网和移动端防回环仍待验。）
- **关联 PRD ID**：`D06`, `D10`, `T39`, `T40`, `T52`, `T53`, `T54`, `T70`, `T73`, `T76`, `T77`, `AT06`, `AT10`, `AT13`, `AT23`, `AT24`, `AT25`, `AT29`, `AT34`

---

## 1. 环境与验证对象

| 组件 / 文件 | 来源 / 路径 | 说明 |
|---|---|---|
| 测试硬件与 OS | Linux `x86_64` (`6.18.65`), 2 vCPU, 7.8 GiB RAM, Go `1.26.1` | 无外网依赖、无 `time.Sleep`、纯 Go 标准库 |
| 时钟估计与隔离原型 | [clock.go](clock.go) | `T77` 双向 `(t1,t2,t3,t4)` 估计、漂移老化、迟到与越界隔离、会话内单调时长 |
| 信任边界与会话隔离原型 | [trust_boundary.go](trust_boundary.go) | `D06`/`T39`/`T54`/`T76` 拨号校验、`ServerTailnetIP` SNI 覆盖、`OriginFirewall`、`SessionGuard`、Manager HTTPS 审批守卫 |
| 凭据与队列隔离原型 | [credential_queue.go](credential_queue.go) | `T40`/`T73`/`AT13` SHA-256 目标命名空间隔离、非阻塞有界队列、互斥凭据、回退策略、日志白名单脱敏 |
| 确定性与竞态测试套件 | [isolation_test.go](isolation_test.go) | 表驱动与 `-race` 并发压力测试 |
| 容器隔离拓扑核查对象 | [compose.example.yml](../../../deploy/docker/compose.example.yml) | `observer-origin` 网络边界与 `derp-manager` 隔离审查 |

> 依据文档：[PRD.md](../../../PRD.md)（8.1–8.5 节）、[PROTOCOL.md](../../../docs/PROTOCOL.md)、[ARCHITECTURE.md](../../../docs/ARCHITECTURE.md)。

---

## 2. `deploy/docker/compose.example.yml` `observer-origin` 隔离核查结论

对 [compose.example.yml](../../../deploy/docker/compose.example.yml) 的网络、Profile 与权限配置核查结果如下：

1. **默认不开启 Origin 与公网端口**：`server` 服务默认未加入 `observer-origin` 网络且未映射任何宿主公网端口；仅内嵌 `tsnet` 提供默认方案 A（Tailnet HTTP）或可选方案 C（Tailnet 自有域名公共 CA HTTPS）。
2. **`cloudflared-tunnel` 受限 Profile 与独立网络**：`cloudflared-tunnel` 绑定 `profiles: [public-tunnel]` 与 `networks: [observer-origin]`，启用后仅能经 `observer-origin` 访问 Server 的独立 Origin Listener，无法直接连接 `tsnet` Listener 或 `derp-manager`。
3. **`derp-manager` 严禁接入 `observer-origin`**：`derp-manager` 归属 `profiles: [derp]`，使用独立配置/数据/状态卷（`./manager/*`），无 `observer-origin` 网络挂载且无公网端口映射，符合 `D10`/`T52`/`T76`。
4. **最小容器权限**：`server` 与 `derp-manager` 均配置 `cap_drop: [ALL]` 与 `security_opt: [no-new-privileges:true]`；真实镜像与 Origin Compose override 将在 Phase 2/4 落地实测。

---

## 3. 验证步骤与复现命令

```bash
gofmt -w test/phase0/g07-isolation
go vet ./test/phase0/g07-isolation
go test -race -v -count=1 ./test/phase0/g07-isolation
```

---

## 4. 实测数据与验证结果

全部 **10 个顶层测试函数（含 23 个表驱动子用例）** 在 `go test -race -v -count=1` 下全部通过（耗时 `1.186s`，零竞态告警、零 `InsecureSkipVerify`）：

| 验证域 | 测试函数 | 核心验证结论 |
|---|---|---|
| **T77 双向时钟与无效拒绝** | `TestClockTwoWayExchangeAndInvalidRejection` | 验证 `(t1,t2,t3,t4)` 计算 `ClockOffsetMs = +5000ms` 与 `RTTMs = 20ms`；`t3 < t2`、`t4 < t1`、`RTTMs < 0`、`RTT > MaxValidRTT` 全部拒绝且不污染有效估计。 |
| **T77 老化、2h 补传与回跳** | `TestClockDriftAgingAndOfflineCatchupIsolation` | 使用可注入 `FakeClock` 推进 `24h`（100 ppm 漂移 + 半 RTT 误差），确认 `ClockUncertaintyMs` 从 `10ms` 增至 `8650ms` 并触发 `TimeQualityWarning`；模拟 2 小时离线补传记录 `DeliveryDelayMs = 7200000ms` 且不改动 `ClockOffsetMs` 与原始 `observedAt`；时钟回跳自动失效旧估计。 |
| **T77 阈值告警、隔离区与单调时长** | `TestClockOffsetWarningQuarantineAndMonotonicDuration` | 偏移 `-45s`（`\|offset\| > 30s`）触发 `TimeQualityWarning` 并将跨节点因果置信度降为 `low`；超出估算偏移 `+5m` 的未来时间戳（`+6m`）及越界过去时间戳（1970 epoch）进入容量有界隔离缓冲并从主视图排除；`+4m` 不误隔离；会话内耗时严格基于 `monotonicOffsetNS` 差值且拒绝回归。 |
| **D06/T39/T54 方案 A/C 与 SNI 直拨** | `TestDialPolicySchemeAAndCWithSNIOverride` | 方案 A 仅允许经 `verified_tailnet` 且匹配 `server_node_id`，拒绝 `system_network` 伪造 CGNAT 与节点不匹配；方案 C 通过 `ServerTailnetIP`（环回测试覆盖）直拨 `127.0.0.1:<port>` 绕过 DNS，服务端实测收到 `Host: observer.example.com:<port>` 与 TLS SNI `observer.example.com`，自定义 CA 证书池校验通过；不可信 CA、错误 SAN、过期证书、`https->http` 重定向与直调降级（`schemeAndHostPinnedRoundTripper`）、跨主机直调/重定向、FakeIP `198.18.0.0/16` 与未授权公网备用全部拒绝且零 HTTP 降级。 |
| **T76/AT29 Origin 防火墙隔离** | `TestOriginFirewallIsolationAndHeaderStripping` | 19 个表驱动子用例及路径规范化用例验证：Origin 剥离伪造 `X-Tailnet-Peer` / `X-Forwarded-User` / `X-Observer-Admin`；`403` 拦截 `/api/v1/agents/register`、`/agents/policy`、`/diagnostics`、`/auth/password`、`/credentials/`、`/manager/approve`、`..` 与 `%2e%2e` 路径穿越，并向下游透传归一化 `r.URL.Path`；`/telemetry/batch` 仅在公网遥测开关开启且携带已绑定 Agent Token 时返回 `202`（拒绝 Bootstrap Token 与公网 Web Cookie）；公网 Web 仅允许已认证只读查询。 |
| **§6.2 / AT34 会话与 Manager 审批** | `TestSessionGuardAndManagerWebApproval` | 验证方案 A Cookie 为 `HttpOnly=true, Secure=false, SameSite=Lax` 并校验 Host 白名单与 CSRF；方案 C/公网/Manager Cookie 均强制 `Secure=true` 且跨作用域拒绝复用；`NewManagerApprovalHandler` 拒绝明文 HTTP（`403`）、拒绝 Server Cookie（`403`）并在所有响应注入 `X-Frame-Options: DENY` 与 `Content-Security-Policy: frame-ancestors 'none'`。 |
| **T73/AT10 凭据互斥与换目标隔离** | `TestTargetSwitchCredentialAndQueueIsolation` | 验证 `token` / `bootstrap_token` / `token_ref` 三选一互斥报错不泄漏密钥；`SwitchTarget` 切换至新目标时立即取消旧上传上下文（`<-ctxA.Done()`），密封旧凭据与未发队列，`NextBatchForActiveTarget` 绝不返回旧目标凭据或旧遥测，旧 epoch ACK 被拒绝。 |
| **AT14/AT25 并发有界队列** | `TestBoundedQueueConcurrencyRaceAndOverflow` | 8 生产者 + 2 消费者并发 `-race` 压测：队列深度始终 `<= Capacity`，满载非阻塞丢弃低优先级/最旧条目并记录 `DroppedCount` 与有界 `GapRecord`。 |
| **AT13 公网回退策略** | `TestFallbackControllerAT13` | 验证 `401/403`、`409` 与 TLS 验证失败永不触发公网回退；单侧未授权保持本地缓存；双侧授权且确认 Tailnet 不可达重试达阈值后切至 HTTPS 备用，Tailnet 恢复后立即切回。 |
| **T40/AT24 白名单脱敏黄金测试** | `TestRedactSecretsGolden` | 验证 `tskey-auth-test-REDACTED`、Bearer JWT、`obs_tok_*`、`obs_boot_*`、多行 PEM 私钥、URL `user:pass@` 与 `?token=` 均被完整清除，同时保留非敏感诊断字段与 `&mode=auto` 等上下文。 |

---

## 5. 准入结论与遗留风险

- **结论**：`IN_PROGRESS`
- **已完成验证范围**：`G07` 所有协议逻辑、密码学/TLS 校验、直调与重定向防降级、Origin 路由/路径归一化与代理头隔离、Cookie/CSRF/审批守卫、T77 时钟质量与隔离、有界队列、目标切换隔离、AT13 回退决策与 T40 脱敏均已在本地 `-race` 单元测试中完成可复现验证。
- **未闭环 / 后续阶段验证项（Phase 2/4）**：
  1. 真实 `tsnet.Server`（含 `WhoIs` 对端身份查询）与 `cloudflared` 容器在 Docker `observer-origin` 隔离网络中的端到端连接与防火墙实测；
  2. 真实 `observer-derp-manager` 进程在独立 Tailnet HTTPS 域名与本机 CLI 模式下的端到端审批验证（`G06` / Phase 4）。
